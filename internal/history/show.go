package history

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

const (
	pageSize = 9_000   // bytes; for a model it does not know Codex cuts the middle out of a result past 10,000
	listed   = 360_000 // bytes in all pages together
	oneLine  = 300
	nearby   = 8
)

// contact is how a person is reached or registered: phone, ID card, mail.
var contact = regexp.MustCompile(`\b1[3-9]\d[ -]?\d{4}[ -]?\d{4}\b|\b\d{17}[\dXx]\b|\+\d[\d -]{7,}\d\b|\b[\w.%+-]+@[\w-]+(\.[\w-]+)+`)

// keylike is what looks like a key whatever was said around it: a UUID, a long
// run of letters and digits, or what stands behind the word password. Hashes of
// commits go with it.
var keylike = regexp.MustCompile(`\b[0-9A-Fa-f]{8}(?:-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}\b|[0-9A-Za-z]{24,}(?:\.[0-9A-Za-z]{16,})?|(?i:\b(?:password|passwd|pwd) +)[!-~]{6,}`)

// Mask covers keys and contact details before anybody gets to see them.
func Mask(text string) string {
	text = keylike.ReplaceAllStringFunc(protocol.Scrub(text), func(s string) string {
		if !strings.ContainsAny(s, "0123456789") { // just a long name
			return s
		}
		return "[REDACTED]"
	})
	return contact.ReplaceAllStringFunc(text, func(s string) string {
		if strings.HasPrefix(s, "git@") { // the address of a repository
			return s
		}
		return "[REDACTED]"
	})
}

func short(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > n {
		return fmt.Sprintf("%s…（共 %d 字）", string(r[:n]), len(r))
	}
	return text
}

func place(dir string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rest, ok := strings.CutPrefix(dir, home); ok && (rest == "" || rest[0] == os.PathSeparator) {
			return "~" + rest
		}
	}
	return dir
}

// Seen is how much of it a reader has been given.
type Seen struct {
	Lines  int   `json:"lines"` // on the pages that were handed out
	Total  int   `json:"total"`
	Talks  int   `json:"talks"`
	Pages  int   `json:"pages,omitempty"`
	From   int64 `json:"from,omitempty"` // what is older was left out
	Unsure int   `json:"unsure,omitempty"`
	Unread int   `json:"unread,omitempty"`
	Others int   `json:"others,omitempty"` // sentences in conversations that somebody else led
}

// talk is one conversation, its sentences from old to new.
type talk struct {
	number int
	said   []int // places in Lines
}

// talks lists the conversations, the latest first, but for those begun with a form
// and those that a reader found to be somebody else's.
func (f Found) talks(not []int) (list []*talk, others int) {
	by := map[int]*talk{}
	for i := len(f.Lines) - 1; i >= 0; i-- {
		n := f.Lines[i].Talk
		if f.made[n] > 0 || slices.Contains(not, n) {
			others++
			continue
		}
		if by[n] == nil {
			by[n] = &talk{number: n}
			list = append(list, by[n])
		}
		by[n].said = append(by[n].said, i)
	}
	for _, t := range list {
		slices.Reverse(t.said)
	}
	return list, others
}

func (f Found) title(t *talk) string {
	first, last := f.Lines[t.said[0]], f.Lines[t.said[len(t.said)-1]]
	return fmt.Sprintf("== 对话 %d · %s · %s 至 %s · %d 句", t.number, place(first.Dir), first.At.Local().Format("01-02"), last.At.Local().Format("01-02"), len(t.said))
}

// sheet is a page while it is filled.
type sheet struct {
	text  string
	lines int
}

// fill adds a line to the last page, or to a new one that begins with top.
func fill(pages []sheet, line, top string, lines int) []sheet {
	const around = 700 // bytes for what stands above and below
	if n := len(pages); n == 0 || pages[n-1].text != "" && len(pages[n-1].text)+len(line)+around > pageSize {
		pages = append(pages, sheet{text: top})
	}
	last := &pages[len(pages)-1]
	last.text, last.lines = last.text+line, last.lines+lines
	return pages
}

// List tells the conversations apart: where and when each was, and how it began
// and went on. Who is speaking in them is for the reader to find out.
func (f Found) List(n int) (string, Seen) {
	list, others := f.talks(nil)
	var pages []sheet
	for _, t := range list {
		all := 0
		for _, i := range t.said {
			all += len([]rune(f.Lines[i].Text))
		}
		text := fmt.Sprintf("%s，平均 %d 字\n  开头：%s\n", f.title(t), all/len(t.said), short(f.Lines[t.said[0]].Text, 70))
		if k := len(t.said); k > 2 {
			text += "  后来：" + short(f.Lines[t.said[k/2]].Text, 70) + "\n"
		}
		pages = fill(pages, text, "", 0)
	}
	n = max(1, n)
	head := fmt.Sprintf("对话目录，第 %d 页，共 %d 页。", n, max(1, len(pages)))
	if n == 1 && others > 0 {
		head += fmt.Sprintf("另有 %d 段的开头和好几段别的一样，是程序发的，没有列。", len(f.made))
	}
	seen := Seen{Talks: len(list), Pages: len(pages), Others: others}
	if n > len(pages) {
		return head + "\n这一页没有内容。", seen
	}
	return head + "\n\n" + pages[n-1].text, seen
}

// Page shows what was said in the conversations, one after the other, without those
// in not. Seen.Lines is of this page only.
func (f Found) Page(n int, not []int) (string, Seen) {
	list, others := f.talks(not)
	seen := Seen{Talks: len(list), Unsure: f.Unsure, Unread: f.Unread, Others: others}
	if !f.From.IsZero() {
		seen.From = f.From.Unix()
	}
	var pages []sheet
	total := 0
	for _, t := range list {
		seen.Total += len(t.said)
		if total > listed {
			seen.From = max(seen.From, f.Lines[t.said[len(t.said)-1]].At.Unix())
			continue
		}
		title := f.title(t)
		for k, i := range t.said {
			line, top := fmt.Sprintf("#%d %s %s\n", i+1, f.Lines[i].At.Local().Format("01-02 15:04"), short(f.Lines[i].Text, oneLine)), title+"（接上一页）\n"
			if k == 0 {
				line, top = title+"\n"+line, ""
			}
			pages = fill(pages, line, top, 1)
			total += len(line)
		}
	}
	seen.Pages = len(pages)
	n = max(1, n)
	head := fmt.Sprintf("第 %d 页，共 %d 页。", n, max(1, len(pages)))
	if n == 1 {
		head += fmt.Sprintf("共 %d 句，出自 %d 段对话，按对话排，最近的在前。", seen.Total, seen.Talks)
		if seen.From != 0 {
			head += fmt.Sprintf("只列到 %s，更早的没有列。", time.Unix(seen.From, 0).Format("2006-01-02"))
		}
		if f.Unsure > 0 {
			head += fmt.Sprintf("另有 %d 条看不出是不是本人写的，没有列。", f.Unsure)
		}
		if f.Unread > 0 {
			head += fmt.Sprintf("有 %d 段对话没有读出来。", f.Unread)
		}
	}
	if n > len(pages) {
		return head + "\n这一页没有内容。", seen
	}
	seen.Lines = pages[n-1].lines
	return head + "\n\n" + pages[n-1].text, seen
}

// Around shows what was said before and after a sentence, by both sides.
func (f Found) Around(ctx context.Context, number int) string {
	if number < 1 || number > len(f.Lines) {
		return "没有这个编号。"
	}
	s := f.Lines[number-1]
	var before []string
	var out []string
	after := 0
	err := rows(ctx, file{path: s.path, source: s.source}, true, func(n int, r record) bool {
		if r.talk != s.talk {
			return true
		}
		who := "对方"
		if r.owner {
			who = "本人"
		} else if !r.model {
			return true
		}
		text := short(Mask(r.text), oneLine)
		if n == s.row {
			text = short(Mask(r.text), 8*oneLine)
		}
		line := fmt.Sprintf("%s %s：%s", r.at.Local().Format("01-02 15:04"), who, text)
		switch {
		case n < s.row:
			if before = append(before, line); len(before) > nearby {
				before = before[1:]
			}
		case n == s.row:
			out = append(before, "→ "+line)
		default:
			out = append(out, line)
			after++
		}
		return after < nearby
	})
	if err != nil || len(out) == 0 {
		return "这段对话现在读不出来。"
	}
	return fmt.Sprintf("#%d 前后，目录 %s：\n%s", number, place(s.Dir), strings.Join(out, "\n"))
}
