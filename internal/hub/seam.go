package hub

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
)

const (
	seamKey = "seam:"
	// A table or a piece of code is written again as a whole up to this many
	// characters, which takes some fifteen seconds. A longer one goes on under its head.
	wholeBlock = 800
	mendEvery  = 8 // pieces of an answer
)

// block is what a text ends in: a table or code, which has a frame, or else a list
// or a paragraph. All of it are places in the text.
type block struct {
	top, last int    // where it begins, and its last line
	frame     int    // lines at the top that say what it is: the fence, or the head of a table and what is under that
	mark      string // ends it, if it is code
}

func lastBlock(text string) (b block, over bool) {
	lines := strings.SplitAfter(text, "\n")
	last := len(lines) - 1
	begins := func(line, with string) bool { return strings.IndexAny(strings.TrimSpace(line), with) == 0 }
	top := last
	for i, line := range lines {
		row := strings.TrimSpace(line)
		tick := row[:len(row)-len(strings.TrimLeft(row, "`~"))]
		if b.mark == "" && len(tick) >= 3 {
			top, b.frame, b.mark = i, 1, tick
		} else if b.mark != "" && row == tick && strings.HasPrefix(row, b.mark) {
			top, b.frame, b.mark, over = last, 0, "", i == last
		}
	}
	switch {
	case b.mark != "" || over:
	case begins(lines[last], "|"):
		for b.frame = 2; top > 0 && begins(lines[top-1], "|"); top-- {
		}
	default:
		for top > 0 && strings.TrimSpace(lines[top-1]) != "" {
			top--
		}
		top += max(0, slices.IndexFunc(lines[top:], func(l string) bool { return begins(l, "-*+0123456789") })) // what leads up to a list is not in it
	}
	at := func(i int) int { return len(strings.Join(lines[:i], "")) }
	b.top, b.last = at(top), at(last)
	return b, over
}

// seam is where half an answer and the rest of it meet. Its writer begins again
// with the line it was cut off in, or the table or code around that: the rest
// stands in a message of its own, where half a line cannot be read and a row
// without its head is no table. What it has written again goes above.
type seam struct {
	Keep  string // stays above
	Again string // is to be written again
	Block bool   // which is a table or code from its beginning
}

func seamOf(text string) seam {
	text = strings.TrimRightFunc(text, unicode.IsSpace)
	b, over := lastBlock(text)
	if over {
		return seam{Keep: text}
	}
	rows := strings.SplitAfter(text[b.top:], "\n")
	if b.frame > 0 && (len(rows) <= b.frame || utf8.RuneCountInString(text[b.top:]) <= wholeBlock) {
		return seam{Keep: text[:b.top], Again: text[b.top:], Block: b.top < b.last}
	}
	return seam{Keep: text[:b.last], Again: strings.Join(rows[:b.frame], "") + text[b.last:]}
}

// solid is the lines of a text without what a writer may set some other way the next time.
func solid(text string) []string {
	var rows []string
	for line := range strings.Lines(text) {
		if row := strings.Join(strings.Fields(line), ""); row != "" {
			rows = append(rows, strings.ReplaceAll(row, "*", ""))
		}
	}
	return rows
}

// mended is what stays of half an answer now that text is there below it. The first
// line of that decides. If it is the one that broke off, only that goes. If it is the
// first of the table, the code or the list, all of it goes, once all of it stands there
// again. If it is neither or could be both, nothing does: better twice than not at all.
func mended(half, text string, whole bool) (string, bool) {
	half = strings.TrimRightFunc(half, unicode.IsSpace)
	b, over := lastBlock(half)
	old, now := solid(half[b.top:]), solid(text)
	if over || len(old) == 0 {
		return "", false
	}
	for b.frame > 0 && len(now) > 0 && !strings.HasPrefix(now[0], old[0]) {
		now = now[1:] // a word before the table or the code
	}
	first, broken := min(b.frame, len(old)-1), old[len(old)-1]
	if len(now) <= first {
		return "", false
	}
	switch again, goesOn := now[first] == old[first], strings.HasPrefix(now[first], broken); {
	case goesOn && first == len(old)-1, again && !goesOn && strings.HasPrefix(strings.Join(now, "\n"), strings.Join(old, "\n")):
		return strings.TrimSpace(half[:b.top]), true
	case again || !goesOn || !whole && len(now) == first+1:
		return "", false
	}
	return strings.TrimSpace(strings.TrimSpace(half[:b.last]) + "\n" + b.mark), true
}

// expectAgain notes that the rest of a message is about to be written.
func expectAgain(ctx context.Context, h *Hub, sid domain.SessionID, half domain.MessageID) error {
	return h.store.SetSystemState(ctx, seamKey+string(sid), string(half))
}

// mend takes from half an answer what has been written again below it, as soon as
// that can be told. in is the message with the text, if there is one by now.
func mend(ctx context.Context, h *Hub, th domain.ThreadID, sid domain.SessionID, in domain.MessageID, text string, whole bool) error {
	half, err := h.store.GetSystemState(ctx, seamKey+string(sid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || half == string(in) {
		return err
	}
	done, err := h.store.MendHalf(ctx, seamKey+string(sid), domain.MessageID(half), func(half string) (string, bool) { return mended(half, text, whole) })
	if done {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": th})
	}
	return err
}

// mendNow does so while the rest is being written.
func mendNow(ctx context.Context, h *Hub, sess domain.Session, revision int) error {
	if revision%mendEvery != 0 {
		return nil
	}
	if _, err := h.store.GetSystemState(ctx, seamKey+string(sess.ID)); err != nil {
		return nil //nolint:nilerr // nothing to mend, which is so nearly always
	}
	d, err := h.store.OpenDraft(ctx, sess.ThreadID, sess.ID)
	if err != nil {
		return err
	}
	return mend(ctx, h, sess.ThreadID, sess.ID, "", allSaid(d.Said), false)
}
