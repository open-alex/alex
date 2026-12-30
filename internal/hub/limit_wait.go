package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A turn that ran out of quota, and that nobody can take over, goes on by itself
// when its executor said that the quota is back. It is the last turn of its
// conversation until then: whatever is said, stopped or begun there makes the record
// worth nothing. What is due goes out with everything else that does so by itself,
// see sendWaiting.

const (
	limitWaitKey  = store.LimitWaitKey
	limitWaitMost = 3 // times that one thing waits
)

type limitWait struct {
	Parts []quotaPart        `json:"parts,omitempty"` // only session IDs and the first relevant steps
	Turn  string             `json:"turn"`            // the one that ran out
	Said  domain.MessageID   `json:"said"`            // what it was to do
	Asked []domain.MessageID `json:"asked"`           // that, and all else he has asked there that is not done, the earliest first
	Next  domain.MessageID   `json:"next"`            // what Alex says to go on. It is on record before, so that it says that once
	At    time.Time          `json:"at"`              // when it ran out
	Until time.Time          `json:"until"`
	Round int                `json:"round"`
	Over  bool               `json:"over,omitempty"` // it has waited often enough, and he decides
	Past  bool               `json:"past,omitempty"` // he has said something since, and that decides. Kept for what is not done
	Copy  string             `json:"copy,omitempty"` // where it worked, if not in his directory

	last store.Delivery
	raw  string
	dead bool // nobody goes on with any of it, whatever he says next
}

// believable is when an executor says that its quota is back, or 0 if that cannot be
// true. No window of theirs is longer than a week, and a clock may be off by a little.
func believable(resets int64, now time.Time) int64 {
	if at := time.Unix(resets, 0); at.Before(now.Add(-time.Hour)) || at.After(now.Add(8*24*time.Hour)) {
		return 0
	}
	return resets
}

// limitWaitIn reads what waits in a conversation, if that still counts. What nobody can
// read does not, and is cleared away with the rest, see goOnAfterLimit.
func limitWaitIn(ctx context.Context, h *Hub, tid domain.ThreadID) (w limitWait, counts bool, err error) {
	raw, err := h.store.GetSystemState(ctx, limitWaitKey+string(tid))
	if errors.Is(err, sql.ErrNoRows) {
		return w, false, nil
	}
	if err != nil {
		return w, false, err
	}
	if json.Unmarshal([]byte(raw), &w) != nil {
		return limitWait{raw: raw, dead: true}, false, nil
	}
	w.raw = raw
	var status string
	w.last, status, err = h.store.LastTurn(ctx, tid)
	if errors.Is(err, sql.ErrNoRows) {
		w.dead = true
		return w, false, nil
	}
	if err != nil {
		return w, false, err
	}
	it := w.last.Item
	latest := it.ID == w.Turn
	if status == string(domain.SessionDetachedExternal) || latest && (it.StopAt != nil || status != string(domain.SessionPausedQuota)) {
		w.dead = true
		return w, false, nil
	}
	err = h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM threads WHERE id=? AND archived_at<>'') OR EXISTS(SELECT 1 FROM messages WHERE id=? AND recalled<>0)`, tid, w.Said).Scan(&w.dead)
	return w, latest && !w.Past && !w.dead, err
}

// limitWaits lists them all, those that are over as well.
func limitWaits(ctx context.Context, h *Hub) (map[domain.ThreadID]limitWait, error) {
	kept, err := h.store.SystemStates(ctx, limitWaitKey)
	out := map[domain.ThreadID]limitWait{}
	for id := range kept {
		w, counts, e := limitWaitIn(ctx, h, domain.ThreadID(id))
		if err = cmp.Or(err, e); counts {
			out[domain.ThreadID(id)] = w
		}
	}
	return out, err
}

// goesOnByItself lists the last turns of conversations where Alex will do something
// without being asked again: begin what waits, or go on after a limit.
func goesOnByItself(ctx context.Context, h *Hub, tid domain.ThreadID) ([]store.Delivery, error) {
	list, err := yetToBegin(ctx, h, tid)
	waits, e := limitWaits(ctx, h)
	for id, w := range waits {
		if !w.Over && (tid == "" || tid == id) && !slices.ContainsFunc(list, func(d store.Delivery) bool { return d.Item.ID == w.Turn }) {
			list = append(list, w.last)
		}
	}
	return list, cmp.Or(err, e)
}

// comesAfterLimit tells whether a step of a goal is to begin after what waits in its
// conversation. What he has given since then decides what is done there.
func comesAfterLimit(ctx context.Context, h *Hub, it store.MissionMailboxItem) bool {
	w, waits, err := limitWaitIn(ctx, h, it.ThreadID)
	return err != nil || waits && !w.Over && (it.OwnerEntry == "" || it.EnqueuedAt.Before(w.At))
}

// waitForQuota has the turn that has just run out of quota go on when that is back, and
// reports whether it will. It returns the line to tell the owner, and what else he hears.
// alone is what he was told already of why nobody takes it over.
func waitForQuota(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, command string, broke trouble, input turnInput, alone string) (line string, waits bool, err error) {
	tell := func(line string) string { return strings.TrimSpace(line + "\n\n" + alone) }
	plain := stopLine(string(domain.SessionPausedQuota), broke.String())
	last, _, err := h.store.LastTurn(ctx, th.ID)
	if err != nil {
		return tell(plain), false, err
	}
	it := last.Item
	// The quota time is a report from the executor, not a scheduled retry.
	// Only explain this choice to the owner when no one took over the turn.
	if broke.class == domain.ErrQuotaExhaust && !broke.copyPending && it.ID == command && input.onlyTool == "" &&
		fullQuotaForOwner(ctx, h, th, sess, it) {
		plain = whyStopped(string(domain.SessionPausedQuota), broke.String(), h.now()).manualQuota().line()
	}
	// What others ask is not taken up again, and without limits nothing begins that he does
	// not look at.
	if broke.class != domain.ErrQuotaExhaust || broke.resets == 0 || it.ID != command || it.Others || input.onlyTool != "" || free(sess) || !h.localProfileAllowed(ctx, th) {
		return tell(plain), false, nil
	}
	if his, err := asksHimself(ctx, h, last); err != nil || !his {
		return tell(plain), false, err
	}
	asked, err := h.store.ChoicesIn(ctx, th.ID)
	if err != nil {
		return tell(plain), false, err
	}
	if slices.ContainsFunc(asked, func(c store.Choice) bool {
		return c.State == store.ChoiceOpen || c.State == store.ChoiceDismissed && c.Turn == command
	}) {
		return tell(plain), false, nil // his answer comes first
	}
	acts, err := h.store.ActsAfter(ctx, sess.ID, input.mark)
	if err != nil {
		return tell(plain), false, err
	}
	if open := openSteps(acts); open != "" {
		if alone == "" {
			alone = aside(ctx, h, th, sess, say.T("额度恢复后不会自己接着做：停下的时候%s还没有结果，不知道做没做成。先核对一下，再说「继续」。", open))
		}
		return tell(plain), false, nil
	}
	w := limitWait{Turn: it.ID, Said: ledTo(ctx, h, it.InputID), Next: domain.MessageID(domain.NewID("msg")), At: h.now(), Until: time.Unix(broke.resets, 0).UTC(), Round: 1, Copy: sess.WorktreePath, last: last}
	if len(input.parts) > 1 || len(acts) > 0 {
		w.Parts = input.parts
	}
	was, on := wentOnWith(ctx, h, th.ID, it.InputID)
	if on {
		w.Said, w.Round = was.Said, was.Round+1
	}
	if w.Asked, err = undone(ctx, h, th.ID, was, it.ID); err != nil {
		return tell(plain), false, err
	}
	w.Over = w.Round > limitWaitMost
	if !w.Until.After(w.At) { // it is late with that, or its clock is
		w.Until = w.At.Add(time.Minute)
	}
	if req, err := afterLimit(ctx, h, w); err != nil || byOthers(ctx, h, req) {
		return tell(plain), false, nil
	}
	raw, _ := json.Marshal(w)
	if err := h.store.SetSystemState(ctx, limitWaitKey+string(th.ID), string(raw)); err != nil {
		return tell(plain), false, err
	}
	return tell(stopLineIn(ctx, h, th.ID, it.InputID, string(domain.SessionPausedQuota), broke.String())), !w.Over, nil
}

// Use the tier selected for this turn, never today's default. A device may
// have omitted its receipt, so make no assertion about the native program.
func fullQuotaForOwner(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, it store.MissionMailboxItem) bool {
	if !free(sess) || sess.Harness == domain.HarnessPi || it.Others || !it.Proved || it.Firing != nil || it.SessionID != sess.ID ||
		it.ThreadID != th.ID || it.StopAt != nil || !h.localProfileAllowed(ctx, th) || notOfAGroup(ctx, h.store, th.ID) != nil {
		return false
	}
	actual, err := h.store.GetSystemState(ctx, actualKey(sess.ID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) || actual != "" && actual != protocol.TierUnreported {
		return false
	}
	entry, account, err := h.store.OwnerWordSource(ctx, it.InputID)
	if err != nil {
		return false
	}
	ownerWeb := entry == "web" && account == ""
	ownerDM := entry == entryFeishu && account != webOwner && h.verifiedOwner(ctx, account)
	if !ownerWeb && !ownerDM {
		return false
	}
	names, err := h.store.TurnSaidBy(ctx, it.ID)
	return err == nil && len(names) == 1 && names[0] == theOwner
}

func (s stopping) manualQuota() stopping {
	s.Next = say.T("%s。本轮选择了「完全放开」，不会自动重试", s.Next)
	return s
}

// Feishu keeps the input ID. On the page, match the error to that same
// instruction. A later turn can have reused the session.
func explainManualQuota(ctx context.Context, h *Hub, tid domain.ThreadID, ref domain.MessageID, message string, s stopping) stopping {
	if t, ok := readTrouble(message); !ok || t.class != domain.ErrQuotaExhaust || t.copyPending || s.Next == "" || ref == "" {
		return s
	}
	d, status, err := h.store.LastTurn(ctx, tid)
	if err != nil || status != string(domain.SessionPausedQuota) {
		return s
	}
	if ref != d.Item.InputID {
		var matches bool
		if err := h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages
 WHERE id=? AND thread_id=? AND session_id=? AND error_instruction=? AND error_class=? AND recalled=0)`,
			ref, tid, d.Item.SessionID, d.Item.ID, domain.ErrQuotaExhaust).Scan(&matches); err != nil || !matches {
			return s
		}
	}
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return s
	}
	if sess, err := h.store.GetSession(ctx, d.Item.SessionID); err == nil && fullQuotaForOwner(ctx, h, th, sess, d.Item) {
		return s.manualQuota()
	}
	return s
}

// asksHimself tells whether a turn does what he has asked for in the conversation, right
// away or once its turn has come. The other steps of a goal and a scheduled task have rules
// of their own for what comes after a failure, and so has a reminder, see ring.
func asksHimself(ctx context.Context, h *Hub, d store.Delivery) (bool, error) {
	switch {
	case d.Item.Firing != nil:
		return false, nil
	case d.Source == "chat":
		return true, nil
	case d.Item.AuthorID != "condition":
		return false, nil
	}
	_, entry, _, err := h.store.WaitAsked(ctx, d.Item.WaitID)
	if err != nil || entry == "" {
		return false, err
	}
	q, err := waitSpec(ctx, h, d.Item.WaitID)
	return err == nil && !q.tellsHim(), nil
}

// putOff is what he had put off, for the message that says that its turn has come.
func putOff(ctx context.Context, h *Hub, id domain.MessageID) (what string, yes bool) {
	d, _, err := h.store.TurnFor(ctx, id)
	return d.Item.Instruction, err == nil && d.Item.AuthorID == "condition"
}

// requestIn is what a message asks for, unless it was taken back.
func requestIn(ctx context.Context, h *Hub, id domain.MessageID) (words string, there bool, err error) {
	if err = h.store.Reader().QueryRowContext(ctx, `SELECT content FROM messages WHERE id=? AND recalled=0`, id).Scan(&words); errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if what, put := putOff(ctx, h, id); put {
		words = what
	}
	return words, err == nil, err
}

// ledTo is the message that a turn came of. Where it went to the device that has its
// repository, the same words were said there in another one.
func ledTo(ctx context.Context, h *Hub, turn domain.MessageID) domain.MessageID {
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT f.id FROM messages t JOIN messages f ON f.thread_id=t.thread_id AND f.rowid<=t.rowid AND f.sender_id<>'handoff'
 WHERE t.id=? AND EXISTS(SELECT 1 FROM instructions i WHERE json_extract(i.item,'$.input_message_id')=f.id) ORDER BY f.rowid DESC LIMIT 1`, turn).Scan(&turn)
	return turn
}

// wentOnWith tells whether a turn is one that Alex began after a limit, and what had
// waited there last.
func wentOnWith(ctx context.Context, h *Hub, tid domain.ThreadID, turn domain.MessageID) (was limitWait, on bool) {
	raw, err := h.store.GetSystemState(ctx, limitWaitKey+string(tid))
	on = err == nil && json.Unmarshal([]byte(raw), &was) == nil && was.Next != "" && was.Next == ledTo(ctx, h, turn)
	return was, on
}

// undone lists what he has asked in a conversation that is not done: what waited there
// before, and what every turn since then was made of. As soon as one of them does what it
// was to do, or he stops it, nothing of that is on record any more, see nothingLeft.
func undone(ctx context.Context, h *Hub, tid domain.ThreadID, was limitWait, turn string) ([]domain.MessageID, error) {
	rows, err := h.store.Reader().QueryContext(ctx, `SELECT i.id,json_extract(i.item,'$.input_message_id') FROM instructions i JOIN sessions s ON s.id=i.session_id
 WHERE s.thread_id=?1 AND (i.source='chat' OR json_extract(i.item,'$.author_id')='condition') AND i.delivery<>'' AND json_extract(i.item,'$.firing') IS NULL AND NOT coalesce(json_extract(i.item,'$.others'),0)
 AND (i.id=?2 OR i.rowid>(SELECT rowid FROM instructions WHERE id=?3)) ORDER BY i.rowid`, tid, turn, was.Turn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	type begun struct {
		turn string
		with domain.MessageID
	}
	var since []begun
	for rows.Next() {
		var b begun
		if err = rows.Scan(&b.turn, &b.with); err != nil {
			return nil, err
		}
		since = append(since, b)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	asked := slices.Clone(was.Asked)
	for _, b := range since {
		first := ledTo(ctx, h, b.with)
		if first == was.Next {
			first = ""
		}
		said, err := madeOf(ctx, h, b.turn, first)
		if err != nil {
			return nil, err
		}
		for _, id := range said {
			if !slices.Contains(asked, id) {
				asked = append(asked, id)
			}
		}
	}
	return asked, nil
}

// madeOf lists the sentences that a turn is made of as he said them: the one it began with,
// if there is one, and what went into it besides.
func madeOf(ctx context.Context, h *Hub, turn string, first domain.MessageID) (said []domain.MessageID, err error) {
	list, err := h.store.FollowupsOf(ctx, turn)
	for _, f := range list {
		said = append(said, f.Message)
	}
	if first != "" && !slices.Contains(said, first) {
		said = slices.Insert(said, 0, first)
	}
	return said, err
}

// waitsIn tells whether anything that was changed in these conversations is still to be
// gone on with by itself.
func waitsIn(ctx context.Context, h *Hub, tids []domain.ThreadID) bool {
	return slices.ContainsFunc(tids, func(tid domain.ThreadID) bool {
		w, counts, err := limitWaitIn(ctx, h, tid)
		return err != nil || counts && !w.Over
	})
}

// why is what stands at the turn while it waits.
func (w limitWait) why(ctx context.Context, h *Hub) string {
	now := h.now()
	if w.Until.After(now) {
		return say.T("额度用完了，约 %s 恢复，到点自己接着做", clock(now, w.Until))
	}
	if away := w.last.Item.NodeID; !h.nodes.IsOnline(away) {
		return say.T("额度应该已经恢复，等设备 %s 连上就接着做", nameOfDevice(ctx, h, away))
	}
	return say.T("额度应该已经恢复，马上接着做")
}

// told puts it into the words for a failure.
func (w limitWait) told(ctx context.Context, h *Hub, s stopping) stopping {
	if w.Over {
		s.Why = tooOften(s.Why, w.Round-1)
		return s
	}
	return stopping{Why: w.why(ctx, h), Detail: s.Detail, Wait: w.Turn}
}

// stopLineIn is stopLine with that.
func stopLineIn(ctx context.Context, h *Hub, tid domain.ThreadID, input domain.MessageID, status, message string) string {
	s := whyStopped(status, message, h.now())
	if w, counts, err := limitWaitIn(ctx, h, tid); err == nil && counts {
		s = w.told(ctx, h, s)
	} else if err == nil {
		s = explainManualQuota(ctx, h, tid, input, message, s)
	}
	return s.line()
}

func tooOften(why string, times int) string {
	return say.T("%s，已经自己等过 %d 回，还是不够用", why, times)
}

// afterLimit is what Alex says to go on. That proves no more than the turn it goes on
// with, and allows no more than that had and he allows by now.
func afterLimit(ctx context.Context, h *Hub, w limitWait) (SendRequest, error) {
	it := w.last.Item
	sess, err := h.store.GetSession(ctx, it.SessionID)
	name, e := h.store.SaidBy(ctx, it.InputID)
	entry, e2 := h.store.OwnerWord(ctx, it.InputID)
	account, e3 := h.store.AskedBy(ctx, it.ID)
	if it.WaitID != "" {
		_, _, account, e3 = h.store.WaitAsked(ctx, it.WaitID)
	}
	near, _, _, e4 := h.store.MessageWindow(ctx, it.ThreadID, 1, string(w.Said))
	hops, e5 := h.store.TurnHops(ctx, it.SessionID, theOwner)
	if err = cmp.Or(err, e, e2, e3, e4, e5); err != nil {
		return SendRequest{}, err
	}
	if len(near) == 0 || near[0].ID != w.Said {
		return SendRequest{}, errFollowupGone
	}
	said := near[0]
	if formerly(ctx, h, account) {
		return SendRequest{}, refusal(say.T(accountGone))
	}
	words, err := stillToDo(ctx, h, w)
	if err != nil {
		return SendRequest{}, err
	}
	if th, err := h.store.GetThread(ctx, it.ThreadID); err == nil && th.MissionID != "" { // he may have said on its page what he wants instead
		if _, revs, err := h.store.GetMission(ctx, th.MissionID); err == nil && len(revs) > 1 && revs[len(revs)-1].CreatedAt.After(said.CreatedAt) {
			goal, _ := firstLetters(revs[len(revs)-1].Goal, 2000)
			words += "\n\n他后来把目标改成了「" + goal + "」。"
		}
	}
	notice := say.T("额度恢复了，接着做。")
	if w.Copy != "" && sess.WorktreePath == "" { // he has put it back meanwhile
		notice = say.T("额度恢复了，在你的目录里接着做。")
	}
	req := SendRequest{afterQuota: w.Parts, Channel: "web", ThreadID: it.ThreadID, Nodes: []domain.NodeID{sess.NodeID}, NodeName: string(sess.NodeID), Tier: sess.Tier, Harness: sess.Harness,
		Model: cmp.Or(sess.Model, "default"), Effort: cmp.Or(sess.Effort, "default"), CWD: sess.CWD,
		PermissionMode: stepTier(ctx, h, store.MissionMailboxItem{ThreadID: it.ThreadID, Permission: sess.PermissionMode}), placed: true,
		by: speaker{Name: name, Proved: it.Proved, Hops: hops}, message: w.Next, Prompt: notice, controlNotice: notice,
		modelPrompt: "[Alex] 额度恢复了。上一轮做到中途时额度用完，停下了。现在接着把它做完：先看清已经做到哪一步，做过的不要重做，改过的文件先核对现状。本人后来说过别的，以后来说的为准。" + words}
	if !slices.Equal(sess.ScopeRoots, []string{sess.CWD}) {
		req.ScopeRoots = sess.ScopeRoots
	}
	if name == theOwner || name == itself {
		req.by.Name = itself // he says nothing now
		if req.ownerBinding, req.saidAt = cmp.Or(account, webOwner), entry; entry == "" {
			req.ownerBinding, req.saidAt = whoseConversation(ctx, h, it.ThreadID)
		}
	}
	err = answersInFeishu(ctx, h, &req, said)
	if _, put := putOff(ctx, h, said.ID); put && err == nil { // he hears of that wherever he talks with Alex
		if route, there := privateRoute(ctx, h, it.ThreadID); there {
			th, e := h.store.GetThread(ctx, it.ThreadID)
			chat, e2 := h.store.GetChat(ctx, th.ChatID)
			req.ExternalChatID, req.feishuRoute, err = chat.ExternalChatID, &route, cmp.Or(e, e2)
		}
	}
	if req.feishuRoute != nil {
		req.Channel, req.ExternalMsgID = "feishu", "limit-"+string(w.Next) // it is answered in a card of its own
		req.feishuRoute.Shown.Again = -int(h.now().UnixMilli())            // which Feishu would not show under the number of the first
	}
	return req, err
}

// stillToDo is what he has asked for that is not done, in his words. All of it is there,
// however much that is, in as many letters as a new session is told of a conversation.
func stillToDo(ctx context.Context, h *Hub, w limitWait) (string, error) {
	var said []string
	for _, id := range w.Asked {
		words, there, err := requestIn(ctx, h, id)
		if err != nil {
			return "", err
		}
		if there {
			said = append(said, words)
		}
	}
	if len(said) == 1 {
		words, _ := firstLetters(said[0], 2000)
		return "那一轮要做的是：\n\n" + words, nil
	}
	text := "还没做完的有这几句，先说的在前，都要做完；后面的改了前面的，按后面的做："
	for i, words := range said {
		words, _ = firstLetters(words, min(2000, noteLimit/len(said)))
		text += fmt.Sprintf("\n\n%d. %s", i+1, words)
	}
	return text, nil
}

func goOnAfterLimits(ctx context.Context, h *Hub) {
	kept, _ := h.store.SystemStates(ctx, limitWaitKey)
	for id := range kept {
		goOnAfterLimit(ctx, h, domain.ThreadID(id))
	}
}

// goOnAfterLimit goes on with what waits in a conversation if it is time, and clears
// away what is of no use any more.
func goOnAfterLimit(ctx context.Context, h *Hub, tid domain.ThreadID) {
	ctx = context.WithValue(context.WithoutCancel(ctx), nodeReadLoopKey{}, nil)
	stays := func(w limitWait, counts bool, err error) bool {
		return err != nil || !counts && !w.dead || counts && (w.Over || w.Until.After(h.now()) || !h.nodes.IsOnline(w.last.Item.NodeID))
	}
	if stays(limitWaitIn(ctx, h, tid)) {
		return // without holding the conversation up
	}
	ctx, release := hold(ctx, h, tid)
	defer release()
	w, counts, err := limitWaitIn(ctx, h, tid)
	if _, busy, e := underWay(ctx, h, tid); e != nil || busy || stays(w, counts, err) {
		return
	}
	if !counts {
		dropLimitWait(ctx, h, tid)
		return
	}
	req, err := afterLimit(ctx, h, w)
	var res SendResult
	if err == nil {
		if entry, _ := h.store.OwnerWord(ctx, w.last.Item.InputID); entry != "" { // it is the same request of his still
			account, _ := h.store.AskedBy(ctx, w.Turn)
			_ = h.store.MarkOwnerWord(ctx, w.Next, entry, account)
		}
		res, err = start(ctx, h, req)
	}
	switch {
	case err == nil:
		answerLater(ctx, h, req, res)
		overOnCard(ctx, h, w, FeishuTurnStateWentOn, say.T(wentOnBelow))
	case !h.nodes.IsOnline(w.last.Item.NodeID):
		return // when that is back
	default:
		passedBy(ctx, h, tid, w)
		defer settleHalves(ctx, h, tid)
		if th, e := h.store.GetThread(ctx, tid); e == nil {
			text := say.T("额度恢复了，但没能接着做：%s", failureReason(ctx, h, err))
			aside(ctx, h, th, domain.Session{ID: w.last.Item.SessionID}, text)
			followUpInFeishu(ctx, h, tid, "limit-"+string(w.Next), text)
		}
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
}

// dropLimitWait is for whoever holds the conversation. What waits there goes on no more.
func dropLimitWait(ctx context.Context, h *Hub, tid domain.ThreadID) {
	if raw, err := h.store.GetSystemState(ctx, limitWaitKey+string(tid)); err == nil {
		_, _ = h.store.TakeSystemState(ctx, limitWaitKey+string(tid), raw)
	}
}

// givesWay is for whoever takes in what is said in a conversation. What waits there gives
// way to that once it is on its way to a device, or kept for one. What could not be sent
// was not said, and the wait goes on.
func givesWay(ctx context.Context, h *Hub, tid domain.ThreadID) (once func()) {
	w, counts, err := limitWaitIn(ctx, h, tid)
	if err != nil || !counts {
		return func() {}
	}
	return func() {
		ctx := context.WithoutCancel(ctx)
		last, _, err := h.store.LastTurn(ctx, tid)
		kept, e := h.store.Followups(ctx, tid)
		if cmp.Or(err, e) == nil && (last.Item.ID != w.Turn || slices.ContainsFunc(kept, w.overtakenBy)) {
			passedBy(ctx, h, tid, w)
		}
	}
}

// overtakenBy tells whether a sentence that is kept was said since the turn ran out.
func (w limitWait) overtakenBy(f store.Followup) bool {
	return f.Status != store.FollowupUnsent && f.Past == w.Turn
}

// passedBy has what waits go on no more, but keeps what is not done: if what he says next
// runs out of quota as well, that comes along. What he has put away himself does not.
func passedBy(ctx context.Context, h *Hub, tid domain.ThreadID, w limitWait) {
	brokeInCopy(ctx, h, tid)
	if !w.Over {
		overOnCard(ctx, h, w, FeishuTurnStateGivenUp, say.T(waitGivenUp))
	} else if _, err := h.store.GetSystemState(ctx, seenKey+string(w.last.Item.InputID)); err == nil {
		_, _ = h.store.TakeSystemState(ctx, limitWaitKey+string(tid), w.raw)
		return
	}
	next := w
	next.Past = true
	raw, _ := json.Marshal(next)
	_, _ = h.store.SwapSystemState(ctx, limitWaitKey+string(tid), w.raw, string(raw)) // else its turn has ended already, and says more
}

// nothingLeft is told how a turn ended. Once one has done what it was to do, nothing that
// he said before comes up again. One that has asked him something is not done, and neither
// is one that ended because he narrowed the permission. Where he stops one, see interrupt.
func nothingLeft(ctx context.Context, h *Hub, tid domain.ThreadID, outcome string) {
	if _, err := openChoice(ctx, h, tid); outcome == "done" && errors.Is(err, sql.ErrNoRows) {
		dropLimitWait(ctx, h, tid)
	}
}

// asItIs has nobody go on in a conversation, because he takes what was changed there as it
// is. What works there now is not touched.
func asItIs(ctx context.Context, h *Hub, tid domain.ThreadID) {
	w, waits, err := limitWaitIn(ctx, h, tid)
	if _, busy, e := underWay(ctx, h, tid); cmp.Or(err, e) != nil || busy {
		return
	}
	dropLimitWait(ctx, h, tid)
	if waits && !w.Over {
		staysInCopy(ctx, h, tid)
		overOnCard(ctx, h, w, FeishuTurnStateGivenUp, say.T(waitGivenUp))
		go goOn(context.WithoutCancel(ctx), h, tid, "")
	}
}

// callOffLimitWait does so because the owner does not want it any more, so it does not
// wait for him either. turn names the one he looked at, if he saw it. It returns what that
// was asked, or nothing if it does not wait.
func callOffLimitWait(ctx context.Context, h *Hub, tid domain.ThreadID, turn string) (domain.MessageID, error) {
	w, asked, err := giveUpLimitWait(ctx, h, tid, turn)
	if asked != "" {
		overOnCard(ctx, h, w, FeishuTurnStateGivenUp, say.T(waitGivenUp))
	}
	return asked, err
}

func giveUpLimitWait(ctx context.Context, h *Hub, tid domain.ThreadID, turn string) (was limitWait, asked domain.MessageID, err error) {
	ctx = context.WithoutCancel(ctx)
	asked, err = func() (domain.MessageID, error) {
		ctx := ctx
		if ctx.Value(holding{}) != tid {
			held, release := hold(ctx, h, tid)
			defer release()
			ctx = held
		}
		w, counts, err := limitWaitIn(ctx, h, tid)
		if err != nil || !counts || w.Over || turn != "" && turn != w.Turn {
			if err == nil && turn == "" { // what he said before is not to come up again either
				dropLimitWait(ctx, h, tid)
			}
			return "", err
		}
		was = w
		dropLimitWait(ctx, h, tid)
		staysInCopy(ctx, h, tid)
		id := w.last.Item.InputID
		return id, h.store.SetSystemState(ctx, seenKey+string(id), h.now().Format(time.RFC3339Nano))
	}()
	if asked != "" {
		go goOn(ctx, h, tid, "") // what he added is given back to him
		settleHalves(ctx, h, tid)
		h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
		h.bus.Publish("mission.updated", map[string]any{"thread_id": tid})
	}
	return was, asked, err
}

// settleHalf has what a turn left behind at a limit wait for the owner, once nobody goes on
// with it by itself. It reports whether the record is another one now.
func settleHalf(ctx context.Context, h *Hub, mid domain.MissionID) (changed bool) {
	_ = insist(func() error {
		c, err := h.store.Control(ctx, mid)
		if err != nil {
			return err
		}
		u := c.Uncommitted
		if u == nil || u.Hold != store.HoldLimit || waitsIn(ctx, h, u.Threads) || slices.ContainsFunc(u.Threads, func(tid domain.ThreadID) bool {
			_, busy, err := underWay(ctx, h, tid)
			said, e := h.store.Followups(ctx, tid)
			return cmp.Or(err, e) != nil || busy || slices.ContainsFunc(said, func(f store.Followup) bool { return f.Status != store.FollowupUnsent })
		}) {
			return nil // that decides
		}
		m, _, err := h.store.GetMission(ctx, mid)
		if err != nil {
			return err
		}
		leftHalf(u)
		now := h.now()
		if c.Phase != "working" && c.Phase != "repairing" {
			c.Rest(now, now.Add(stallInterval))
		}
		err = tellResult(ctx, h, mid, store.ControlChange{State: c, Tell: heldText(c, m), Also: u.Threads, Now: now})
		changed = err == nil
		return err
	})
	return changed
}

func settleHalves(ctx context.Context, h *Hub, tid domain.ThreadID) {
	all, _ := h.store.Controls(ctx)
	for mid, c := range all {
		if u := c.Uncommitted; u != nil && slices.Contains(u.Threads, tid) {
			settleHalf(ctx, h, mid)
		}
	}
}

func limitWaitRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("DELETE /api/v1/threads/{thread}/wait/{turn}", func(w http.ResponseWriter, r *http.Request) {
		asked, err := callOffLimitWait(r.Context(), h, domain.ThreadID(r.PathValue("thread")), r.PathValue("turn"))
		switch {
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		case asked == "":
			http.Error(w, say.T(noLongerWaits), http.StatusConflict)
		default:
			writeJSON(w, http.StatusOK, map[string]string{"text": say.T(waitCalledOff)})
		}
	})
	mux.HandleFunc("GET /api/v1/telemetry/quotas", quotasHandler(h))
}

var (
	waitCalledOff = say.Later("好，到点不接着做了。")
	noLongerWaits = say.Later("它已经不在等额度了。")
)

// runsAfterLimit is what waits like this on the page of what goes on. It stands for the
// goals that nothing else is to be said of until then.
func runsAfterLimit(ctx context.Context, h *Hub, goals map[domain.MissionID]store.MissionControl) (out []ProgressItem, standsFor map[domain.MissionID]bool, err error) {
	waits, err := limitWaits(ctx, h)
	standsFor = map[domain.MissionID]bool{}
	for id, w := range waits {
		th, e := h.store.GetThread(ctx, id)
		goal, e2 := openGoal(ctx, h, th.MissionID)
		if err = cmp.Or(err, e, e2); err != nil || w.Over {
			continue
		}
		until := w.Until
		it := ProgressItem{Phase: "waiting", Thread: id, Title: cleanThreadTitle(th.Title), Detail: w.why(ctx, h), Since: th.UpdatedAt, NextCheck: &until, Limit: w.Turn, Unassigned: true}
		if goal.ID != "" && goals[goal.ID].WaitID == "" { // or that is about something else
			it.Mission, it.Title, it.Unassigned, standsFor[goal.ID] = goal.ID, goal.Title, false, true
		}
		for mid, c := range goals {
			if u := c.Uncommitted; u != nil && u.Hold == store.HoldLimit && slices.Contains(u.Threads, id) {
				it.Files, standsFor[mid] = u.Files, true
			}
		}
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b ProgressItem) int { return a.NextCheck.Compare(*b.NextCheck) })
	return out, standsFor, err
}

// stopsIn is explainStops with what Alex does about the failure the conversation stands at.
func stopsIn(ctx context.Context, h *Hub, tid domain.ThreadID, msgs []domain.Message, more bool) map[domain.MessageID]stopping {
	stops := explainStops(msgs, more)
	w, counts, err := limitWaitIn(ctx, h, tid)
	by, _ := ctx.Value(asked{}).(speaker)
	for i := len(msgs) - 1; i >= 0 && err == nil; i-- {
		if stops[msgs[i].ID].Next != "" {
			if counts {
				s := w.told(ctx, h, whyStopped("", msgs[i].Content, h.now()))
				s.Next = here(s.Next)
				stops[msgs[i].ID] = s
			} else if by.Name == theOwner {
				stops[msgs[i].ID] = explainManualQuota(ctx, h, tid, msgs[i].ID, msgs[i].Content, stops[msgs[i].ID])
			}
			break
		}
	}
	return stops
}

// callOffLimit is the button for it in Feishu.
const callOffLimit = "no_need"

func limitButtons(snap FeishuTurnCardSnapshot) []map[string]any {
	if snap.State != FeishuTurnStateResting || snap.Limit == "" || snap.Restricted {
		return nil
	}
	return []map[string]any{{
		"tag": "button", "text": map[string]any{"tag": "plain_text", "content": say.T("不用了")}, "type": "default", "size": "small", "margin": "0px",
		"behaviors": []map[string]any{{"type": "callback", "value": map[string]any{"action": callOffLimit, "thread_id": snap.ThreadID, "turn": snap.Limit}}},
	}}
}

// restingAtLimit is how a card looks whose turn has ended like that: nothing went
// wrong, and what it has written so far stays.
func restingAtLimit(ctx context.Context, h *Hub, tid domain.ThreadID, snap FeishuTurnCardSnapshot) FeishuTurnCardSnapshot {
	if snap.State != FeishuTurnStateFailed && snap.State != FeishuTurnStateResting {
		return snap
	}
	w, counts, err := limitWaitIn(ctx, h, tid)
	if err != nil || !counts || w.Over {
		snap.State, snap.Limit = FeishuTurnStateFailed, ""
		return snap
	}
	if snap.State = FeishuTurnStateResting; snap.ErrorMessage != "" {
		snap.Markdown = underSaid(snap.Markdown, snap.ErrorMessage)
	}
	snap.ErrorMessage, snap.Limit = "", w.Turn
	return snap
}

// underSaid puts words of Alex's below half an answer, if there is one.
func underSaid(half, words string) string {
	if half = strings.TrimSpace(half); half == "" {
		return words
	}
	return closeMarkdownFences(half) + "\n\n> " + strings.ReplaceAll(words, "\n", "\n> ")
}

// noNeedFromCard answers that button. The card goes on to say so.
func noNeedFromCard(ctx context.Context, h *Hub, route OutboxPayload, event *callback.CardActionTriggerEvent) *callback.CardActionTriggerResponse {
	thread, _ := event.Event.Action.Value["thread_id"].(string)
	turn, _ := event.Event.Action.Value["turn"].(string)
	tid := domain.ThreadID(thread)
	_, asked, err := giveUpLimitWait(ctx, h, tid, turn)
	if err != nil {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "error", Content: failureReason(ctx, h, err)}}
	}
	if asked == "" {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "info", Content: say.T(noLongerWaits)}}
	}
	text := say.T(waitCalledOff)
	resp := &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: "info", Content: text}}
	r := replyTo(ctx, h, route)
	if rich, ok := r.client.(FeishuRichClient); ok {
		_, half, _, _ := answerTo(ctx, h, domain.Message{ID: asked, ThreadID: tid})
		r.target.ThreadID = thread
		resp.Card = &callback.Card{Type: "raw", Data: feishuTextCard(rich, r.target, underSaid(half, text))}
	}
	return resp
}
