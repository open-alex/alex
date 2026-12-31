package hub

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	recapTool = "alex_thread_list"
	// An executor cuts off a tool's result at some 10,000 tokens.
	recapRows, recapText = 30, 7500
)

// recapNote goes with the list, so that it also reaches a conversation in which
// the owner asks in passing.
const recapNote = "回答他时像一个知情的同事在汇报，不要逐条念标题。先说清算的是哪几天、到几点。" +
	"按事情说，几条记录是同一件事就并成一件：做了什么，结果是什么；停了、失败或没做完的说停在哪、为什么；also_still_running 是更早开始、现在还在做的，提一句；还在等他的单独放最后。闲聊一句带过，不算一件事。" +
	"same_matter 是同一件事的另外几条对话，并进这一件说，里面有失败、没做完或等他的也要说到，why 是原因；same_matter_left_out 有就提一句还有几条。" +
	"每件编号，用 link 做成 Markdown 链接，他会接着问「第二个」，那时用 thread_id 取那条的经过再答。" +
	"last_answer 只是摘录，这里没有的不要猜。others_said 是别人在那里说的，不是他说的。他说的是哪段时间，按最可能的算；确实两种都说得通才问他。"

// recapPrompt adds what is needed for a look back
// to the owner's words.
func recapPrompt(now time.Time) string {
	return "\n\n[Alex] 他想知道一段时间里做过什么，或者那时候的某件事后来怎么样。先用 " + recapTool + "（from、to）取那段时间的记录再答。问的是一件事、对得上的又只有一件，就直接说它；有好几件就列出来问他是哪件。他问的如果是用量或花费，不要列做过的事，直接说这里没有，用量在「可观测」页看。现在是 " + dayAndTime(now) + "。"
}

func dayAndTime(t time.Time) string {
	t = t.Local()
	return t.Format("2006-01-02 15:04") + " 周" + string([]rune("日一二三四五六")[t.Weekday()])
}

type listArgs struct {
	From     string          `json:"from"`
	To       string          `json:"to"`
	ThreadID domain.ThreadID `json:"thread_id"`
	Page     int             `json:"page"`
}

// moment reads a time as a model writes it. A day by itself ends with that day.
func moment(text string, end bool) (time.Time, error) {
	text = strings.TrimSpace(text)
	if t, err := time.ParseInLocation(time.DateOnly, text, time.Local); err == nil {
		if end {
			t = t.AddDate(0, 0, 1)
		}
		return t, nil
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", time.DateTime, "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, text, time.Local); err == nil {
			return t, nil
		}
	}
	t, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return t, say.Errorf("时间要写成 2026-12-24 或 2026-12-24 15:00，现在是 %q", text)
	}
	return t, nil
}

// recapped is one matter within a period: a conversation, or all those of a topic.
type recapped struct {
	topic           *store.Topic
	thread          domain.Thread // the one something was said in last
	chat            domain.Chat
	asked, last     string // the first and the last the owner said
	words           []store.SaidLine
	others          string // the last that somebody else did
	said, runs      int
	answer, notice  string // the last answer, and what Alex noted after it
	half            bool
	from, to        time.Time
	threads         []recappedThread
	external        bool // from a group
	question, small bool // all of it begun with a look back, or with small talk
}

type recappedThread struct {
	domain.Thread
	answer, notice string // the last answer, and what Alex noted after it
}

// threadList tells what was going on in a period, or in one conversation.
func threadList(ctx context.Context, h *Hub, asking domain.Thread, args listArgs) (map[string]any, error) {
	now := h.now()
	from, to := now.AddDate(0, 0, -30), now
	size := 20
	var err error
	if args.From != "" {
		if from, err = moment(args.From, false); err != nil {
			return nil, err
		}
		size = recapRows
	}
	if args.To != "" {
		if to, err = moment(args.To, true); err != nil {
			return nil, err
		}
	}
	if to.After(now) {
		to = now
	}
	if args.ThreadID != "" {
		if args.From == "" {
			from = time.Time{}
		}
		return threadCourse(ctx, h, asking, args.ThreadID, from, to)
	}
	matters, own, err := recap(ctx, h, asking, from, to)
	if err != nil {
		return nil, err
	}
	p, err := h.progress(ctx)
	if err != nil {
		return nil, err
	}
	state := p.states()
	link := linkFor(ctx, h, asking)
	page := max(args.Page, 1)
	shown := matters[min((page-1)*size, len(matters)):min(page*size, len(matters))]
	rows := make([]map[string]any, 0, len(shown))
	each := min(900, recapText/max(len(shown), 1))
	for _, m := range shown {
		rows = append(rows, m.row(ctx, h, state, link, to, each))
	}
	out := map[string]any{"now": dayAndTime(now), "period": dayAndTime(from) + " 到 " + dayAndTime(to), "total": len(matters), "matters": rows, "note": recapNote}
	if left := len(matters) - page*size; left > 0 {
		out["left_out"] = fmt.Sprintf("还有 %d 件更早的没有列出，page=%d 接着取；不取就告诉他还有多少件", left, page+1)
	}
	if own > 1 {
		out["this_conversation"] = "现在这条对话没有列进去，在这段时间里他还在这里说过别的，你自己知道"
	}
	// What waits for him may have begun long before, and what is still at work too.
	for name, items := range map[string][]ProgressItem{"also_waiting_for_him": p.Owner, "also_still_running": p.Doing} {
		var rows []map[string]any
		for _, it := range items {
			if it.Thread == asking.ID || len(rows) == 10 || slices.ContainsFunc(matters, func(m recapped) bool {
				return slices.ContainsFunc(m.threads, func(th recappedThread) bool {
					return th.ID == it.Thread || it.Mission != "" && th.MissionID == it.Mission
				})
			}) {
				continue
			}
			row := map[string]any{"title": plainLabel(it.Title, 60), "detail": plainLabel(it.Detail, 80), "since": dayAndTime(it.Since)}
			if it.Thread != "" {
				row["thread_id"] = it.Thread
			}
			if at := link(it.Thread, it.Mission); at != "" {
				row["link"] = at
			}
			rows = append(rows, row)
		}
		if rows != nil && page == 1 {
			out[name] = rows
		}
	}
	return out, nil
}

// states names how each goal and each conversation stands, by its number.
func (p Progress) states() map[string]map[string]string {
	state := map[string]map[string]string{}
	for _, lane := range p.lanes() {
		for _, it := range lane.items {
			key := cmp.Or(string(it.Mission), string(it.Thread))
			if it.Unassigned && it.Phase == "replied" {
				continue // answered, and nobody has said that this finished anything, see state
			}
			if state[key] == nil {
				state[key] = map[string]string{"state": lane.state, "detail": plainLabel(it.Detail, 80)}
			}
		}
	}
	return state
}

// linkFor returns how to write a link to something in the conversation that asks.
// Feishu opens only whole addresses.
func linkFor(ctx context.Context, h *Hub, asking domain.Thread) func(domain.ThreadID, domain.MissionID) string {
	base := ""
	if chat, err := h.store.GetChat(ctx, asking.ChatID); err == nil && chat.Channel == "feishu" {
		if base = webBase(h); base == "" {
			return func(domain.ThreadID, domain.MissionID) string { return "" }
		}
	}
	return func(tid domain.ThreadID, mid domain.MissionID) string {
		switch {
		case mid != "":
			return base + "/missions/" + string(mid)
		case tid != "":
			return base + "/c/" + string(tid)
		}
		return ""
	}
}

// recap puts together what belongs to one matter, the latest first. Left out are
// the conversation that asks, of which it counts what the owner said there, what
// Alex answered without anybody working on it, what he took back, and each look
// back, with what came of these.
func recap(ctx context.Context, h *Hub, asking domain.Thread, from, to time.Time) (matters []recapped, own int, err error) {
	lines, err := h.store.SaidBetween(ctx, from, to, "")
	if err != nil {
		return nil, 0, err
	}
	var ids []domain.ThreadID
	for _, l := range lines {
		if !slices.Contains(ids, l.ThreadID) {
			ids = append(ids, l.ThreadID)
		}
	}
	threads, err := h.store.ThreadsWithWork(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	back, err := h.store.ThreadsBegunBy(ctx, decide.Recap)
	if err != nil {
		return nil, 0, err
	}
	small, err := h.store.ThreadsBegunBy(ctx, decide.Chat)
	if err != nil {
		return nil, 0, err
	}
	topics, err := topicsOf(ctx, h, ids...)
	if err != nil {
		return nil, 0, err
	}
	chats := map[domain.ChatID]domain.Chat{}
	by := map[domain.ThreadID]*recapped{}
	gone := map[domain.ThreadID]*skipped{}
	for _, l := range lines {
		th, known := threads[l.ThreadID]
		if l.ThreadID == asking.ID && l.Kind == "user" && his(l) && !l.Recalled {
			own++
		}
		if !known || l.ThreadID == asking.ID {
			continue
		}
		if gone[th.ID] == nil {
			gone[th.ID] = &skipped{}
		}
		if gone[th.ID].skips(l) {
			continue
		}
		chat, known := chats[th.ChatID]
		if !known {
			if chat, err = h.store.GetChat(ctx, th.ChatID); err != nil {
				chat = domain.Chat{} // an old one without its chat
			}
			chats[th.ChatID] = chat
		}
		key, topic := th.ID, topics[th.ID]
		if topic != nil {
			key = topic.ID
		}
		m := by[key]
		if m == nil {
			m = &recapped{topic: topic, from: l.At, question: true, small: true}
			by[key] = m
		}
		at := slices.IndexFunc(m.threads, func(one recappedThread) bool { return one.ID == th.ID })
		if at < 0 {
			m.threads, at = append(m.threads, recappedThread{Thread: th}), len(m.threads)
		}
		switch one := &m.threads[at]; l.Kind {
		case "user":
			one.notice = ""
		case "assistant":
			one.answer, one.notice = l.Text, ""
		default:
			one.notice = l.Text
		}
		m.thread, m.chat, m.to = th, chat, l.At
		m.external = m.external || domain.IsExternalTrustDomain(chat.TrustDomain)
		m.question, m.small = m.question && back[th.ID], m.small && small[th.ID]
		switch l.Kind {
		case "user":
			if m.notice = ""; l.By == "trigger" {
				m.runs++
			}
			if !his(l) && chat.Channel != "trigger" {
				if l.Who != itself {
					m.others = l.Text
				}
				break
			}
			if m.said++; m.asked == "" {
				m.asked = l.Text
			}
			m.last = l.Text
			if chat.Channel != "trigger" && (l.By == "web" || l.By == "feishu" || l.By == "cli") {
				m.words = append(m.words, l)
			}
		case "assistant":
			m.answer, m.half, m.notice = l.Text, l.Half, ""
		default:
			m.notice = l.Text
		}
	}
	for _, m := range by {
		if m.said == 0 && m.others == "" && m.answer == "" {
			continue
		}
		matters = append(matters, *m)
	}
	slices.SortFunc(matters, func(a, b recapped) int { return cmp.Or(b.to.Compare(a.to), cmp.Compare(b.thread.ID, a.thread.ID)) })
	return matters, own, nil
}

// his tells the owner's words from what others said in a conversation of his and
// from what Alex does there by itself.
func his(l store.SaidLine) bool { return l.Who == "" || l.Who == theOwner }

// skipped tells what of a conversation is nothing that was done: what was taken
// back, and a look back with its answer. What Alex noted there still explains it.
type skipped struct {
	gone takenBack
	asks bool
}

func (s *skipped) skips(l store.SaidLine) bool {
	said := l.Kind == "user"
	asks := said && l.Choice == decide.Recap
	if said && !l.MidTurn {
		s.asks = asks
	}
	return (s.gone.covers(said, l.MidTurn, l.Recalled || l.Moved) || s.asks || asks) && l.Kind != "system"
}

// row describes a matter in about that many characters.
func (m recapped) row(ctx context.Context, h *Hub, state map[string]map[string]string, link func(domain.ThreadID, domain.MissionID) string, to time.Time, size int) map[string]any {
	mid := m.thread.MissionID
	title := feishu.CleanThreadTitle(m.thread.Title)
	r := map[string]any{"thread_id": m.thread.ID, "time": spanOf(m.from, m.to)}
	if mid != "" {
		r["mission_id"] = mid
		if mission, _, err := h.store.GetMission(ctx, mid); err == nil {
			title = mission.Title
			if r["state"] = "已归档"; mission.Status == domain.MissionCompleted {
				r["state"] = "已完成"
			}
		}
	}
	if m.chat.Channel == "trigger" {
		if tr, err := h.store.GetTrigger(ctx, domain.TriggerID(strings.TrimPrefix(m.chat.ExternalChatID, "trigger:"))); err == nil && tr.Name != "" {
			title = tr.Name
		}
		r["scheduled"] = fmt.Sprintf("定时任务「%s」，这段时间跑了 %d 次", plainLabel(title, 48), m.runs)
	}
	runs := m.chat.Channel == "trigger" && !slices.ContainsFunc(m.threads, func(th recappedThread) bool { return th.ChatID != m.chat.ID })
	if m.topic != nil && !runs { // one that ran for a matter does not give it its name
		if mid != "" {
			r["goal"] = title
		}
		title = m.topic.Title
	}
	var open, rest []map[string]any // what has not come to its end is there however much there is
	for _, th := range m.threads {
		if th.ID == m.thread.ID || m.chat.Channel == "trigger" && th.ChatID == m.chat.ID { // the runs are only counted
			continue
		}
		other := map[string]any{"thread_id": th.ID, "title": plainLabel(feishu.CleanThreadTitle(th.Title), 48), "last_answer": headAndTail(th.answer, size/5)}
		is, detail := howFar(th.Thread, state)
		if th.MissionID != "" && is != "" && is != "刚完成" { // a goal that goes on does not tell how each of them stands
			is, detail = threadStates[th.Status], ""
		}
		other["state"] = is
		if why := cmp.Or(whyEnded(th.Status, th.notice), detail); why != "" {
			other["why"] = why
		}
		if slices.Contains([]string{"", "回答完了", "他停掉的", "已回复", "刚完成"}, is) {
			rest = append(rest, other)
		} else {
			open = append(open, other)
		}
	}
	left := max(0, len(rest)-max(0, 5-len(open)))
	if open = append(open, rest[left:]...); open != nil {
		r["same_matter"] = open
	}
	if left > 0 {
		r["same_matter_left_out"] = fmt.Sprintf("同一件事还有 %d 条更早的对话没有列出，都已经结束", left)
	}
	if at := link(m.thread.ID, mid); at != "" {
		r["link"] = at
	}
	asked, last, others := oneLine(m.asked, size/4), oneLine(m.last, size/5), oneLine(m.others, size/5)
	room := size - utf8.RuneCountInString(asked)
	if last == asked || strings.HasPrefix(asked, last) {
		last = ""
	}
	answer := headAndTail(m.answer, max(room-utf8.RuneCountInString(last), size/3))
	if title = plainLabel(title, 48); title == plainLabel(m.asked, 48) {
		asked = ""
	}
	if m.external {
		title, _ = WrapExternalData("history", "title", title)
		if answer != "" {
			answer, _ = WrapExternalData("history", "excerpt", answer)
		}
		asked, last, others = "", "", ""
		r["from_group"] = true
	}
	r["title"] = title
	for key, text := range map[string]string{"he_said": asked, "he_said_last": last, "others_said": others, "last_answer": answer} {
		if text != "" {
			r[key] = text
		}
	}
	if m.said > 1 {
		r["sentences"] = m.said
	}
	if m.half {
		r["answer_broke_off"] = true
	}
	if m.question {
		r["about"] = "这条是从他问做过什么开始的"
	} else if m.small && mid == "" {
		r["about"] = "闲聊"
	}
	if sess, err := h.store.GetLatestSessionByThread(ctx, m.thread.ID); err == nil {
		r["device"] = nameOfDevice(ctx, h, sess.NodeID)
	}
	is, detail := howFar(m.thread, state)
	for key, text := range map[string]string{"state": is, "detail": detail} {
		if text != "" {
			r[key] = text
		}
	}
	if m.thread.UpdatedAt.After(to) && !to.IsZero() && h.now().Sub(to) > time.Minute {
		r["went_on"] = "之后还有进展，state 是现在的"
	}
	if why := whyEnded(m.thread.Status, m.notice); why != "" && !m.external {
		r["why"] = why
	}
	return r
}

// howFar says how far a conversation has come by now.
func howFar(th domain.Thread, state map[string]map[string]string) (is, detail string) {
	if at := state[cmp.Or(string(th.MissionID), string(th.ID))]; at != nil || th.MissionID != "" {
		return at["state"], at["detail"]
	}
	return threadStates[th.Status], ""
}

var threadStates = map[string]string{"completed": "回答完了", "failed": "失败", "interrupted": "他停掉的", "running": "正在做", "starting": "正在做", "queued": "正在做",
	"waiting_approval": "等你", "outcome_unknown": "已中断", "paused_quota": "已中断"}

// whyEnded says in words why a conversation is not at work and not done either.
func whyEnded(status, notice string) string {
	if strings.HasPrefix(notice, "[error") {
		why, _, detail := stopWords(status, notice)
		return strings.TrimSuffix(why+"："+detail, "：")
	}
	if status == "failed" || status == "interrupted" || status == "paused_quota" || status == "outcome_unknown" {
		return oneLine(notice, 160)
	}
	return ""
}

func spanOf(from, to time.Time) string {
	from, to = from.Local(), to.Local()
	switch a, b := from.Format("01-02 15:04"), to.Format("01-02 15:04"); {
	case a == b:
		return a
	case a[:5] == b[:5]:
		return a + "–" + b[6:]
	default:
		return a + " – " + b
	}
}

func oneLine(text string, size int) string {
	return shorten(strings.Join(strings.Fields(scrub(text)), " "), size)
}

// headAndTail keeps how a text begins and how it ends: an answer has its result
// in either place.
func headAndTail(text string, size int) string {
	r := []rune(strings.TrimSpace(scrub(text)))
	if len(r) <= size {
		return string(r)
	}
	return string(r[:size*2/3]) + " … " + string(r[len(r)-size/3:])
}

// threadCourse is how one conversation went, for whoever asks about it again.
func threadCourse(ctx context.Context, h *Hub, asking domain.Thread, id domain.ThreadID, from, to time.Time) (map[string]any, error) {
	th, err := h.store.GetThread(ctx, id)
	if err != nil {
		return nil, say.Errorf("没有找到这条对话，先不带 thread_id 列一遍")
	}
	lines, err := h.store.SaidBetween(ctx, from, to, id)
	if err != nil {
		return nil, err
	}
	chat, _ := h.store.GetChat(ctx, th.ChatID)
	external := domain.IsExternalTrustDomain(chat.TrustDomain)
	var gone takenBack
	lines = slices.DeleteFunc(lines, func(l store.SaidLine) bool {
		return gone.covers(l.Kind == "user", l.MidTurn, l.Recalled || l.Moved) && l.Kind != "system" && !l.Moved
	})
	const most = 24
	out := map[string]any{"thread_id": id, "title": plainLabel(feishu.CleanThreadTitle(th.Title), 60), "status": th.Status}
	if left := len(lines) - most; left > 0 {
		out["left_out"] = fmt.Sprintf("前面还有 %d 条没有列出", left)
		lines = lines[left:]
	}
	each := max(300, recapText/max(len(lines), 1))
	said := make([]map[string]any, 0, len(lines))
	for _, l := range lines {
		text := headAndTail(l.Text, each)
		if external {
			text, _ = WrapExternalData("history", "message", text)
		}
		row := map[string]any{"at": l.At.Local().Format("01-02 15:04"), "from": map[string]string{"user": "他", "assistant": "回答", "system": "Alex"}[l.Kind], "text": text}
		if l.Kind == "user" && !his(l) {
			row["from"] = map[bool]string{true: "Alex", false: "别人"}[l.Who == itself]
		}
		if l.Half {
			row["broke_off"] = true
		}
		if l.Moved {
			row["moved"] = "这句后来挪到别的对话去了"
		}
		said = append(said, row)
	}
	out["said"] = said
	if external {
		out["title"], _ = WrapExternalData("history", "title", out["title"].(string))
		return out, nil
	}
	if at := linkFor(ctx, h, asking)(id, ""); at != "" {
		out["link"] = at
	}
	if sess, err := h.store.GetLatestSessionByThread(ctx, id); err == nil {
		out["device"], out["directory"] = nameOfDevice(ctx, h, sess.NodeID), cmp.Or(sess.WorktreePath, sess.CWD)
	}
	runs, err := h.store.ListToolRunsByThread(ctx, id, 400)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, run := range runs {
		if !run.StartedAt.Before(from) {
			for _, path := range wrote(run) {
				files = uniqueAppend(files, path)
			}
		}
	}
	if len(files) > 0 {
		out["changed_files"] = files[:min(len(files), 40)]
	}
	return out, nil
}
