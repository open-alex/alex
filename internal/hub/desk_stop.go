package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// The front desk stops nothing by itself. It names what the owner may mean, he presses a
// button, and the Hub stops that: what a model made of his words decides nothing.

// underWayIn lists the turns of a conversation that a stop would end.
func underWayIn(ctx context.Context, h *Hub, tid domain.ThreadID) ([]store.Delivery, error) {
	live, err := h.store.LiveTurns(ctx, tid)
	again, e := goesOnByItself(ctx, h, tid)
	return append(live, again...), cmp.Or(err, e)
}

// deskStop asks him which of these to stop.
func deskStop(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, raw json.RawMessage) (any, error) {
	if by := worksFor(ctx, h, sess); by.Name != theOwner && by.Name != itself {
		return nil, say.Errorf(cmp.Or(by.unsure, say.Later("这一轮不是在做本人的事，问不了他。把问题写在回答里")))
	}
	var in struct {
		Threads  []domain.ThreadID `json:"thread_ids"`
		Together bool              `json:"together"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	var threads []domain.ThreadID // as named, the likeliest first
	for _, id := range in.Threads {
		if !slices.Contains(threads, id) {
			threads = append(threads, id)
		}
	}
	if in.Threads = threads; len(in.Threads) == 0 || len(in.Threads) > protocol.MostStops {
		return nil, say.Errorf("一次列 1 到 %d 件，先列最像的", protocol.MostStops)
	}
	c := store.Choice{ID: domain.NewID("cho"), Thread: th.ID, Session: sess.ID, Recommended: -1, At: h.now()}
	var idle, names, all []string
	for _, id := range in.Threads {
		of, err := h.store.GetThread(ctx, id)
		if err != nil || id == th.ID || !h.localProfileAllowed(ctx, of) {
			return nil, say.Errorf("没有找到本人的这条对话：%s。用 %s 核对编号", plainLabel(string(id), 40), protocol.DeskInboxTool)
		}
		if whose, err := h.store.ThreadBegunBy(ctx, id, theOwner, itself); err != nil || whose != "" {
			return nil, say.Errorf("《%s》不是本人的任务，不能停", plainLabel(feishu.CleanThreadTitle(of.Title), 40))
		}
		turns, err := underWayIn(ctx, h, id)
		if err != nil {
			return nil, err
		}
		title := plainLabel(feishu.CleanThreadTitle(of.Title), 20)
		var stops []string
		for _, d := range turns {
			if !d.Item.Others {
				stops = append(stops, string(id)+":"+d.Item.ID)
			}
		}
		if len(stops) == 0 {
			idle = append(idle, title)
			continue
		}
		name := say.T("停掉《%s》", title)
		if slices.ContainsFunc(c.Options, func(o store.ChoiceOption) bool { return o.Name == name }) {
			name += of.CreatedAt.Local().Format(" 15:04:05")
		}
		what := title
		if t, err := h.store.DeskTaskIn(ctx, id); err == nil {
			what = strings.TrimRight(plainLabel(t.Goal, 80), "。. ")
		}
		c.Options = append(c.Options, store.ChoiceOption{Name: name, Result: say.T("它要做到：%s。停下后不会自己接着做，已经改的文件留着", what), Stops: strings.Join(stops, ",")})
		names, all = append(names, say.T("《%s》", title)), append(all, stops...)
	}
	if len(c.Options) == 0 {
		return map[string]any{"status": "nothing_to_stop", "note": "这几件现在都没有在跑，没有要停的，也没有问本人。照实告诉他。"}, nil
	}
	c.Question = say.T("你要停的是哪件？点了才停。")
	switch {
	case len(names) == 1:
		c.Question = say.T("要停掉%s吗？点了才停。", names[0])
	case in.Together:
		c.Question = say.T("要把%s都停掉吗？点了才停。", strings.Join(names, say.T("、")))
		c.Options = []store.ChoiceOption{{Name: say.T("%d 件都停", len(names)), Result: say.T("停下后不会自己接着做，已经改的文件留着"), Stops: strings.Join(all, ",")}}
	}
	c.Options = append(c.Options, store.ChoiceOption{Name: say.T("先不停"), Result: say.T("都照常做下去")})
	turn, err := h.store.SpokenTurn(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	c.Turn, c.Message = turn.Command, turn.Message
	id := c.ID
	if c, err = h.store.AskChoice(ctx, c); err != nil {
		return nil, err
	}
	if c.ID == id {
		choiceMoved(ctx, h, th.ID)
		askInFeishu(ctx, h, c)
	}
	out := map[string]any{"status": "asked", "note": "按钮已经摆给本人，还没有停。把他那句记成 waiting，结束这一轮，不要等，也不要说已经停了。"}
	if len(idle) > 0 {
		out["not_running"] = idle
	}
	return out, nil
}

// stopPicked stops what he picked and says how that went. What began there after he was
// asked is something else, and goes on.
func stopPicked(ctx context.Context, h *Hub, stops string, asked time.Time) string {
	turns := map[domain.ThreadID][]string{}
	var order []domain.ThreadID
	for pair := range strings.SplitSeq(stops, ",") {
		tid, turn, _ := strings.Cut(pair, ":")
		if id := domain.ThreadID(tid); turns[id] == nil {
			order = append(order, id)
		}
		turns[domain.ThreadID(tid)] = append(turns[domain.ThreadID(tid)], turn)
	}
	var said []string
	for _, id := range order {
		name := say.T("那条对话")
		if th, err := h.store.GetThread(ctx, id); err == nil {
			name = say.T("《%s》", plainLabel(feishu.CleanThreadTitle(th.Title), 40))
		}
		live, err := underWayIn(ctx, h, id)
		text := say.T("那一轮已经结束，没有停别的。")
		if err == nil && len(meant(ctx, h, waiting{Turns: turns[id]}, asked, live)) > 0 {
			text, err = h.InterruptThread(ctx, id, "said")
		}
		if err != nil {
			text = say.T("没停成：%s", failureReason(ctx, h, err))
		}
		if r, _ := utf8.DecodeLastRuneInString(text); r != '。' {
			text += "。"
		}
		said = append(said, name+text)
	}
	return strings.Join(said, "")
}
