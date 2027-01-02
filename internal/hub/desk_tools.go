package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

func (c *builtinCall) DeskPass(ctx context.Context) (any, error) {
	return deskPass(ctx, c.g.hub, c.sess, c.th, c.args)
}

func (c *builtinCall) DeskStart(ctx context.Context) (any, error) {
	return deskStart(ctx, c.g.hub, c.sess, c.th, c.args)
}

func (c *builtinCall) DeskStop(ctx context.Context) (any, error) {
	return deskStop(ctx, c.g.hub, c.sess, c.th, c.args)
}

func (c *builtinCall) DeskTask(ctx context.Context) (any, error) {
	return deskTask(ctx, c.g.hub, c.th, c.args)
}

func (c *builtinCall) DeskInbox(ctx context.Context) (any, error) {
	return deskInbox(ctx, c.g.hub, c.sess, c.args)
}

func (c *builtinCall) DeskSettle(ctx context.Context) (any, error) {
	return deskSettle(ctx, c.g.hub, c.sess, c.th, c.args)
}

func (c *builtinCall) DeskNote(ctx context.Context) (any, error) {
	h, th, raw := c.g.hub, c.th, c.args
	var in struct{ Text string }
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	if !isDesk(ctx, h, th.ID) { // there is one note, and it is for whoever sits there
		return map[string]any{"kept": false, "note": "这条对话已经不在接待位，自己的上下文一直在，不用记。"}, nil
	}
	if utf8.RuneCountInString(in.Text) > 2000 {
		return nil, say.Errorf("最多 2000 字，只留做到哪和下一步")
	}
	note, _ := json.Marshal(deskNote{Text: strings.TrimSpace(in.Text), At: h.now()})
	return map[string]any{"kept": true}, h.store.SetSystemState(ctx, deskNoteKey, string(note))
}

// deskStart hands out one piece of work. It is the owner's order, so it runs with his
// settings, where his own new conversation would, and with no more rights than the desk.
func deskStart(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, raw json.RawMessage) (any, error) {
	by := worksFor(ctx, h, sess)
	if by.Name != theOwner && by.Name != itself {
		return nil, say.Errorf("这一轮里不只本人说过话，不能照它派任务。等本人自己说一句再派")
	}
	var in struct {
		Event   string `json:"event_id"`
		Part    int    `json:"part"`
		Title   string `json:"title"`
		Task    string `json:"task"`
		Done    string `json:"done_when"`
		Project string `json:"project_id"`
		Device  string `json:"device"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	in.Title, in.Task, in.Done = plainLabel(in.Title, 40), strings.TrimSpace(in.Task), strings.TrimSpace(in.Done)
	if in.Title == "" || in.Task == "" || in.Done == "" || in.Part < 1 || in.Part > 50 || utf8.RuneCountInString(in.Task) > 8000 || utf8.RuneCountInString(in.Done) > 2000 {
		return nil, say.Errorf("要写清标题、做什么、做到什么算完，part 从 1 开始")
	}
	if _, err := availableDeskEvent(ctx, h, in.Event); err != nil {
		return nil, say.Errorf("收件箱里没有 %s，用 %s 核对编号", plainLabel(in.Event, 40), protocol.DeskInboxTool)
	}
	// What is begun gets written down, also if the turn is stopped meanwhile.
	key := "desk:" + in.Event + ":" + strconv.Itoa(in.Part)
	ctx, release := once(context.WithoutCancel(ctx), h, key)
	defer release()
	t, _, err := h.store.ClaimDeskTask(ctx, store.DeskTask{Event: in.Event, Part: in.Part, Title: in.Title, Goal: in.Done})
	if err != nil {
		return nil, err
	}
	if t.Thread == "" { // the Hub may have gone away right after it had begun
		if m, err := h.store.GetMessageByExternalID(ctx, key); err == nil {
			t.Thread = m.ThreadID
			if err = h.store.PlaceDeskTask(ctx, t); err != nil {
				return nil, err
			}
		}
	}
	if t.Thread != "" {
		return map[string]any{"thread_id": t.Thread, "title": t.Title, "already": true, "note": "这一件之前已经派过，没有再派一次。要另派一件，换一个 part。"}, nil
	}
	from := deskSources(ctx, h, in.Event)
	req, said := deskOrder(ctx, h, from)
	req.by, req.ExternalMsgID = speaker{Name: itself, Proved: by.Proved}, key
	req.ownerBinding, req.saidAt = whoseConversation(ctx, h, th.ID)
	req.begun, req.title = store.ByOwner, in.Title // not from the desk: all that it ever handed out would count as one matter
	req.ProjectID, req.NodeName = cmp.Or(in.Project, req.ProjectID), cmp.Or(in.Device, req.NodeName)
	req.FiledIn = req.ProjectID // only the explicit dispatch, before routing or defaults
	order := req.Prompt         // his own words
	req.Prompt = in.Task
	// He may allow less by now than when he said it.
	req.placed = true
	req.PermissionMode = lesser(sess.PermissionMode, turnTier(ctx, h, req, said))
	ctx = timed(ctx)
	// Where it is done is made out from the words as if he had said them on his page.
	hearPlace(ctx, h, &req, "")
	if err = inDefaultProject(ctx, h, &req); err == nil {
		req.controlNotice = say.T("总台派来的：") + "\n" + in.Task + "\n\n" + say.T("做到：%s", in.Done)
		req.modelPrompt = "[总台派来的任务]\n" + in.Task + "\n\n做到什么算完：" + in.Done
		if order != "" {
			req.modelPrompt += "\n\n本人的原话（里面别的事不归你）：「" + shorten(order, 4000) + "」"
		}
		req.modelPrompt += "\n\n本人没在看着这条对话。最后一条回答先给结论，再写改了什么、怎么验证的、没验证什么，总台会转给他。交付终点：项目和本人的固定规则写了怎么上线的，照着做到上线并核对，只提交在本地不算交付；没写上线办法的，做到他能直接用，并写明还差什么。只有删除数据、改密钥或权限、花钱、对外发布（公开仓库、发帖、给别人发消息）而原话里没有写明时，才停下来问他；原话说了先不上线就照办。这里登记不了等待和定时：几分钟能出结果的在本轮里等完；等不完的写明还差什么、要等到什么时候，由总台接着安排。"
		var res SendResult
		if res, err = h.Send(ctx, req); err == nil {
			t.Thread = res.ThreadID
			err = h.store.PlaceDeskTask(ctx, t)
			for _, id := range from {
				_ = h.store.DeskGotOn(ctx, id)
			}
			return map[string]any{"thread_id": res.ThreadID, "title": in.Title, "link": "/c/" + string(res.ThreadID), "device": res.NodeName, "queued": res.Queued,
				"note": "已经派出去了，做完、没做成或者要本人定的时候 Alex 会叫你，不要等。"}, err
		}
	}
	return nil, errors.Join(errors.New(failureReason(ctx, h, err)), h.store.PlaceDeskTask(ctx, store.DeskTask{Event: in.Event, Part: in.Part}))
}

// deskOrder is what the owner said and picked where a chain of events began, and when.
func deskOrder(ctx context.Context, h *Hub, from []string) (req SendRequest, said time.Time) {
	if len(from) == 0 {
		return req, said
	}
	e, err := h.store.DeskEventBy(ctx, from[len(from)-1])
	if err != nil {
		return req, said
	}
	_ = json.Unmarshal([]byte(e.Picks), &req)
	req.ThreadID, req.Channel, req.Prompt = "", "web", ""
	if e.Kind == store.DeskSaid {
		req.Prompt = e.Text
	}
	return req, e.At
}

func deskTask(ctx context.Context, h *Hub, asking domain.Thread, raw json.RawMessage) (any, error) {
	var in struct {
		Thread domain.ThreadID `json:"thread_id"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	th, err := h.store.GetThread(ctx, in.Thread)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return nil, say.Errorf("没有找到这条对话，用 %s 核对编号", recapTool)
	}
	w, err := workOf(ctx, h, waitRequest{Kind: waitThread, After: th.ID})
	if err != nil {
		return nil, err
	}
	state := "还没有结果"
	switch {
	case w.done:
		state = "做完了"
	case w.broke, w.gone, w.dropped:
		state = "没做成"
	case w.goesOn && w.note != "":
		state = "在等本人"
	case w.goesOn:
		state = "在做"
	}
	out := map[string]any{"thread_id": th.ID, "title": plainLabel(feishu.CleanThreadTitle(th.Title), 60), "state": state, "waits_for_him": w.goesOn && w.note != "", "link": linkFor(ctx, h, asking)(th.ID, "")}
	if w.note != "" {
		out["why"] = w.note
	}
	if t, err := h.store.DeskTaskIn(ctx, th.ID); err == nil {
		out["done_when"] = t.Goal
	}
	if text, err := lastAnswerIn(ctx, h, th.ID); err == nil && text != "" {
		out["last_answer"] = headAndTail(text, 6000)
	}
	runs, err := h.store.ListToolRunsByThread(ctx, th.ID, 400)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, run := range runs {
		for _, path := range wrote(run) {
			files = uniqueAppend(files, path)
		}
	}
	if len(files) > 0 {
		out["changed_files"] = files[:min(len(files), 40)]
	}
	return out, nil
}

// deskItem is one of them as a tool shows it.
func deskItem(e store.DeskEvent, most int) map[string]any {
	row := map[string]any{"event_id": e.ID, "kind": e.Kind, "state": e.State, "at": dayAndTime(e.At), "text": headAndTail(e.Text, most)}
	for name, value := range map[string]string{"title": e.Title, "thread_id": string(e.Thread), "note": e.Note} {
		if value != "" {
			row[name] = value
		}
	}
	if e.Urgent {
		row["urgent"] = true
	}
	return row
}

// Asking by ID observes the same queue boundary as listing the inbox.
func availableDeskEvent(ctx context.Context, h *Hub, id string) (store.DeskEvent, error) {
	e, err := h.store.DeskEventBy(ctx, id)
	if err != nil || e.Kind != store.DeskSaid {
		return e, err
	}
	if e.Input == "" && !e.Began {
		return e, sql.ErrNoRows
	}
	if key, ok := strings.CutPrefix(e.Key, store.DeskSaidKey("")); ok {
		f, err := h.store.FollowupBy(ctx, "", key)
		if err == nil && f.Status != store.FollowupSent {
			return e, sql.ErrNoRows
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return e, err
		}
	}
	return e, nil
}

func deskInbox(ctx context.Context, h *Hub, sess domain.Session, raw json.RawMessage) (any, error) {
	var in struct {
		Event string `json:"event_id"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
	}
	if in.Event != "" {
		e, err := availableDeskEvent(ctx, h, in.Event)
		if err != nil {
			return nil, say.Errorf("收件箱里没有 %s", plainLabel(in.Event, 40))
		}
		return deskItem(e, 20000), nil
	}
	out := map[string]any{}
	turn, _ := h.store.SpokenTurn(ctx, sess.ID)
	open, err := deskOpen(ctx, h)
	if err != nil {
		return nil, err
	}
	for name, list := range map[string][]store.DeskEvent{"open": open, "todo": deskIn(ctx, h, store.DeskTodo), "waiting_for_him": deskIn(ctx, h, store.DeskWaiting), "unhandled": deskIn(ctx, h, store.DeskUnhandled)} {
		rows := []map[string]any{}
		for _, e := range list[:min(len(list), 40)] {
			row := deskItem(e, 300)
			if e.State == store.DeskOpen && e.Turn != "" && e.Turn != turn.Command {
				row["handled_elsewhere"] = true // another conversation has it in hand
			}
			rows = append(rows, row)
		}
		out[name] = rows
		if left := len(list) - 40; left > 0 {
			out[name+"_left_out"] = left
		}
	}
	tasks, err := h.store.DeskTasksAtWork(ctx)
	rows := []map[string]any{}
	for _, t := range tasks {
		rows = append(rows, map[string]any{"thread_id": t.Thread, "title": t.Title, "event_id": t.Event, "part": t.Part, "done_when": t.Goal, "since": dayAndTime(t.At)})
	}
	out["at_work"] = rows
	if note := readDeskNote(ctx, h); note.Text != "" {
		out["where_you_were"] = map[string]any{"text": note.Text, "at": dayAndTime(note.At)}
	}
	return out, err
}

func deskIn(ctx context.Context, h *Hub, state store.DeskState) []store.DeskEvent {
	list, _ := h.store.DeskEvents(ctx, state)
	return list
}

func deskSettle(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, raw json.RawMessage) (any, error) {
	var in struct {
		Items []struct {
			Event     string `json:"event_id"`
			As        string `json:"as"`
			Note      string `json:"note"`
			Unchanged bool   `json:"unchanged"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	if len(in.Items) == 0 || len(in.Items) > 50 {
		return nil, say.Errorf("一次写 1 到 50 件")
	}
	states := map[string]store.DeskState{"done": store.DeskSettled, "todo": store.DeskTodo, "waiting": store.DeskWaiting, "dismissed": store.DeskDismissed}
	turn, turnErr := h.store.SpokenTurn(ctx, sess.ID)
	var rows []map[string]any
	for _, it := range in.Items {
		row := map[string]any{"event_id": it.Event, "as": it.As}
		to, known := states[it.As]
		note := strings.TrimSpace(it.Note)
		switch {
		case !known:
			row["error"] = "as 只能是 done、todo、waiting、dismissed"
		case note == "" && to != store.DeskSettled:
			row["error"] = "没有记：要写 note，说明做到哪、等本人做什么，或者为什么不用办"
		case it.Unchanged && to == store.DeskWaiting:
			row["error"] = "没有记：要等本人的不能写 unchanged，照常在回答里告诉他"
		default:
			moved, err := h.store.SettleDeskEvent(ctx, it.Event, to, shorten(note, 500))
			if err != nil {
				return nil, err
			}
			if !moved {
				if e, err := h.store.DeskEventBy(ctx, it.Event); errors.Is(err, sql.ErrNoRows) {
					row["error"] = "收件箱里没有这个编号"
				} else if err == nil {
					row["note"] = "之前已经销账：" + string(e.State)
				}
			}
			if turnErr == nil {
				if _, err = h.store.PutUnchanged(ctx, turn.Command, it.Event, it.Unchanged); err != nil {
					return nil, err
				}
			}
		}
		rows = append(rows, row)
	}
	out := map[string]any{"items": rows}
	// Only what this turn was told of. The rest has a turn of its own.
	if turnErr == nil {
		var left []string
		for _, e := range deskIn(ctx, h, store.DeskOpen) {
			if e.Turn == turn.Command && !e.Quiet() {
				left = append(left, e.ID)
			}
		}
		if len(left) > 0 {
			out["still_open"] = left
		}
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	return out, nil
}

type deskView struct {
	frontDesk
	Ready  bool            `json:"ready"` // a device is there that can take it
	Items  []deskShownItem `json:"items"`
	AtWork int             `json:"at_work"`
}

type deskShownItem struct {
	store.DeskEvent
	Line string `json:"line"`
}

// deskRoutes let the owner switch the desk on, see what it left lying and take that away.
func deskRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/desk", func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) {
			http.Error(w, say.T("仅限本人查看"), http.StatusForbidden)
			return
		}
		ctx := r.Context()
		out := deskView{frontDesk: readDesk(ctx, h), Ready: len(deskDevices(ctx, h)) > 0, Items: []deskShownItem{}}
		if out.On {
			for _, state := range []store.DeskState{store.DeskUnhandled, store.DeskWaiting, store.DeskTodo} {
				for _, e := range deskIn(ctx, h, state) {
					e.Text = shorten(e.Text, 600)
					out.Items = append(out.Items, deskShownItem{e, deskLine(e)})
				}
			}
			tasks, _ := h.store.DeskTasksAtWork(ctx)
			out.AtWork = len(tasks)
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("PUT /api/v1/desk", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			On *bool `json:"on"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.On == nil {
			http.Error(w, say.T("参数错误"), http.StatusBadRequest)
			return
		}
		if err := switchDesk(context.WithoutCancel(r.Context()), h, *in.On); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		h.bus.Publish("config.updated", map[string]any{"desk": *in.On})
		if *in.On {
			go tendDesk(context.WithoutCancel(r.Context()), h)
		}
		writeJSON(w, http.StatusOK, readDesk(r.Context(), h))
	})
	mux.HandleFunc("DELETE /api/v1/desk/events/{event}", func(w http.ResponseWriter, r *http.Request) {
		moved, err := h.store.SettleDeskEvent(r.Context(), r.PathValue("event"), store.DeskDismissed, say.T("本人说不用办了"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !moved {
			http.Error(w, say.T("这件已经处理过了"), http.StatusConflict)
			return
		}
		h.bus.Publish("thread.updated", map[string]any{"thread_id": readDesk(r.Context(), h).Thread})
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
}
