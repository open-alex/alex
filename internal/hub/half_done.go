package hub

import (
	"cmp"
	"context"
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
// with, and he says so or presses the button for it. What he stops himself is not on it.

// goOnWord is what the page sends for him when he presses the button to go on, and what
// Alex tells him to say, with a small letter where there are any.
var goOnWord = say.Later("继续")

func ordersOn(text string) bool {
	return say.Is(command(text), goOnWord) || strings.EqualFold(command(text), say.T(goOnWord))
}

// noteHalf is told of a turn that is over, and whether it has changed something. It notes
// what is only half done now, and takes off what is not any more. It reports whether that
// was the last of it.
func noteHalf(ctx context.Context, h *Hub, u *store.Uncommitted, sess domain.Session, command, outcome string, made bool) (finished bool) {
	switch {
	case made && (outcome == "failed" || outcome == "waits"):
		for _, id := range toDo(ctx, h, sess, command) {
			if !slices.Contains(u.Half, id) {
				u.Half = append(slices.Clone(u.Half), id)
			}
		}
	case outcome == "done" && len(u.Half) > 0:
		did := toDo(ctx, h, sess, command)
		said, broke := whatHeAsked(ctx, h, did), strings.Join(whatHeAsked(ctx, h, u.Half), "\n\n")
		turn, _ := h.store.BegunWith(ctx, command, sess.ID)
		d, _, _ := h.store.TurnFor(ctx, turn)
		if d.Item.AuthorID == handoverAuthor || slices.ContainsFunc(said, ordersOn) || slices.Contains(said, broke) { // the button in Feishu says the same once more
			u.Half = nil
		}
		u.Half = slices.DeleteFunc(slices.Clone(u.Half), func(id domain.MessageID) bool { return slices.Contains(did, id) })
		return len(u.Half) == 0
	}
	return false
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
	for _, id := range made {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return slices.DeleteFunc(ids, func(id domain.MessageID) bool {
		by, _ := h.store.SaidBy(ctx, id)
		_, put := putOff(ctx, h, id)
		return by != theOwner && !put
	})
}

// whatHeAsked is what these messages say, as he said it.
func whatHeAsked(ctx context.Context, h *Hub, ids []domain.MessageID) (words []string) {
	for _, id := range ids {
		if text, there, _ := requestIn(ctx, h, id); there {
			words = append(words, text)
		}
	}
	return words
}

// nothingHalf stands before every check. It lets a change through that nothing is half done
// in, or that he has had the rest done of, and puts that on record. Otherwise he is asked,
// or has to wait for the answer.
func nothingHalf(ctx context.Context, h *Hub, mid domain.MissionID, c store.MissionControl) (store.MissionControl, bool) {
	u := *c.Uncommitted
	if c.Job.Step != "check" || len(u.Half) == 0 {
		return c, true
	}
	words, err := h.store.OwnersWords(ctx, theOwner, each(u.Threads, u.Half[len(u.Half)-1]))
	m, _, e := h.store.GetMission(ctx, mid)
	if cmp.Or(err, e) != nil {
		return c, false
	}
	words = slices.DeleteFunc(words, func(w store.Saying) bool { return w.Picked || ordersCheck(w.Text) })
	on := false
	if len(words) > 0 {
		key := finishing{heardUpTo{mid, words[len(words)-1].ID}, len(u.Half)}
		var ok bool
		if on, ok = inTime(h, key, smallWait, func() bool { return hadItDone(context.WithoutCancel(ctx), h, u.Half, words) }); !ok {
			return c, false
		}
		defer h.placing.Delete(key)
	}
	op := store.ControlChange{Now: h.now()}
	if on {
		u.Half = nil
	} else {
		u.Hold, u.Why, op.Also = store.HoldHalf, halfToo(ctx, h, &u), u.Threads
	}
	if c.Uncommitted = &u; !on {
		c.Rest(op.Now, op.Now.Add(stallInterval))
		op.Tell = heldText(c, m)
	}
	if op.State = c; !on {
		_ = tellResult(ctx, h, mid, op)
		return c, false
	}
	c, err = h.store.ChangeControl(ctx, mid, op)
	return c, err == nil
}

// finishing is the key of a question in placing: whether so much of what broke off is done
// by what he has said up to a message.
type finishing struct {
	heardUpTo
	half int
}

// hadItDone has a model judge that sees what broke off and all that he has said since. If
// nobody can tell, it is not done.
func hadItDone(ctx context.Context, h *Hub, half []domain.MessageID, words []store.Saying) bool {
	if len(words) > wordsAtOnce {
		return false
	}
	var broke []string
	for _, text := range whatHeAsked(ctx, h, half) {
		broke = append(broke, bothEnds(store.RedactAndBoundPreview(text, math.MaxInt), wordEnd))
	}
	said, _ := toldBefore(words)
	a, _, err := judged(ctx, h, decide.GoesOn(broke, said))
	return err == nil && decide.OnWithIt(a)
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
