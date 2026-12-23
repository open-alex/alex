package adapter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// Claude answers while a command runs in the background, and speaks again once
// that is done. What it said first is an answer too.
func TestClaudeKeepsEveryAnswerOfATurn(t *testing.T) {
	const first, limit = "手册改好了：第一章重写，第二章补了表。测试在后台跑。", "You have hit your limit"
	says := func(text string) string {
		return `echo '{"type":"assistant","message":{"content":[{"type":"text","text":"` + text + `"}]}}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"` + text + `"}'
`
	}
	limited := `echo '{"type":"assistant","message":{"content":[{"type":"text","text":"` + limit + `"}]}}'
echo '{"type":"result","subtype":"success","is_error":true,"result":"` + limit + `"}'
`
	fails := limited + "exit 1\n"
	const both = first + "\n\n测试过了。"
	for _, c := range []struct{ name, script, answer, last, end string }{
		{"one answer", says(first), first, first, "completed"},
		{"one answer of two paragraphs", says(first + `\\n\\n测试过了。`), both, both, "completed"},
		{"a line about the tests follows", says(first) + says("测试过了。"), both, "测试过了。", "completed"},
		{"the same again", says(first) + says(first), first, first, "completed"},
		{"the whole again, with more", says(first) + says(first+"都过了。"), first + "都过了。", first + "都过了。", "completed"},
		{"an end without the words", says(first) + strings.Replace(says("测试过了。"), `"result":"测试过了。"`, `"result":""`, 1), both, "测试过了。", "completed"},
		{"the limit is reached afterwards", says(first) + fails, first, first, "error"},
		{"the limit is reached at once", fails, "", "", "error"},
		{"it goes on after the limit", says(first) + limited + says("测试过了。"), both, "测试过了。", "completed"},
		{"the limit, and then no words", says(first) + limited + says(""), first, first, "completed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := NewClaudeAdapter(script(t, `echo '{"type":"system","subtype":"init","session_id":"s"}'
`+c.script), "")
			startTurn(t, t.Context(), a, "")
			var answers []string
			var last string
			var end protocol.AdapterEvent
			for end.Kind == "" {
				switch ev := <-a.Events(); ev.Kind {
				case "message":
					answers, last = append(answers, ev.Text), ev.Text[ev.LastAnswer:]
				case "completed", "error":
					end = ev
				}
			}
			if got := strings.Join(answers, "|"); got != c.answer || last != c.last || end.Kind != c.end {
				t.Errorf("answered %q, at last %q, and ended with %s, want %q, %q and %s", got, last, end.Kind, c.answer, c.last, c.end)
			}
			if c.end == "error" && end.ErrorMessage != limit {
				t.Errorf("the reason is %q", end.ErrorMessage)
			}
		})
	}
}

// Claude has said its last word, but takes its time to leave. The answer is
// there by then, and the turn is over once Claude is gone.
func TestClaudeAnswersBeforeItIsGone(t *testing.T) {
	const answer = "手册改好了"
	for end, last := range map[string]string{
		"completed": "",
		"error":     `echo '{"type":"result","subtype":"success","is_error":true,"result":"You have hit your limit"}'`,
	} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			gone := filepath.Join(t.TempDir(), "gone")
			a := NewClaudeAdapter(script(t, `echo '{"type":"system","subtype":"init","session_id":"s"}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"`+answer+`"}'
`+last+`
exec >&-
until [ -e "`+gone+`" ]; do sleep 0.05; done`), "")
			startTurn(t, t.Context(), a, "")
			for out := false; !out; {
				select {
				case ev := <-a.Events():
					if ev.Kind == "completed" || ev.Kind == "error" {
						t.Fatalf("%s came first", ev.Kind)
					}
					out = ev.Kind == "message" && ev.Text == answer
				case <-time.After(5 * time.Second):
					t.Fatal("the answer waits until Claude is gone")
				}
			}
			if err := os.WriteFile(gone, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if text, ev := turnEnd(t, a); ev.Kind != end || text != "" {
				t.Errorf("the turn ended with %q and %+v", text, ev)
			}
		})
	}
}
