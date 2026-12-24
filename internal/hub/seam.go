package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
)

const (
	seamKey = "seam:"
	// A table or a piece of code is written again as a whole up to this many
	// characters. A longer one goes on under its head, for that would take minutes.
	wholeBlock = 1500
	// And a paragraph up to this many. In a longer one it is the sentence.
	wholeLine = 300
	// By so much of a line it is recognized. A line with less in it is not enough.
	knownBy, tooLittle = 24, 4
	mendEvery          = 8 // pieces of an answer
)

// seam is where half an answer and the rest of it meet. Its writer begins again
// with the line it was cut off in, or the table or code around that: the rest
// stands in a message of its own, where half a line cannot be read and a row
// without its head is no table. What it has written again goes above.
type seam struct {
	Message domain.MessageID `json:"message"`
	Keep    string           `json:"keep"`            // stays above
	Close   string           `json:"close,omitempty"` // ends the code block that Keep leaves open
	Again   string           `json:"again"`           // is written again
	Line    string           `json:"line"`            // by which that is recognized
}

var tableRule = regexp.MustCompile(`^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$`)

func seamOf(text string) seam {
	text = strings.TrimRightFunc(text, unicode.IsSpace)
	lines := strings.SplitAfter(text, "\n")
	at := func(i int) int { return len(strings.Join(lines[:i], "")) }
	last, fence, mark, head := len(lines)-1, -1, "", -1
	for i, line := range lines {
		row := strings.TrimSpace(line)
		tick := row[:len(row)-len(strings.TrimLeft(row, "`~"))]
		switch {
		case fence >= 0:
			if len(tick) >= len(mark) && tick == row && strings.HasPrefix(row, mark) {
				if fence = -1; i == last {
					return seam{Keep: text}
				}
			}
		case len(tick) >= 3:
			fence, mark = i, tick
		case !strings.Contains(row, "|"):
			head = -1
		case head < 0 && i > 0 && strings.Contains(lines[i-1], "|") && tableRule.MatchString(row):
			head = i - 1
		}
	}
	from, before := last, ""
	switch size := func(i int) int { return utf8.RuneCountInString(text[at(i):]) }; {
	case fence >= 0 && size(fence) <= wholeBlock:
		from = fence
	case fence >= 0:
		from = max(fence+1, enough(lines, last))
		before = lines[fence]
	case head >= 0 && (size(head) <= wholeBlock || last <= head+1):
		from = head
	case head >= 0:
		before = lines[head] + lines[head+1]
	case strings.HasPrefix(strings.TrimSpace(lines[last]), "|"): // a table that has not got to its first row
		for from > 0 && strings.HasPrefix(strings.TrimSpace(lines[from-1]), "|") {
			from--
		}
	default:
		from = enough(lines, last)
	}
	cut, line := at(from), lines[from]
	if fence < 0 && head < 0 && from == last && utf8.RuneCountInString(line) > wholeLine {
		n := sentence(line)
		cut, line = cut+n, line[n:]
	}
	s := seam{Keep: text[:cut], Again: before + text[cut:], Line: line}
	switch {
	case fence >= 0 && from == fence:
		for _, line := range lines[fence+1:] {
			if letters(line) >= tooLittle {
				s.Line = line
				break
			}
		}
	case fence >= 0:
		s.Close = mark
	case head >= 0:
		s.Line = lines[head]
	}
	return s
}

// enough is the last line, or one before it if there is too little in that to know it by.
func enough(lines []string, last int) int {
	for i := last; i >= 0; i-- {
		if letters(lines[i]) >= tooLittle {
			return i
		}
	}
	return last
}

// sentence is where the last one of a paragraph begins that has enough in it.
func sentence(line string) int {
	end := len(line)
	for end > 0 {
		at := strings.LastIndexAny(line[:end], "。！？!?")
		if at < 0 {
			return 0
		}
		_, size := utf8.DecodeRuneInString(line[at:])
		rest := line[at+size:]
		begin := len(line) - len(strings.TrimLeft(rest, " 」』”’）)*"))
		if letters(line[begin:]) >= tooLittle {
			return begin
		}
		end = at
	}
	return 0
}

func letters(s string) (n int) {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

func solid(s string) string { return strings.Join(strings.Fields(s), "") }

// writtenAgain tells whether text has the line once more, and at least as much
// from there on as was cut off. A whole answer may put that shorter.
func (s seam) writtenAgain(text, cut string, whole bool) bool {
	known := []rune(solid(s.Line))
	known = known[:min(len(known), knownBy)]
	if letters(string(known)) < tooLittle {
		return false
	}
	for at := 0; at < len(text); {
		line, _, _ := strings.Cut(text[at:], "\n")
		if strings.HasPrefix(solid(line), string(known)) {
			return whole || len(solid(text[at:])) >= len(solid(cut))
		}
		at += len(line) + 1
	}
	return false
}

// expectAgain notes that the rest of a message is about to be written.
func expectAgain(ctx context.Context, h *Hub, sid domain.SessionID, half domain.MessageID, s seam) error {
	if s.Again == "" {
		return nil
	}
	s.Message = half
	raw, _ := json.Marshal(s)
	return h.store.SetSystemState(ctx, seamKey+string(sid), string(raw))
}

// mend takes from half an answer what has been written again below it, as soon as
// that can be told. Whoever goes on some other way leaves all of it there. in is the
// message with the text, if there is one by now.
func mend(ctx context.Context, h *Hub, th domain.ThreadID, sid domain.SessionID, in domain.MessageID, text string, whole bool) error {
	raw, err := h.store.GetSystemState(ctx, seamKey+string(sid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	var s seam
	if err != nil || json.Unmarshal([]byte(raw), &s) != nil || s.Message == in {
		return err
	}
	done, err := h.store.MendHalf(ctx, seamKey+string(sid), s.Message, s.Keep, s.Close, func(cut string) bool { return s.writtenAgain(text, cut, whole) })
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
