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
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Only assistant.delta belongs to the transcript. Tool output, internal
// activity and reasoning never become assistant messages or model context.
//
// What an executor has said is a draft until it has a place in the record: in
// front of the step it led to, in the answer, or as what was left when the turn
// ended. All three are taken from the draft, on the page and in Feishu alike.

// hear takes in what an executor says and returns the words to show.
func hear(ctx context.Context, h *Hub, ev protocol.NodeEventParams, sess domain.Session, payload map[string]any) error {
	var p struct {
		Text string `json:"text"`
		Part string `json:"part"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	if p.Text == "" {
		return nil
	}
	id, revision, text, err := h.store.AppendDraft(ctx, sess.ThreadID, sess.ID, ev.Seq, p.Part, p.Text)
	if err != nil {
		return err
	}
	payload["text"], payload["draft_id"], payload["revision"] = text, id, revision
	if h.feishuLive != nil {
		h.feishuLive.OnAssistantDelta(sess.ID, id, revision, text)
	}
	return mendNow(ctx, h, sess, revision)
}

// keepDraft makes a message of what was said and has no place yet, except for
// why it failed: some programs say that as if it were part of the answer.
func keepDraft(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, unfinished bool, why string) error {
	d, err := h.store.OpenDraft(ctx, th.ID, sess.ID)
	if err != nil || d.ID == "" {
		return err
	}
	m := draftMessage(ctx, h, th, sess, d, unfinished, why)
	if m.ID == "" {
		return h.store.DropDraft(ctx, th.ID, d)
	}
	m, half, err := h.store.SettleDraft(ctx, m, d, "", nil)
	if err != nil {
		return err
	}
	_ = h.store.AttachToolRunsToMessage(ctx, sess.ID, m.ID)
	if h.feishuLive != nil {
		h.feishuLive.OnAssistantMessage(sess.ID, m.ID, m.Content, half)
	}
	return mend(ctx, h, th.ID, sess.ID, m.ID, allSaid(d.Said), !unfinished)
}

func draftMessage(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, d store.Draft, unfinished bool, why string) domain.Message {
	if d.ID == "" {
		return domain.Message{}
	}
	text, _, _ := joinAnswer(d.Said, "", "")
	text = strings.TrimSpace(strings.TrimSuffix(text, strings.TrimSpace(why)))
	if text == "" {
		return domain.Message{}
	}
	return fit(ctx, h, domain.Message{ID: domain.MessageID("msg_" + strings.TrimPrefix(d.ID, "part_")),
		ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "assistant", SenderID: string(sess.Harness), Direction: "outbound",
		Content: text, Unfinished: unfinished, CreatedAt: d.Began})
}

// allSaid is all of a turn so far, what stands in front of its steps included.
func allSaid(said []store.Said) string {
	var parts []string
	for _, p := range said {
		parts = append(parts, p.Text)
	}
	return strings.Join(parts, "\n\n")
}

// keepLeftDrafts is for words that came after their turn had been given up. Whoever
// is still at work says more: its words stay open until it stops.
func keepLeftDrafts(ctx context.Context, h *Hub, node domain.NodeID, working []domain.SessionID) {
	left, err := h.store.LeftDrafts(ctx, node)
	for _, id := range left {
		if slices.Contains(working, id) {
			continue
		}
		sess, sErr := h.store.GetSession(ctx, id)
		th, tErr := h.store.GetThread(ctx, sess.ThreadID)
		if err = cmp.Or(sErr, tErr); err == nil {
			err = keepDraft(ctx, h, th, sess, true, "")
		}
		h.bus.Publish("thread.updated", map[string]any{"thread_id": sess.ThreadID})
	}
	if err != nil {
		deviceLog.Printf("device %q: some last words are not kept yet: %v", node, err)
	}
}

// takeAnswer stores what an executor calls its answer, or what it had said when
// the owner cut in and the turn went on.
func takeAnswer(ctx context.Context, h *Hub, ev protocol.NodeEventParams, th domain.Thread, sess domain.Session, meta turnMeta) error {
	var p struct {
		Text          string `json:"text"`
		LastAnswer    int    `json:"last_answer"`
		Truncated     bool   `json:"truncated"`
		TranscriptRef string `json:"transcript_ref"`
		GoesOn        bool   `json:"goes_on"`
		Unfinished    bool   `json:"unfinished"`
		Turn          string `json:"turn"`
	}
	_ = json.Unmarshal(ev.Payload, &p)
	if p.GoesOn {
		return keepDraft(ctx, h, th, sess, p.Unfinished, "")
	}
	last := p.Text
	if p.LastAnswer > 0 && p.LastAnswer < len(p.Text) {
		last = p.Text[len(p.Text)-p.LastAnswer:]
	}
	d, err := h.store.OpenDraft(ctx, th.ID, sess.ID)
	if err != nil {
		return err
	}
	text, rest, front := joinAnswer(d.Said, p.Text, last)
	if p.Truncated && d.Text != "" { // an older device sends only the head and the tail
		text, rest, front, p.Truncated, p.TranscriptRef = strings.TrimSpace(d.Text), "", nil, false, ""
	}
	if !p.Truncated && !p.Unfinished {
		text = textWrap(ctx, h, th, sess, commandID(meta.ID, meta.Command), text)
	}
	if last = strings.TrimSpace(last); !strings.HasSuffix(text, last) {
		last = text
	}
	h.mu.Lock()
	turn := h.turnPrompt[sess.ID]
	if turn.extensionOwner && turn.recognition != nil {
		turn.hasAnswer = sess.Harness == domain.HarnessCC || last != "" || p.Truncated
		h.turnPrompt[sess.ID] = turn
	}
	h.mu.Unlock()
	if sess.Harness == domain.HarnessCC && turn.extensionOwner && turn.recognition != nil {
		if p.Truncated {
			text, p.Truncated, p.TranscriptRef = unreadableRecognition(), false, ""
		} else {
			text = h.collectProjectAnswer(ctx, th.ID, sess.ID, *turn.recognition, last)
		}
		rest, front = "", nil
	}
	var replyID domain.MessageID
	if id := commandID(meta.ID, meta.Command); id != "" {
		replyID = domain.MessageID(recordID("msg_", id, ev))
	}
	at, err := readBefore(ctx, h, sess.ID, d)
	if err != nil {
		return err
	}
	msg, half, writeErr := h.store.SettleDraft(ctx, fit(ctx, h, domain.Message{ID: replyID,
		ChatID:        th.ChatID,
		ThreadID:      th.ID,
		SessionID:     sess.ID,
		SenderType:    "assistant",
		SenderID:      string(sess.Harness),
		Direction:     "outbound",
		Content:       text,
		Truncated:     p.Truncated,
		TranscriptRef: p.TranscriptRef,
		CreatedAt:     at,
	}), d, rest, front)
	if writeErr != nil {
		if replyID == "" {
			return writeErr
		}
		// An ACK may have been lost after persisting the reply.
		var present bool
		if err := h.store.Reader().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM messages WHERE id=? AND thread_id=? AND session_id=?)", replyID, th.ID, sess.ID).Scan(&present); err != nil || !present {
			return writeErr
		}
	}
	if err := noteForkPoint(ctx, h, cmp.Or(replyID, msg.ID), p.Turn); err != nil {
		return err
	}
	if meta.ID == "" && meta.Command != "" {
		if err := h.store.LinkChatReply(ctx, meta.Command, sess.ID, msg.ID, len(last)); err != nil {
			return err
		}
	}
	if meta.ID != "" {
		if err := h.store.LinkMissionReply(ctx, th.MissionID, meta.ID, sess.ID, msg.ID, last); err != nil {
			return err
		}
	}
	if writeErr != nil {
		return nil
	}
	_ = h.store.AttachToolRunsToMessage(ctx, sess.ID, msg.ID)
	if h.feishuLive == nil || !h.feishuLive.OnAssistantMessage(sess.ID, msg.ID, msg.Content, half) {
		h.attachPendingFeishuReply(ctx, th.ID, sess.ID, commandID(meta.ID, meta.Command), msg.Content)
	}
	return mend(ctx, h, th.ID, sess.ID, msg.ID, allSaid(d.Said)+"\n\n"+p.Text, true)
}

// sinceThen is what an executor that goes on in its own conversation cannot know
// of it.
func sinceThen(ctx context.Context, h *Hub, now domain.Session, words []domain.Message) (string, error) {
	half, err := halfOfTheLast(ctx, h, now)
	gone, e := movedAway(ctx, h, now.ThreadID, words)
	return strings.TrimSpace(gone + "\n" + half), cmp.Or(err, e)
}

// halfOfTheLast is for an executor that goes on in its own conversation. It keeps
// no record of an answer that it was cut off in, so it would write another one.
func halfOfTheLast(ctx context.Context, h *Hub, now domain.Session) (string, error) {
	list, err := h.store.ListMessages(ctx, now.ThreadID, 100)
	if err != nil {
		return "", err
	}
	i := len(list) - 1
	for i >= 0 && list[i].SenderType != "assistant" {
		i--
	}
	if i < 0 || !list[i].Unfinished {
		return "", nil
	}
	if from, err := h.store.GetSession(ctx, list[i].SessionID); err != nil || from.CLISessionRef != now.CLISessionRef {
		return "", err
	}
	for asked := i - 1; asked >= 0; asked-- {
		if list[asked].SenderType == "user" {
			if placed, err := h.store.RoutesInThread(ctx, now.ThreadID); err != nil || list[asked].Recalled || placed[list[asked].ID].MovedTo != "" {
				return "", err // the answer goes with the words he took back or put elsewhere
			}
			break
		}
	}
	s := seamOf(list[i].Content)
	note := halfWritten(s, "你上一次的回答写到一半断了。本人让你继续时，")
	if note == "" {
		return "", nil
	}
	return note, expectAgain(ctx, h, now.ID, list[i].ID)
}

// movedAway names what the owner put into another conversation since the executor
// was last asked something. It heard that, and would do it here with the next words.
func movedAway(ctx context.Context, h *Hub, tid domain.ThreadID, now []domain.Message) (string, error) {
	placed, err := h.store.RoutesInThread(ctx, tid)
	list, e := h.store.ListMessages(ctx, tid, 100)
	if err = cmp.Or(err, e); err != nil {
		return "", err
	}
	var gone []string
	for _, m := range slices.Backward(list) {
		if m.SenderType != "user" || slices.ContainsFunc(now, func(n domain.Message) bool { return n.ID == m.ID }) {
			continue
		}
		if placed[m.ID].MovedTo == "" {
			break
		}
		gone = append(gone, "「"+clip(strings.Join(strings.Fields(m.Content), " "), 300)+"」")
	}
	if len(gone) == 0 {
		return "", nil
	}
	slices.Reverse(gone)
	return "[已经挪走] 本人把这些话改到了别的对话，那边会做：" + strings.Join(gone, "、") + "。这里不要做它们，也不用提。", nil
}

// halfWritten shows an executor what it had written, and where to begin again. A
// few words are not worth it.
func halfWritten(s seam, why string) string {
	if utf8.RuneCountInString(strings.TrimSpace(s.Keep+s.Again)) < 40 {
		return ""
	}
	text := "[没写完的回答] " + why
	if s.Again == "" {
		text += "从断的地方接着往下写，别从头重写，也别重复下面这段。这些字本人已经看到，会留在页面上，你自己的记录里没有：\n"
		return text + bothEnds(strings.TrimSpace(s.Keep), 4000)
	}
	if s.Block {
		text += "从下面「断在这里」的第一个字起，把这一整段照原样重新写一遍，里面已经写完的几行也要写上，再接着往下写：你新写的会在页面上换掉这一段。"
	} else {
		text += "从下面「断在这里」的第一个字起，把断掉的这一条重新写完整，再接着往下写。它要能单独看懂：表格带着表头，代码带着代码框，别只补后半句。"
	}
	if strings.TrimSpace(s.Keep) == "" {
		return text + "这些你自己的记录里没有。\n断在这里：\n" + s.Again
	}
	return text + "「已经写好」的会留在页面上，不要再写一遍，也别从头重写。这些你自己的记录里没有。\n已经写好：\n" + bothEnds(strings.TrimSpace(s.Keep), 3000) + "\n断在这里：\n" + s.Again
}

// joinAnswer puts together what the owner has read in a turn and what the executor
// calls its answer, everything once and in the order it was said. It goes by whole
// paragraphs of the executor's, from the last one back: some name only the last of
// them as their answer, and Claude may have answered before a step as well. last is
// the last answer. rest was said after it and is no part of it. front has the steps
// that had some of the answer in front of them, with what stays there.
func joinAnswer(said []store.Said, answer, last string) (text, rest string, front map[string]string) {
	held, from, to := make([]bool, len(said)), -1, -1
	left := strings.TrimSpace(answer)
	front = map[string]string{}
	for i, p := range slices.Backward(said) {
		words, todo := strings.TrimSpace(p.Text), strings.TrimSpace(left)
		if words == "" || todo == "" {
			continue
		}
		before, whole := strings.CutSuffix(todo, words)
		switch {
		case whole && p.Step != "" && (before == "" || strings.HasSuffix(before, "\n")):
			front[p.Step] = ""
		case whole && p.Step == "":
		case p.Step == "" && to < 0 && strings.HasSuffix(words, todo):
			before = "" // it calls only the end of what it said its answer
		default:
			continue
		}
		held[i], from, to, left = true, i, max(to, i), before
	}
	var parts []string
	add := func(words string) { // the same again, or with more to it, is there once
		if words = strings.TrimSpace(words); words != "" {
			parts = append(slices.DeleteFunc(parts, func(p string) bool { return strings.HasPrefix(words, p) }), words)
		}
	}
	for i, p := range said {
		words := strings.TrimSpace(p.Text)
		if i == from { // before it comes what was kept until now, maybe in the middle of a sentence
			if strings.HasSuffix(left, "\n") {
				add(left)
			} else {
				words = left + words
			}
		}
		stays, took := front[p.Step]
		switch {
		case held[i] || p.Step == "" && (i < to || to < 0):
			add(words)
		case p.Step == "":
			rest = strings.TrimSpace(rest + "\n\n" + words)
		case took:
			front[p.Step] = strings.TrimSpace(stays + "\n\n" + words)
		}
	}
	if to < 0 {
		add(strings.TrimSuffix(answer, last))
		add(last)
	} else if strings.HasPrefix(parts[len(parts)-1], rest) {
		rest = "" // it broke off while it said the same again
	}
	return strings.Join(parts, "\n\n"), rest, front
}

// fit keeps a message at a size that the database and the page can take. The
// whole text comes along as a file then.
func fit(ctx context.Context, h *Hub, m domain.Message) domain.Message {
	if len(m.Content) <= domain.MaxMessageBytes {
		return m
	}
	note := say.T("这段太长，后面的没有存下来。")
	if h.assets != nil {
		file, err := h.assets.Store(ctx, strings.NewReader(m.Content), say.T("全文")+".md", "text/markdown; charset=utf-8", m.SessionID, "", 0)
		if err == nil {
			note = say.T("这段太长，这里只放了开头，全文在附件里。")
			m.Attachments = append(m.Attachments, domain.MessageAttachment{ID: file.ID, Name: file.Name, ContentType: file.ContentType, SizeBytes: file.SizeBytes, URL: "/api/v1/assets/" + file.ID})
		}
	}
	m.Content = feishu.CloseMarkdownFences(strings.ToValidUTF8(m.Content[:domain.MaxMessageBytes], "")) + "\n\n> " + note
	m.Truncated = true
	return m
}

// Both ends of a native tool step can be the first evidence of a file edit.
func showToolStep(ctx context.Context, h *Hub, run domain.ToolRun, command, event string, payload map[string]any) error {
	if err := startsDeskWork(ctx, h, run, command); err != nil {
		return err
	}
	run = bareStep(run)
	label := protocol.HumanizeTool(run.Tool)
	payload["tool_run"], payload["display_name"], payload["is_internal"] = run, label.DisplayName, label.IsInternal
	if h.feishuLive != nil {
		if event == protocol.EventToolStarted {
			h.feishuLive.OnToolStarted(run.ThreadID, run.SessionID, run)
		} else {
			h.feishuLive.OnToolCompleted(run.ThreadID, run.SessionID, run)
		}
	}
	return nil
}

func (h *Hub) recordGatewayTool(ctx context.Context, run domain.ToolRun) {
	tr, err := h.store.StartStep(ctx, run)
	if err != nil {
		return
	}
	label := protocol.HumanizeTool(tr.Tool)
	h.bus.Publish(protocol.EventToolCompleted, map[string]any{"thread_id": run.ThreadID, "session_id": run.SessionID, "tool_run": tr, "display_name": label.DisplayName, "is_internal": label.IsInternal})
}

// Older Hubs stored only the final assistant message. A local
// node's acknowledged journal can fill the gaps without mutating history.
// Remote and missing journals keep the original tool-only presentation.
func (h *Hub) restorePublicProgress(ctx context.Context, runs []domain.ToolRun) {
	if h.cfg.HomeDir == "" {
		return
	}
	bySession := map[domain.SessionID]map[string]string{}
	for _, run := range runs {
		if !run.LegacyProgress || run.Kind == "thinking" || run.MessageID == "" {
			continue
		}
		if bySession[run.SessionID] == nil {
			bySession[run.SessionID] = map[string]string{}
		}
		bySession[run.SessionID][run.ID] = ""
	}
	if len(bySession) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	byNode := map[string]map[domain.SessionID]map[string]string{}
	for id, calls := range bySession {
		path := journalHere(ctx, h, id)
		if path == "" {
			continue
		}
		if byNode[path] == nil {
			byNode[path] = map[domain.SessionID]map[string]string{}
		}
		byNode[path][id] = calls
	}
	for path, wanted := range byNode {
		if node.ReadJournalProgress(ctx, path, wanted) != nil {
			continue
		}
		for i, r := range runs {
			if text := wanted[r.SessionID][r.ID]; r.LegacyProgress && text != "" {
				runs[i].ProgressBefore = store.RedactAndBoundPreview(text, domain.MaxMessageBytes)
			}
		}
	}
}
