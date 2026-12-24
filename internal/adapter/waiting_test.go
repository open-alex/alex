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

// What a turn waits for while nothing is written: the model that thinks, the one
// that does not answer and why, or a command of its own. The codes are what
// codex-cli 0.179.0 and Claude Code 2.1.354 sent when their model was refused,
// overloaded and out of reach.
func TestWhatATurnWaitsForIsTold(t *testing.T) {
	const (
		lost     = `{"method":"error","params":{"error":{"message":"Reconnecting... waiting for network","codexErrorInfo":{"responseStreamDisconnected":{"httpStatusCode":null}},"additionalDetails":"Connection failed: error sending request"},"willRetry":true}}`
		thought  = `{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"","estimated_tokens":50}}}`
		inBack   = `{"type":"system","subtype":"task_started","task_id":"b1","tool_use_id":"t1","description":"Count up","is_backgrounded":true}`
		says     = `{"type":"result","subtype":"success","is_error":false,"result":"跑起来了"}`
		again    = `{"type":"system","subtype":"api_retry","attempt":1,"error_status":`
		finished = `{"type":"system","subtype":"task_notification","task_id":"b1","status":"completed"}`
	)
	for name, c := range map[string]struct {
		raw  []string
		want []string
	}{
		"codex, no network":   {[]string{lost, lost}, []string{"retry link 1", "retry link 2"}},
		"codex, overloaded":   {[]string{strings.Replace(lost, `"httpStatusCode":null`, `"httpStatusCode":503`, 1)}, []string{"retry  1"}},
		"codex, too often":    {[]string{strings.Replace(lost, `"httpStatusCode":null`, `"httpStatusCode":429`, 1)}, []string{"retry limit 1"}},
		"codex, no reason":    {[]string{strings.Replace(lost, `{"responseStreamDisconnected":{"httpStatusCode":null}}`, `"other"`, 1)}, []string{"retry  1"}},
		"cc, no answer":       {[]string{again + `null}`}, []string{"retry link 1"}},
		"cc, overloaded":      {[]string{again + `529}`}, []string{"retry  1"}},
		"cc, too often":       {[]string{again + `429}`}, []string{"retry limit 1"}},
		"cc, it thinks":       {[]string{thought, thought, thought}, []string{"thinking  "}},
		"cc, its own command": {[]string{inBack, says}, []string{"background  Count up"}},
		"cc, that is over":    {[]string{inBack, says, finished, says}, []string{"background  Count up"}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "reply.ndjson")
			if err := os.WriteFile(path, []byte(strings.Join(c.raw, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var a protocol.HarnessAdapter = NewClaudeAdapter(writeReplayScript(t, path), "")
			if strings.HasPrefix(name, "codex") {
				a = NewCodexAdapter(writeCodexReplay(t, path), "")
			}
			startTurn(t, t.Context(), a, "")
			var got []string
			for limit, over := time.After(stopLimit), false; !over; {
				select {
				case ev := <-a.Events():
					if ev.Kind == "activity" {
						got = append(got, ev.ToolKind+" "+ev.ToolCallID+" "+ev.Text)
					}
					over = ev.Kind == "completed" || ev.Kind == "error"
				case <-limit:
					t.Fatal("the turn never ended")
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("told %q, want %q", got, c.want)
			}
		})
	}
}
