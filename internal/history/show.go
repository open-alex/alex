package history

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/protocol"
)

const (
	pageSize = 16_000 // characters
	listed   = 96_000 // characters in all pages together
	oneLine  = 500
	nearby   = 8
)

// fixedSecret covers formats that protocol.MaskText leaves alone: keys of other
// services, and whatever stands behind "password:" and the like.
var fixedSecret = regexp.MustCompile(`(?i)(AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{30,}|xox[abeprs]-[0-9A-Za-z-]{10,}|gh[ousr]_[0-9A-Za-z]{16,}|github_pat_\w{20,}|glpat-[\w-]{16,}|eyJ[\w-]{8,}\.[\w-]{8,}\.[\w-]{8,}|-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z ]*PRIVATE KEY-----|$)|((?:password|passwd|secret|token|api[_-]?key|密码|口令|密钥|令牌)["']?\s*[:=：]\s*)["']?[^\s"',，。]{4,}|((?:密码|口令|密钥|令牌)\s*[是为]\s*)[!-~]{4,})`)

// contact is how a person is reached or registered: phone, ID card, mail.
var contact = regexp.MustCompile(`\b1[3-9]\d[ -]?\d{4}[ -]?\d{4}\b|\b\d{17}[\dXx]\b|\+\d[\d -]{7,}\d\b|\b[\w.%+-]+@[\w-]+(\.[\w-]+)+`)

// Mask covers keys and contact details before anybody gets to see them.
func Mask(text string) string {
	text = protocol.MaskText(text, len(text)+1)
	text = fixedSecret.ReplaceAllStringFunc(text, func(s string) string {
		m := fixedSecret.FindStringSubmatch(s)
		return m[3] + m[4] + "[REDACTED]"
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
	Lines  int   `json:"lines"` // given on this page and the ones before
	Total  int   `json:"total"`
	Talks  int   `json:"talks"`
	From   int64 `json:"from,omitempty"` // what is older was left out
	Unsure int   `json:"unsure,omitempty"`
	Unread int   `json:"unread,omitempty"`
}

// Page shows the latest sentences first.
func (f Found) Page(n int) (string, Seen) {
	var pages []string
	var page strings.Builder
	seen := Seen{Total: len(f.Lines), Talks: f.Talks, Unsure: f.Unsure, Unread: f.Unread}
	if !f.From.IsZero() {
		seen.From = f.From.Unix()
	}
	size, total, given := 0, 0, 0
	for i := len(f.Lines) - 1; i >= 0; i-- {
		s := f.Lines[i]
		line := fmt.Sprintf("#%d · %s · 对话 %d · %s\n%s\n", i+1, s.At.Local().Format("01-02 15:04"), s.Talk, place(s.Dir), short(s.Text, oneLine))
		width := utf8.RuneCountInString(line)
		if total+width > listed {
			seen.From = f.Lines[i+1].At.Unix()
			break
		}
		if size+width > pageSize && size > 0 {
			pages = append(pages, page.String())
			page.Reset()
			size = 0
		}
		page.WriteString(line)
		size, total, given = size+width, total+width, given+1
		if len(pages) < max(1, n) {
			seen.Lines = given
		}
	}
	if size > 0 {
		pages = append(pages, page.String())
	}
	var head strings.Builder
	fmt.Fprintf(&head, "本人亲手输入的话共 %d 句，出自 %d 段对话。这里从新到旧，第 %d 页，共 %d 页。\n", len(f.Lines), f.Talks, max(1, n), max(1, len(pages)))
	if seen.From != 0 {
		fmt.Fprintf(&head, "只列到 %s，更早的没有列。\n", time.Unix(seen.From, 0).Format("2006-01-02"))
	}
	if f.Unsure > 0 {
		fmt.Fprintf(&head, "另有 %d 条看不出是不是本人写的，没有列。\n", f.Unsure)
	}
	if f.Unread > 0 {
		fmt.Fprintf(&head, "有 %d 段对话没有读出来。\n", f.Unread)
	}
	if n < 1 {
		n = 1
	}
	if n > len(pages) {
		return head.String() + "这一页没有内容。", seen
	}
	return head.String() + "\n" + pages[n-1], seen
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
