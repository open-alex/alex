package hub

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A turn that broke off has left half of something in the files, and the next one works in
// the same files. That it ends well says nothing about what broke off before it. So what he
// has asked for and is only half done stays on record with the change, until it is gone on
// with, and he says so or presses the button for it. What he stops himself is only
// on it if it waited its turn: even an answer there can start the next task.

// goOnWord is what the page sends for him when he presses the button to go on, and what
// Alex tells him to say, with a small letter where there are any.
var goOnWord = say.Later("继续")

func ordersOn(text string) bool {
	return say.Is(command(text), goOnWord) || strings.EqualFold(command(text), say.T(goOnWord))
}

// noteHalf is told of a turn that is over, and whether it has changed something. It notes
// what is only half done now, and takes off what is not any more. It reports whether that
// was the last of it.
func noteHalf(ctx context.Context, h *Hub, u *store.HalfDone, sess domain.Session, command, outcome string, made bool) (finished bool) {
	switch outcome {
	case "failed", "waits", "interrupted":
		did := toDo(ctx, h, sess, command)
		if len(u.Half) > 0 {
			u.Vain = with(u.Vain, did)
		}
		if made && (outcome != "interrupted" || waitedItsTurn(ctx, h, did)) {
			u.Half = with(u.Half, did)
		}
	case "put back", "brought back":
		if in := halfIn(ctx, h, sess); made {
			u.Half, u.Vain = with(u.Half, in.Half), with(u.Vain, in.Vain)
		}
	case "done":
		if len(u.Half) == 0 {
			return false
		}
		did := toDo(ctx, h, sess, command)
		said := whatHeAsked(ctx, h, did)
		turn, _ := h.store.BegunWith(ctx, command, sess.ID)
		d, _, _ := h.store.TurnFor(ctx, turn)
		u.Vain = less(u.Vain, did)
		u.Half = slices.DeleteFunc(slices.Clone(u.Half), func(id domain.MessageID) bool {
			text, there, _ := requestIn(ctx, h, id)
			return slices.Contains(did, id) || there && slices.Contains(said, text)
		})
		// The button in Feishu says all that a turn was made of once more, in one sentence.
		if d.Item.AuthorID == handoverAuthor || slices.ContainsFunc(said, ordersOn) || slices.Contains(said, strings.Join(whatHeAsked(ctx, h, u.Half), "\n\n")) {
			u.Half = nil
		}
		if len(u.Half) == 0 {
			*u = store.HalfDone{}
			return true
		}
	}
	return false
}

func less(ids, some []domain.MessageID) []domain.MessageID {
	return slices.DeleteFunc(slices.Clone(ids), func(id domain.MessageID) bool { return slices.Contains(some, id) })
}

func sameHalf(a, b store.HalfDone) bool {
	return slices.Equal(a.Half, b.Half) && slices.Equal(a.Vain, b.Vain)
}

func with(ids, more []domain.MessageID) []domain.MessageID {
	ids = slices.Clone(ids)
	for _, id := range more {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// halfCopies holds what is only half done in the copy of a conversation. The change there
// is on no record until it is put back.
const halfCopies = "half-in-copy:"

type halfCopy struct {
	Path string `json:"path"`
	store.HalfDone
}

func halfIn(ctx context.Context, h *Hub, sess domain.Session) store.HalfDone {
	var in halfCopy
	raw, err := h.store.GetSystemState(ctx, halfCopies+string(sess.ThreadID))
	if err != nil || json.Unmarshal([]byte(raw), &in) != nil || sess.WorktreePath == "" || in.Path != sess.WorktreePath {
		return store.HalfDone{}
	}
	return in.HalfDone
}

// noteHalfIn does it with a turn in a copy.
func noteHalfIn(ctx context.Context, h *Hub, sess domain.Session, command, outcome string, made bool) error {
	if sess.WorktreePath == "" {
		return nil
	}
	was := halfIn(ctx, h, sess)
	now := was
	if noteHalf(ctx, h, &now, sess, command, outcome, made); sameHalf(now, was) {
		return nil
	}
	raw, _ := json.Marshal(halfCopy{sess.WorktreePath, now})
	return h.store.SetSystemState(ctx, halfCopies+string(sess.ThreadID), string(raw))
}

// forgetHalfIn is for a copy that has gone back or is not there any more.
func forgetHalfIn(ctx context.Context, h *Hub, tid domain.ThreadID) {
	if raw, err := h.store.GetSystemState(ctx, halfCopies+string(tid)); err == nil {
		_, _ = h.store.TakeSystemState(ctx, halfCopies+string(tid), raw)
	}
}

func waitedItsTurn(ctx context.Context, h *Hub, did []domain.MessageID) bool {
	return slices.ContainsFunc(did, func(id domain.MessageID) bool {
		_, put := putOff(ctx, h, id)
		return put
	})
}

// cancelledInLine identifies the request saved by answerControl. A turn
// that started and broke off has its own message and remains unfinished.
func cancelledInLine(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) waitRequest {
	if !c.LeftHalf() || len(c.Half) != 1 {
		return waitRequest{}
	}
	tr, met, err := h.store.LastWait(ctx, mid)
	if err != nil || met {
		return waitRequest{}
	}
	asked, _, _, err := h.store.WaitAsked(ctx, tr.ID)
	if err != nil || asked != c.Half[0] {
		return waitRequest{}
	}
	q, err := waitSpec(ctx, h, tr.ID)
	if err != nil {
		return waitRequest{}
	}
	return q
}

// noteHalfInLine does it with what had waited its turn, whether it has changed anything or
// not. Until it is done, what comes after it does not begin.
func noteHalfInLine(ctx context.Context, h *Hub, mid domain.MissionID, sess domain.Session, command, outcome string) error {
	if mid == "" {
		return nil
	}
	return insist(func() error {
		c, err := h.store.Control(ctx, mid)
		if err != nil || !c.PutOff {
			return err
		}
		if c.Asked && cancelledInLine(ctx, h, mid, c).id != "" {
			return nil // the receipt for cancelling it, even in the turn that registered it
		}
		its := waitedItsTurn(ctx, h, toDo(ctx, h, sess, command))
		was := c.HalfDone
		if noteHalf(ctx, h, &c.HalfDone, sess, command, outcome, its); sameHalf(c.HalfDone, was) {
			return nil
		}
		_, err = h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()})
		return err
	})
}

// halfInLine is what is noted there of a conversation.
func halfInLine(ctx context.Context, h *Hub, tid domain.ThreadID) (left store.HalfDone) {
	th, err := h.store.GetThread(ctx, tid)
	if err != nil || th.MissionID == "" {
		return left
	}
	if c, err := h.store.Control(ctx, th.MissionID); err == nil && c.Thread == tid && c.LeftHalf() {
		left = c.HalfDone
	}
	return left
}

// wouldFinish tells whether a turn that does what this message says leaves nothing of that
// undone, as far as the words alone show it, see noteHalf.
func wouldFinish(ctx context.Context, h *Hub, tid domain.ThreadID, left store.HalfDone, said domain.MessageID) bool {
	if len(left.Half) == 0 {
		return true
	}
	if _, on := wentOnWith(ctx, h, tid, said); on {
		return true
	}
	text, there, _ := requestIn(ctx, h, said)
	return there && (ordersOn(text) || slices.Equal(whatHeAsked(ctx, h, left.Half), []string{text}))
}

// settleInLine takes that off the record once he has had it done. It reports whether that is
// known.
func settleInLine(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) (store.MissionControl, bool) {
	if !c.LeftHalf() {
		return c, true
	}
	if ctx.Value(nodeReadLoopKey{}) != nil { // whoever is asked may answer on that very loop. The next look is right behind it
		return c, false
	}
	got, key, ok := hadTheRest(ctx, h, mid, []domain.ThreadID{c.Thread}, c.HalfDone)
	if got != restDone { // the answer stays there until he says something more
		return c, ok
	}
	c.HalfDone = store.HalfDone{}
	c, err := h.store.ChangeControl(ctx, mid, store.ControlChange{State: c, Now: h.now()})
	if err != nil {
		return c, false
	}
	if w, _ := backWordOf(ctx, h, c.Thread); w.Own { // its turn is over, so that is done in the next round
		w.Waits = true
		_ = w.keep(ctx, h, c.Thread)
	}
	h.placing.Delete(key)
	return c, true
}

// leftInLine says so.
func leftInLine(ctx context.Context, h *Hub, c store.MissionControl) string {
	words := slices.DeleteFunc(whatHeAsked(ctx, h, c.Half), ordersOn)
	if len(words) == 0 {
		return say.T("前面有一轮没做完。想接着做，在原对话里说一声。")
	}
	return say.T("前面「%s」没做完。想接着做，在原对话里说一声。", plainLabel(words[0], 48))
}

// toDo lists what a turn was to do of what he has asked for: what it began with, what he
// added since, and all that had waited with it for the quota.
func toDo(ctx context.Context, h *Hub, sess domain.Session, command string) (ids []domain.MessageID) {
	turn, _ := h.store.BegunWith(ctx, command, sess.ID)
	was, on := wentOnWith(ctx, h, sess.ThreadID, turn)
	first := ledTo(ctx, h, turn)
	if on || was.Turn != "" && was.Turn == command {
		ids, first = slices.Clone(was.Asked), ""
	}
	made, _ := madeOf(ctx, h, command, first)
	return slices.DeleteFunc(with(ids, made), func(id domain.MessageID) bool {
		by, _ := h.store.SaidBy(ctx, id)
		_, put := putOff(ctx, h, id)
		return by != theOwner && !put
	})
}

// whatHeAsked is what these messages say, as he said it, and only once if he said it again.
func whatHeAsked(ctx context.Context, h *Hub, ids []domain.MessageID) (words []string) {
	for _, id := range ids {
		if text, there, _ := requestIn(ctx, h, id); there && !slices.Contains(words, text) {
			words = append(words, text)
		}
	}
	return words
}

// nothingHalf stands before every check. It lets a change through that nothing is half done
// in, or that he has had the rest done of, and puts that on record, or that he only wants to
// know about. Otherwise he is asked, unless he has heard that already, or has to wait for the
// answer.
func nothingHalf(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) (store.MissionControl, bool) {
	u := *c.Uncommitted
	if c.Job.Step != "check" || u.Only {
		return c, true
	}
	if len(u.Half) == 0 {
		return settleInLine(ctx, h, mid, c)
	}
	m, _, err := h.store.GetMission(ctx, mid)
	if err != nil {
		return c, false
	}
	got, key, ok := hadTheRest(ctx, h, mid, u.Threads, u.HalfDone)
	if !ok {
		return c, false
	}
	defer h.placing.Delete(key)
	op := store.ControlChange{Now: h.now(), Also: u.Threads}
	if got == restDone {
		c.Half = less(c.Half, u.Half)
		u.HalfDone, u.Heard, c.Uncommitted = store.HalfDone{}, "", &u
		op.State = c
		if c, err = h.store.ChangeControl(ctx, mid, op); err != nil {
			return c, false
		}
		return settleInLine(ctx, h, mid, c)
	}
	heard := got == restNotDone && u.Heard != ""
	if u.Hold, u.Why = store.HoldHalf, u.Heard; !heard {
		u.Why = halfToo(ctx, h, &u)
	}
	u.Heard, c.Uncommitted = "", &u
	if c.Rest(op.Now, op.Now.Add(stallInterval)); !heard {
		op.Tell = heldText(c, m)
	}
	op.State = c
	_ = tellResult(ctx, h, mid, op)
	return c, false
}

// theRest is whether he has had the rest done of what broke off.
type theRest int

const (
	restNotDone theRest = iota
	restDone
	restUnknown // nobody was there to ask, or could say
)

// finishing is the key of that question in placing: whether so much of what broke off is
// done by so much of what he has said up to a message.
type finishing struct {
	heardUpTo
	half, words int
}

// hadTheRest finds that out by all he has said in these conversations since, as far as that
// has been done. The answer may take until a later round, and is there until the key is
// deleted.
func hadTheRest(ctx context.Context, h *Hub, mid domain.MissionID, threads []domain.ThreadID, u store.HalfDone) (got theRest, key finishing, ok bool) {
	words, err := h.store.OwnersWords(ctx, theOwner, each(threads, u.Half[len(u.Half)-1]))
	if err != nil {
		return got, key, false
	}
	words = slices.DeleteFunc(words, func(w store.Saying) bool {
		return w.Picked || ordersCheck(w.Text) || slices.Contains(u.Vain, w.ID)
	})
	if len(words) == 0 {
		return restNotDone, key, true
	}
	key = finishing{heardUpTo{mid, words[len(words)-1].ID}, len(u.Half), len(words)}
	got, ok = inTime(h, key, smallWait, func() theRest { return hadItDone(context.WithoutCancel(ctx), h, u.Half, words) })
	return got, key, ok
}

// hadItDone has a model judge that sees what broke off and all that he has said since.
func hadItDone(ctx context.Context, h *Hub, half []domain.MessageID, words []store.Saying) theRest {
	if len(words) > wordsAtOnce {
		return restUnknown
	}
	var broke []string
	for _, text := range whatHeAsked(ctx, h, half) {
		broke = append(broke, bothEnds(store.RedactAndBoundPreview(text, math.MaxInt), wordEnd))
	}
	said, _ := toldBefore(words)
	a, _, err := judged(ctx, h, decide.GoesOn(broke, said))
	switch {
	case err == nil && decide.OnWithIt(a):
		return restDone
	case err == nil && decide.NotOnWithIt(a):
		return restNotDone
	}
	return restUnknown
}

// halfToo says that what broke off first lies among the files.
func halfToo(ctx context.Context, h *Hub, u *store.Uncommitted) string {
	words := slices.DeleteFunc(whatHeAsked(ctx, h, u.Half), ordersOn)
	switch len(words) {
	case 0:
		return say.T("前面有一轮没做完，%s 改了还没有检查和提交。", u.What())
	case 1:
		return say.T("前面「%s」没做完，%s 改了还没有检查和提交。", plainLabel(words[0], 48), u.What())
	}
	return say.T("前面「%s」等 %d 句没做完，%s 改了还没有检查和提交。", plainLabel(words[0], 48), len(words), u.What())
}

// halfPassed says so of what he only wanted to know about.
func halfPassed(ctx context.Context, h *Hub, u *store.Uncommitted) string {
	words := slices.DeleteFunc(whatHeAsked(ctx, h, u.Half), ordersOn)
	switch len(words) {
	case 0:
		return say.T("检查通过了，前面有一轮没做完，所以还没提交。")
	case 1:
		return say.T("检查通过了，前面「%s」没做完，所以还没提交。", plainLabel(words[0], 48))
	}
	return say.T("检查通过了，前面「%s」等 %d 句没做完，所以还没提交。", plainLabel(words[0], 48), len(words))
}
