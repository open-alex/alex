package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// feishuShown is what became of a message from Feishu so far: enough for a Hub
// that has just started to bring it to an end.
type feishuShown struct {
	Answer   string           `json:"answer,omitempty"`   // the static reply or the last relay card
	Turn     domain.MessageID `json:"turn,omitempty"`     // the message that began the turn which answers this one
	Card     string           `json:"card,omitempty"`     // the card with the process, as CardKit numbers it
	Message  string           `json:"message,omitempty"`  // the message that shows the card
	Brief    bool             `json:"brief,omitempty"`    // that card is the small one, see feishu_brief.go
	Reaction string           `json:"reaction,omitempty"` // Alex's mark on the message
	State    FeishuTurnState  `json:"state,omitempty"`    // how it ended, unless it went well
	Again    int              `json:"again,omitempty"`    // how often it was to be answered once more
	Anew     bool             `json:"anew,omitempty"`     // the answer came as a message of its own although there was a card
}

func (s feishuShown) visible() bool { return s.Message != "" || s.Reaction != "" || s.State != "" }

var feishuMerged = say.Later("你又补了一句，结果回在后一句下面。")

// feishuReplyKey names the row that answers m, the sentence a turn was asked
// with. What was said on the page has none.
const feishuReplyKey = `'feishu-reply-'||(SELECT CASE WHEN f.sender_id='feishu' THEN f.external_msg_id END FROM messages f
  WHERE f.thread_id=m.thread_id AND f.sender_type='user' AND f.sender_id<>'handoff' AND f.rowid<=m.rowid ORDER BY f.rowid DESC LIMIT 1)`

// turnOf finds the turn a session is in, or was in last, and the key of the row
// that answers it.
func turnOf(ctx context.Context, h *Hub, session domain.SessionID, queued bool) (turn domain.Message, key string, err error) {
	// The message is not in the conversation while it waits again.
	err = h.store.Reader().QueryRowContext(ctx, `SELECT json_extract(i.item,'$.input_message_id') turn, json_extract(i.item,'$.thread_id'), coalesce(`+feishuReplyKey+`,'') FROM instructions i LEFT JOIN messages m ON m.id=turn
 WHERE i.session_id=? AND turn<>'' AND (i.delivery<>'queued' OR ?) ORDER BY i.rowid DESC LIMIT 1`, session, queued).Scan(&turn.ID, &turn.ThreadID, &key)
	return turn, key, err
}

// joinTurn notes which turn answers a message. When it was added to a turn that
// was already going on, it takes the answer over from the messages before it.
func joinTurn(ctx context.Context, h *Hub, id domain.OutboxID, res SendResult) {
	ctx = context.WithoutCancel(ctx)
	turn, key, err := turnOf(ctx, h, res.SessionID, !res.Steered)
	if err == nil && res.Steered {
		for _, row := range waitingReplies(ctx, h, turn.ID, key) {
			switch {
			case row.ID == id:
			case row.shown.visible():
				_, _ = h.store.PatchOutbox(ctx, row.ID, OutboxPayload{Text: say.T(feishuMerged), Shown: feishuShown{State: FeishuTurnStateMerged}})
			default:
				_, _ = h.store.UpdateOutboxStatus(ctx, row.ID, "canceled", 0)
			}
		}
	}
	if err == nil {
		_, err = h.store.PatchOutbox(ctx, id, OutboxPayload{Shown: feishuShown{Turn: turn.ID}})
	}
	if err != nil {
		feishuLog("没记下对话 %s 里的这句由哪一轮来回: %v", res.ThreadID, err)
	}
}

// keepCard notes where a turn is shown, also while the Hub is shutting down.
func keepCard(ctx context.Context, h *Hub, id domain.OutboxID, card FeishuTurnCardSession, brief bool) {
	_, _ = h.store.PatchOutbox(context.WithoutCancel(ctx), id, OutboxPayload{Shown: feishuShown{Card: card.CardID(), Message: card.MessageID(), Brief: brief}})
}

type waitingReply struct {
	domain.OutboxEntry
	shown feishuShown
}

// waitingReplies lists the messages from Feishu that a turn has yet to answer,
// oldest first. Those with a live card are not for others to answer.
func waitingReplies(ctx context.Context, h *Hub, turn domain.MessageID, key string) (list []waitingReply) {
	rows, err := h.store.ListOutbox(ctx, "pending")
	if err != nil {
		feishuLog("没能读出等着回的消息: %v", err)
	}
	for _, row := range rows {
		var p OutboxPayload
		if row.Channel == "feishu" && json.Unmarshal([]byte(row.PayloadJSON), &p) == nil && strings.TrimSpace(p.Text) == "" && (p.Shown.Turn == turn || key != "" && row.IdempotencyKey == key) && !h.feishuLive.holds(row.ID) {
			list = append(list, waitingReply{row, p.Shown})
		}
	}
	return list
}

// takenOverAs finds the message with which another executor was asked to take a
// turn over, or the last of them. If nobody was, the turn is still its own.
func takenOverAs(ctx context.Context, h *Hub, turn domain.MessageID) domain.MessageID {
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT m.id FROM messages t JOIN messages m ON m.thread_id=t.thread_id AND m.rowid>t.rowid AND m.sender_id='handoff'
 WHERE t.id=?1 AND EXISTS (SELECT 1 FROM instructions i WHERE json_extract(i.item,'$.input_message_id')=m.id)
  AND NOT EXISTS (SELECT 1 FROM messages f JOIN instructions i ON json_extract(i.item,'$.input_message_id')=f.id
   WHERE f.thread_id=t.thread_id AND f.rowid>t.rowid AND f.rowid<m.rowid AND f.sender_id<>'handoff')
 ORDER BY m.rowid DESC LIMIT 1`, turn).Scan(&turn)
	return turn
}

// beganBy goes the other way: from the message a turn was asked with to what the
// owner said.
func beganBy(ctx context.Context, h *Hub, turn domain.MessageID) domain.MessageID {
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT f.id FROM messages t JOIN messages f ON f.thread_id=t.thread_id AND f.rowid<=t.rowid AND f.sender_type='user' AND f.sender_id<>'handoff'
	 WHERE t.id=? AND EXISTS (SELECT 1 FROM instructions i WHERE json_extract(i.item,'$.input_message_id')=f.id) ORDER BY f.rowid DESC LIMIT 1`, turn).Scan(&turn)
	return turn
}

// openTurn finds the turn a message began, if it has not ended yet. Whoever took
// it over has it now.
func openTurn(ctx context.Context, h *Hub, thread domain.ThreadID, turn domain.MessageID) (d store.Delivery, open bool, err error) {
	// While an end is being recorded, half of it reads like a turn that broke off,
	// also when that began only after looking whether it did.
	for i := 0; i < 250 && ctx.Err() == nil; i++ {
		ending, before := endingsIn(h, thread)
		if !ending {
			d, open, err = liveTurn(ctx, h, thread, turn)
			if ending, after := endingsIn(h, thread); open || err != nil || !ending && before == after {
				return d, open, err
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return liveTurn(ctx, h, thread, turn)
}

func liveTurn(ctx context.Context, h *Hub, thread domain.ThreadID, turn domain.MessageID) (d store.Delivery, open bool, err error) {
	// Between the two reads a sentence that waited may go out, or its turn may end.
	for range 2 {
		turn = takenOverAs(ctx, h, turn)
		list, err := h.store.LiveTurns(ctx, thread)
		for _, d := range slices.Backward(list) { // whoever took it over last has it now
			if d.Item.InputID == turn {
				return d, true, nil
			}
		}
		if err == nil {
			d.Item.SessionID, err = waitsAgain(ctx, h, thread, turn)
		}
		if err != nil || d.Item.SessionID != "" {
			return d, err == nil, err
		}
	}
	return d, false, nil
}

// endedUnseen tells whether a turn ended before its card was there to hear of
// it. The words are in the row for the outbox worker, or else returned. If
// somebody else took the turn over by then, the card goes on with that one,
// which may be over as well by the time it does.
func endedUnseen(ctx context.Context, h *Hub, t *feishuLiveTurn) (told bool, words string, state FeishuTurnState) {
	var turn, ended domain.MessageID
	for {
		if told, turn = readRow(ctx, h, t.outboxID); told || turn == "" {
			return told, "", ""
		}
		if turn == ended { // and that end has not been written into the row since
			words, state = howItEnded(ctx, h, domain.Message{ID: turn, ThreadID: t.threadID})
			return false, words, state
		}
		d, open, err := openTurn(ctx, h, t.threadID, turn)
		if err != nil {
			return false, "", ""
		}
		by := d.Item.SessionID
		if !open {
			_ = h.store.Reader().QueryRowContext(ctx, `SELECT session_id FROM instructions WHERE json_extract(item,'$.input_message_id')=? ORDER BY rowid DESC LIMIT 1`, takenOverAs(ctx, h, turn)).Scan(&by)
		}
		if sess, err := h.store.GetSession(ctx, by); err == nil && h.feishuLive.move(t, SendResult{SessionID: sess.ID, ThreadID: t.threadID, NodeName: nodeLabel(ctx, h, sess.NodeID), Harness: sess.Harness, Model: sess.Model, Notice: whyNew(ctx, h, sess.ID)}) {
			continue
		}
		if !open {
			ended = turn
			continue
		}
		t.mu.Lock()
		if d.Item.InputID != "" && t.finalText == "" && t.snap.Markdown == "" { // it may have answered before its card was there, or waits to be sent again
			t.hearSoFar(h, d.Item.InputID)
		}
		t.mu.Unlock()
		return false, "", ""
	}
}

// saidUnseen is the answer of a turn that gave it before its card was there to
// hear of it and ended after.
func saidUnseen(ctx context.Context, h *Hub, t *feishuLiveTurn) (told bool, words string) {
	told, turn := readRow(ctx, h, t.outboxID)
	if !told && turn != "" {
		_, words, _, _ = answerTo(ctx, h, domain.Message{ID: turn, ThreadID: t.threadID})
	}
	return told, words
}

// readRow reads the row of a message: whether the words for the outbox worker
// are in it, and the turn that answers it.
func readRow(ctx context.Context, h *Hub, id domain.OutboxID) (told bool, turn domain.MessageID) {
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(json_extract(payload_json,'$.text'),'')<>'', coalesce(json_extract(payload_json,'$.shown.turn'),'') FROM outbox WHERE id=?`, id).Scan(&told, &turn)
	return told, turn
}

// howItEnded is what a message gets to read when its turn ended while no one was
// there to pass that on.
func howItEnded(ctx context.Context, h *Hub, turn domain.Message) (text string, state FeishuTurnState) {
	turn.ID = takenOverAs(ctx, h, turn.ID)
	var status, message string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT i.status, coalesce((SELECT e.content FROM messages e WHERE e.thread_id=m.thread_id AND e.rowid>m.rowid AND e.session_id=i.session_id AND e.sender_type='system'
    AND CASE WHEN i.status='needs_review' THEN e.sender_id='hub-interrupted' ELSE e.content LIKE '[error%' END
    AND NOT EXISTS (SELECT 1 FROM instructions n JOIN messages x ON x.id=json_extract(n.item,'$.input_message_id')
      WHERE n.session_id=i.session_id AND x.rowid>m.rowid AND x.rowid<e.rowid)
    ORDER BY e.rowid LIMIT 1),'')
 FROM instructions i JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id') WHERE m.id=? ORDER BY i.rowid DESC LIMIT 1`, turn.ID).Scan(&status, &message)
	if errors.Is(err, sql.ErrNoRows) {
		return say.T(feishuNeverStarted), FeishuTurnStateFailed
	}
	_, answer, half, _ := answerTo(ctx, h, turn)
	switch {
	case status == "interrupted" && answer != "":
		return closeMarkdownFences(answer) + "\n\n> " + say.T("已停止。"), FeishuTurnStateCanceled
	case status == "interrupted":
		return say.T("已停止。"), FeishuTurnStateCanceled
	case status == "needs_review":
		// A card reopened while the device was settling this turn may have
		// missed its last event. Use the same interruption notice as the page.
		return cmp.Or(message, say.T(feishuResultUnknown)), FeishuTurnStateFailed
	case status == "failed":
		return stopLineIn(ctx, h, turn.ThreadID, turn.ID, status, message), FeishuTurnStateFailed
	case answer != "" && !half:
		return answer, ""
	case status == "done":
		return say.T("已完成。"), ""
	}
	return say.T(feishuResultUnknown), FeishuTurnStateFailed
}

// closeUntold ends the wait of a message whose turn went well without the
// answer having come by since the Hub started.
func closeUntold(ctx context.Context, h *Hub, session domain.SessionID) {
	turn, key, err := turnOf(ctx, h, session, false)
	if err != nil {
		return
	}
	for _, row := range waitingReplies(ctx, h, turn.ID, key) {
		text, state := howItEnded(ctx, h, turn)
		_, _ = h.store.FillOutboxReply(ctx, row.ID, OutboxPayload{Text: text, Shown: feishuShown{State: state}})
	}
}

// takeUpReplies goes on with what the last run left unanswered. Feishu takes
// those messages for delivered.
func takeUpReplies(ctx context.Context, h *Hub) {
	rows, err := h.store.ListOutbox(ctx, "pending")
	if err != nil {
		feishuLog("没能检查上次没处理完的消息: %v", err)
	}
	for _, row := range rows {
		var p OutboxPayload
		// A message that is being taken up now has its turn before it is let go of.
		if row.Channel != "feishu" || json.Unmarshal([]byte(row.PayloadJSON), &p) != nil || !p.Inbound || p.Text != "" || h.feishuLive.knows(strings.TrimPrefix(row.IdempotencyKey, "feishu-reply-")) || h.feishuLive.holds(row.ID) {
			continue
		}
		if p.ChatType != "p2p" { // an earlier version answered groups like this
			_, _ = h.store.UpdateOutboxStatus(ctx, row.ID, "canceled", row.RetryCount)
			continue
		}
		if err := takeUpReply(ctx, h, row, p); err != nil {
			feishuLog("消息 %s 没处理完，也没能说明: %v", p.ReplyTo, err)
		}
	}
}

func takeUpReply(ctx context.Context, h *Hub, row domain.OutboxEntry, p OutboxPayload) error {
	if len(p.Stops) > 0 {
		return nil // the outbox worker sees to it, see followStop
	}
	text, state := say.T(feishuNeverStarted), FeishuTurnStateFailed
	if p.Shown.Turn == "" {
		age := h.startedAt.Sub(row.CreatedAt)
		if p.Kept == nil && (row.ThreadID != "" || age <= 0 || age > 24*time.Hour) {
			return nil // an earlier version left it, and what it waits for is not known
		}
		msg, err := h.store.GetMessageByExternalID(ctx, strings.TrimPrefix(row.IdempotencyKey, "feishu-reply-"))
		if err == nil {
			// Linked before looking for the answer, so one that arrives in between finds the row.
			err = h.store.LinkOutbox(ctx, row.ID, msg.ChatID, msg.ThreadID)
			row.ThreadID, p.Shown.Turn = msg.ThreadID, msg.ID
			_, _ = h.store.PatchOutbox(ctx, row.ID, OutboxPayload{Shown: feishuShown{Turn: msg.ID}})
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err != nil && p.Kept != nil && age <= 24*time.Hour {
			return takeUpKept(ctx, h, row, p)
		}
	}
	if turn := (domain.Message{ID: p.Shown.Turn, ThreadID: row.ThreadID}); turn.ID != "" {
		d, open, err := openTurn(ctx, h, turn.ThreadID, turn.ID)
		if err != nil {
			return err
		}
		if open {
			if rich, ok := h.botClient(ctx, p.BotScope).(FeishuRichClient); ok {
				h.feishuLive.resume(ctx, rich, row, p, d.Item.SessionID)
			}
			return nil
		}
		text, state = howItEnded(ctx, h, turn)
	}
	_, err := h.store.FillOutboxReply(ctx, row.ID, OutboxPayload{Text: text, Shown: feishuShown{State: state}})
	return err
}

func (m *feishuLiveManager) holds(row domain.OutboxID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.turns, func(t *feishuLiveTurn) bool { return t.outboxID == row })
}

// reopen rebuilds what an earlier process knew about a message it was answering.
func (m *feishuLiveManager) reopen(ctx context.Context, client FeishuRichClient, row domain.OutboxEntry, p OutboxPayload, res SendResult) *feishuLiveTurn {
	r := replyTo(ctx, m.hub, p)
	r.target.ThreadID = string(row.ThreadID)
	res.ThreadID = row.ThreadID
	t := m.newTurn(ctx, client, res, r.target, p.Shown.Message != "" && !p.Shown.Brief, row.ID)
	if t.startedAt = row.CreatedAt; p.Shown.Message != "" {
		t.target.ChainAnchorID = p.Shown.Message
		t.cardSess = client.ReopenTurnCard(r.target, p.Shown.Card, p.Shown.Message, m.hub.now().Sub(row.CreatedAt))
	}
	return t
}

// resume keeps showing a turn that outlived the Hub which began to.
func (m *feishuLiveManager) resume(ctx context.Context, client FeishuRichClient, row domain.OutboxEntry, p OutboxPayload, session domain.SessionID) {
	sess, err := m.hub.store.GetSession(ctx, session)
	if err != nil {
		feishuLog("消息 %s 的卡片没能接着更新: %v", p.ReplyTo, err)
		return
	}
	t := m.reopen(ctx, client, row, p, SendResult{SessionID: sess.ID, NodeName: nodeLabel(ctx, m.hub, sess.NodeID), Harness: sess.Harness, Model: sess.Model})
	if p.Shown.Message == "" {
		// The last Hub may have gone before it could note its card. Feishu would
		// take the next one under that number for the same, and not show it.
		t.opts.Again = -int(m.hub.now().UnixMilli())
	}
	m.mu.Lock()
	m.turns = append(m.turns, t)
	t.mu.Lock() // it hears everything from here on, but after what is read now
	m.wg.Go(func() { m.runTurn(t) })
	m.mu.Unlock()
	t.hearSoFar(m.hub, p.Shown.Turn)
	t.mu.Unlock()
	t.wake(true)
}

// settle writes the last words of a turn where the owner saw it going on. When
// the old card does not take them, they come as a new reply.
func (m *feishuLiveManager) settle(ctx context.Context, client FeishuRichClient, row domain.OutboxEntry, p OutboxPayload) error {
	if row.RetryCount > 0 {
		p.Shown.Message = ""
	}
	t := m.reopen(ctx, client, row, p, SendResult{})
	defer t.cancel()
	_, t.snap.Markdown, _, _ = answerTo(ctx, m.hub, domain.Message{ID: p.Shown.Turn, ThreadID: row.ThreadID}) // stays above why it failed
	t.end(p.Text, p.Shown.State)
	return m.finalizeTurn(ctx, t)
}

func (t *feishuLiveTurn) end(words string, state FeishuTurnState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return // whoever ended it knew more than what can be read back
	}
	t.finished, t.snap.State, t.finalText = true, cmp.Or(state, FeishuTurnStateCompleted), words
	if state == FeishuTurnStateFailed {
		t.snap.ErrorMessage, t.finalText = words, ""
	}
}

func (h *Hub) attachPendingFeishuReply(ctx context.Context, threadID domain.ThreadID, session domain.SessionID, command, text string) {
	fillFeishuReply(ctx, h, threadID, session, command, text, "")
}

// fillFeishuReply puts the words that end a turn into the row of the message
// that asked for it. What was asked on the page has no such row.
func fillFeishuReply(ctx context.Context, h *Hub, threadID domain.ThreadID, session domain.SessionID, command, text string, state FeishuTurnState) {
	if threadID == "" {
		return
	}
	var key sql.NullString
	var turn domain.MessageID
	var id, author, done string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT m.id, `+feishuReplyKey+`, i.id, coalesce(json_extract(i.item,'$.author_id'),''),
  coalesce((SELECT group_concat(r.content, char(10)||char(10)) FROM messages r WHERE r.thread_id=m.thread_id AND r.sender_id='`+receiptSender+`' AND r.rowid>(
    SELECT MAX(f.rowid) FROM messages f WHERE f.thread_id=m.thread_id AND f.sender_type='user' AND f.sender_id<>'handoff' AND f.rowid<=m.rowid)),'')
  FROM instructions i JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id')
  WHERE i.id=?1 OR ?1='' AND i.session_id=?2 AND i.delivery<>'queued' ORDER BY i.rowid DESC LIMIT 1`, command, session).Scan(&turn, &key, &id, &author, &done)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			feishuLog("没查到对话 %s 的回答属于哪条消息: %v", threadID, err)
		}
		return
	}
	if author == "condition" {
		if state != "" { // it may have answered before that
			id += "-end"
		}
		followUpWith(ctx, h, threadID, OutboxPayload{Text: text, Woke: turn}, "wake-"+id)
		return
	}
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	if done != "" {
		text += "\n\n" + withAddress(h, done)
	}
	if rows := waitingReplies(ctx, h, turn, key.String); len(rows) > 0 {
		if _, err := h.store.PatchOutbox(ctx, rows[len(rows)-1].ID, OutboxPayload{Text: text, Shown: feishuShown{State: state}}); err != nil {
			feishuLog("没能记下要回的话: %v", err)
		}
	}
}
