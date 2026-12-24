package adapter

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// Claude answers while a command runs in the background, and speaks again once
// that is done. What it said first is an answer too. The Hub knows what was read of
// them and shows the same only once.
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
		{"the same again", says(first) + says(first), first + "\n\n" + first, first, "completed"},
		{"the whole again, with more", says(first) + says(first+"都过了。"), first + "\n\n" + first + "都过了。", first + "都过了。", "completed"},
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
					answers, last = append(answers, ev.Text), ev.Text[len(ev.Text)-ev.LastAnswer:]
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

// Claude has answered and the owner presses stop. Only what was at rest by then is
// done. The answer stays either way.
func TestClaudeIsNotDoneWhileACommandOfItsRuns(t *testing.T) {
	t.Parallel()
	const (
		begins = `echo '{"type":"system","subtype":"init","session_id":"s"}'` + "\n"
		runs   = `echo '{"type":"system","subtype":"task_started","task_id":"b1","tool_use_id":"t1","is_backgrounded":true}'` + "\n"
		ends   = `echo '{"type":"system","subtype":"task_notification","task_id":"b1","tool_use_id":"t1","status":"completed"}'` + "\n"
		answer = `echo '{"type":"assistant","message":{"content":[{"type":"text","text":"手册改好了。"}]}}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"手册改好了。"}'
`
		more = `echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"测试过了"}}}'` + "\n"
	)
	for name, c := range map[string][2]string{
		"slow to leave":                {begins + answer, "completed"},
		"the command is done as well":  {begins + runs + ends + answer, "completed"},
		"the command runs":             {begins + runs + answer, "error"},
		"it speaks about the command":  {begins + runs + answer + ends + begins + more, "error"},
		"it has spoken about it, too":  {begins + runs + answer + ends + begins + answer, "completed"},
		"it is sent to the background": {begins + strings.Replace(strings.Replace(runs, "task_started", "task_updated", 1), `"is_backgrounded":true`, `"patch":{"is_backgrounded":true}`, 1) + answer, "error"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "out")
			a := NewClaudeAdapter(script(t, c[0]+"sh -c '"+writing(file)+"'"), "")
			startTurn(t, t.Context(), a, "")
			waitWriting(t, file)
			stop(t, a)
			want := strings.TrimSpace(strings.Repeat("手册改好了。\n\n", strings.Count(c[0], `"result":`)))
			if reply, end := turnEnd(t, a); reply != want || end.Kind != c[1] {
				t.Errorf("answered %q and ended with %s, want %q and %s", reply, end.Kind, want, c[1])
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

// Claude Code 2.1 ends its own command when it is told to stop, says so, and leaves
// without an error. What was cut off comes along, and where it was as far as its
// output tells.
func TestClaudeSaysWhichCommandWasCutOff(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "b1.output")
	if err := os.WriteFile(out, []byte("写到 21\n写到 22\n\n[killed]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const (
		begins = `echo '{"type":"system","subtype":"init","session_id":"s"}'` + "\n"
		asks   = `echo '{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"node count.mjs","description":"Count up","run_in_background":true}}]}}'` + "\n"
		runs   = `echo '{"type":"system","subtype":"task_started","task_id":"b1","tool_use_id":"t1","description":"Count up","is_backgrounded":true}'` + "\n"
		answer = `echo '{"type":"assistant","message":{"content":[{"type":"text","text":"跑起来了，跑完告诉你。"}]}}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"跑起来了，跑完告诉你。"}'
`
		over = `{"type":"system","subtype":"task_notification","task_id":"b1","tool_use_id":"t1","status":"%s","summary":"Count up","duration_ms":9851}`
	)
	told := `echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"running","is_error":false}]},"tool_use_result":{"backgroundTaskId":"b1","backgroundOutputPath":"` + out + `"}}'` + "\n"
	leaves := func(said string) string { return `trap 'echo "$said"; exit 0' INT; said='` + said + "'\n" }
	stopped := strings.Replace(over, "%s", "stopped", 1)
	for name, c := range map[string]struct {
		script, end string
		cut         []protocol.CutShort
	}{
		"it ran until the stop":    {leaves(stopped) + begins + asks + runs + told + answer, "error", []protocol.CutShort{{What: "node count.mjs", RanMS: 9851, Last: "写到 22"}}},
		"its output is not known":  {leaves(stopped) + begins + asks + runs + answer, "error", []protocol.CutShort{{What: "node count.mjs", RanMS: 9851}}},
		"it was done just then":    {leaves(strings.Replace(over, "%s", "completed", 1)) + begins + asks + runs + told + answer, "completed", nil},
		"Claude had ended it":      {leaves("") + begins + asks + runs + told + "echo '" + stopped + "'\n" + answer, "completed", nil},
		"nothing ran besides it":   {leaves("") + begins + answer, "completed", nil},
		"it only has a name":       {leaves(stopped) + begins + runs + answer, "error", []protocol.CutShort{{What: "Count up", RanMS: 9851}}},
		"it ends without a word":   {leaves("") + begins + asks + runs + told + answer, "error", []protocol.CutShort{{What: "node count.mjs", Last: "写到 22"}}},
		"the command is not short": {leaves(stopped) + begins + strings.Replace(asks, "node count.mjs", strings.Repeat("sleep 1; ", 20), 1) + runs + answer, "error", []protocol.CutShort{{What: "Count up", RanMS: 9851}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := filepath.Join(t.TempDir(), "out")
			// Without a trap a shell goes on when the command it waits for ended by itself.
			a := NewClaudeAdapter(script(t, c.script+"sh -c 'trap \"exit 130\" INT; "+writing(file)+"'"), "")
			startTurn(t, t.Context(), a, "")
			waitWriting(t, file)
			nextOf(t, a, "delta") // so that what was said before the stop is also read before it
			stop(t, a)
			reply, end := turnEnd(t, a)
			for i := range end.Cut {
				if c.cut != nil && c.cut[0].RanMS == 0 {
					end.Cut[i].RanMS = 0 // measured here, and never the same
				}
			}
			if reply != "跑起来了，跑完告诉你。" || end.Kind != c.end || !slices.Equal(end.Cut, c.cut) {
				t.Errorf("answered %q, ended with %s and cut %+v, want %s and %+v", reply, end.Kind, end.Cut, c.end, c.cut)
			}
		})
	}
}
