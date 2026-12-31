package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// restPatience is how long a sentence that is said anew waits for the turn under
// way to stop.
const restPatience = 20 * time.Second

// sayAnew is for a sentence of his that the owner has rewritten. It takes the place
// of the old one: that one and all that came after it do not count any more, and
// the conversation goes on from what was said before. What was done meanwhile, to
// files or elsewhere, is not undone.
func sayAnew(ctx context.Context, h *Hub, req SendRequest) (SendResult, error) {
	old, err := replaceable(ctx, h, req)
	if err != nil {
		return SendResult{}, err
	}
	if err = clearAfter(ctx, h, req, old); err != nil {
		return SendResult{}, err
	}
	ctx, release := hold(ctx, h, req.ThreadID)
	defer release()
	if _, busy, err := underWay(ctx, h, req.ThreadID); err != nil {
		return SendResult{}, err
	} else if busy {
		return SendResult{}, errStillBusy
	}
	th, err := h.store.GetThread(ctx, req.ThreadID)
	if err != nil {
		return SendResult{}, err
	}
	req.message = cmp.Or(req.message, domain.MessageID(domain.NewID("msg")))
	err = h.store.ReplaceFrom(ctx, th.ID, old.ID, req.message)
	if errors.Is(err, sql.ErrNoRows) { // another page was faster
		return SendResult{}, errNotReplaceable
	}
	if err != nil {
		return SendResult{}, err
	}
	var res SendResult
	words := old.Content
	old.Recalled = true
	if err = unsay(ctx, h, old, words); err == nil {
		res, err = sendInto(ctx, h, req)
	}
	if err != nil {
		// Nothing took the place of what was there.
		back := context.WithoutCancel(ctx)
		return SendResult{}, errors.Join(err, h.store.RestoreReplaced(back, th.ID, old.ID, req.message),
			h.store.ChangeThread(back, th.ID, th.Title, nil), h.store.SetSystemState(back, feishu.Unnamed(th.ID), ""))
	}
	h.bus.Publish("message.recalled", map[string]any{"message_id": old.ID, "thread_id": th.ID})
	return res, nil
}

var (
	errStillBusy      = feishu.RefusalError(say.Later("上一轮还没停下，这句没有改。等它停下再发一次"))
	errNotReplaceable = feishu.RefusalError(say.Later("这句改不了：它已经被改过、撤回或挪走了。刷新后再看"))
)

// replaceable finds the sentence that is to be said anew, if the owner may do that.
func replaceable(ctx context.Context, h *Hub, req SendRequest) (domain.Message, error) {
	if !ownWords(ctx, h, req) {
		return domain.Message{}, errHisWords
	}
	if err := notOfAGroup(ctx, h.store, req.ThreadID); err != nil {
		return domain.Message{}, err
	}
	words, err := h.store.Words(ctx, []domain.MessageID{req.Replaces}, 0)
	if err != nil {
		return domain.Message{}, err
	}
	m, there := words[req.Replaces]
	if !there || m.ThreadID != req.ThreadID || m.SenderType != "user" || m.Recalled {
		return m, errNotReplaceable
	}
	others, err := h.store.SaidByOthers(ctx, m.ThreadID, theOwner, "")
	if err != nil {
		return m, err
	}
	routes, err := h.store.RoutesInThread(ctx, m.ThreadID)
	if err != nil {
		return m, err
	}
	if others[m.ID] || routes[m.ID].MovedTo != "" {
		return m, errNotReplaceable
	}
	last, err := h.store.GetLatestSessionByThread(ctx, m.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		return m, nil
	}
	return m, cmp.Or(err, inATerminal(ctx, h, req, last))
}

// clearAfter ends what still goes on after a sentence: words that wait, the turn
// under way, and whatever would have the conversation go on by itself.
func clearAfter(ctx context.Context, h *Hub, req SendRequest, old domain.Message) error {
	tid := req.ThreadID
	forget := func() error { // first, or the next one goes out as soon as the turn has stopped
		held, release := hold(ctx, h, tid)
		defer release()
		waiting, err := h.store.Followups(held, tid)
		for _, f := range waiting {
			if f.At.Before(old.CreatedAt) || f.Status != store.FollowupHeld && f.Status != store.FollowupUnsent {
				continue
			}
			err = cmp.Or(err, dropHere(held, h, f.ID, say.T("前面的一句改了重发，这句不会再发。"), say.T("你改了前面的一句重发")))
		}
		return err
	}
	if err := forget(); err != nil {
		return err
	}
	if h.AtRest(ctx, tid) {
		_, e1 := callOffHandover(ctx, h, tid)
		_, e2 := stopParallel(ctx, h, tid, "")
		stopContinuation(ctx, h, tid)
		_, e3 := endChoice(ctx, h, tid, store.ChoiceStopped)
		_, e4 := callOffLimitWait(ctx, h, tid, "")
		return cmp.Or(e1, e2, e3, e4)
	}
	if _, err := h.InterruptThread(ctx, tid, ""); err != nil {
		return err
	}
	for until := time.Now().Add(restPatience); !h.AtRest(ctx, tid); {
		if time.Now().After(until) {
			return errStillBusy
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return forget() // said while it was stopping
}

// goesBackTo finds the session that a conversation goes on from after a sentence
// was said anew. It reports false if nothing came before that sentence.
func goesBackTo(ctx context.Context, h *Hub, tid domain.ThreadID, now domain.MessageID) (sess domain.Session, any bool, err error) {
	var id domain.SessionID
	err = h.store.Reader().QueryRowContext(ctx, `SELECT i.session_id FROM instructions i JOIN messages m ON m.id=json_extract(i.item,'$.input_message_id')
 WHERE m.thread_id=? AND m.id<>? AND m.replaced_by='' AND m.recalled=0 ORDER BY m.rowid DESC,i.rowid DESC LIMIT 1`, tid, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return sess, false, nil
	}
	if err == nil {
		sess, err = h.store.GetSession(ctx, id)
	}
	return sess, err == nil, err
}

// cutBefore has the new session know what was said before that sentence, word for
// word, if the executor can cut the session off there. Else a note has to do.
func cutBefore(ctx context.Context, h *Hub, m handoff, revision string) (*protocol.Fork, error) {
	from := m.from
	if from.Harness != m.to.Harness || from.NodeID != m.to.NodeID {
		return nil, nil
	}
	// It knows his profile for good, and this turn may not.
	if known, err := knownSessions(ctx, h, m); err != nil || !known[from.ID] {
		return nil, err
	}
	if forget, err := mustForget(ctx, h, from, revision); err != nil || forget {
		return nil, err
	}
	// Only an answer ends a turn. After one that broke off, or in the middle of one,
	// there is nowhere to cut.
	var last domain.MessageID
	err := h.store.Reader().QueryRowContext(ctx, `SELECT iif(sender_type='assistant' AND unfinished=0,id,'') FROM messages
 WHERE thread_id=? AND id<>? AND replaced_by='' AND recalled=0 AND sender_type IN ('user','assistant') ORDER BY rowid DESC LIMIT 1`, m.thread.ID, m.said).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) || err == nil && last == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fork, at, err := forkAfter(ctx, h, last)
	if err != nil || fork == nil || at.ID != from.ID {
		return nil, err
	}
	fork.Note, err = handoffNote(ctx, h, m)
	return fork, err
}

// notUndone tells the next turn that what is gone from the conversation may
// still have left something behind.
func notUndone(ctx context.Context, h *Hub, tid domain.ThreadID, by domain.MessageID) (string, error) {
	var did bool
	err := h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages m JOIN tool_runs r ON r.message_id=m.id AND r.thread_id=m.thread_id
 WHERE m.thread_id=?1 AND m.replaced_by IN (?2,?2||'/recalled') AND r.kind NOT IN ('thinking','search'))`, tid, by).Scan(&did)
	if err != nil || !did {
		return "", err
	}
	return `[Alex 的记录] 用户这句是改写后重发的，原来那句和它之后的对话已经作废，不用接着做。作废的那几轮用过工具，改过的文件、跑过的命令没有还原：以目录现状为准，不要当成你做过的，也不要自行撤销。`, nil
}
