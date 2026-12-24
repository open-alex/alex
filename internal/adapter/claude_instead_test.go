package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Claude hears nothing while it works. What the owner says instead of approving
// gets to it as the answer to its request, once, and nothing it asked for before
// it could know that is put to the owner any more.
func TestWhatIsSaidInsteadOfApprovingGoesWithTheRefusal(t *testing.T) {
	t.Parallel()
	speaks := filepath.Join(t.TempDir(), "speaks")
	a := NewClaudeAdapter(script(t, `echo '{"type":"system","subtype":"init","session_id":"native"}'
while :; do if [ -e "`+speaks+`" ]; then rm "`+speaks+`"; echo '{"type":"stream_event","event":{"type":"message_start"}}'
echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"好"}}}'; fi; sleep 0.05; done`), "")
	t.Cleanup(func() { _ = a.Close(t.Context()) })
	startTurn(t, t.Context(), a, "")
	next := func(kind string) domain.ApprovalID {
		t.Helper()
		select {
		case ev := <-a.Events():
			if ev.Kind != kind {
				t.Fatalf("%+v, want %s", ev, kind)
			}
			return ev.ApprovalID
		case <-time.After(stopLimit):
			t.Fatalf("no %s", kind)
			return ""
		}
	}
	next("started")
	told := make(chan string, 1)
	ask := func(command string) {
		go func() {
			var r struct{ Behavior, Message string }
			_ = json.Unmarshal(a.Ask("ses", "/work", json.RawMessage(`{"tool_name":"Bash","tool_use_id":"`+command+`","input":{"command":"`+command+`"}}`)), &r)
			told <- r.Behavior + ": " + r.Message
		}()
	}
	answer := func(has, not string) {
		t.Helper()
		select {
		case got := <-told:
			if !strings.HasPrefix(got, "deny: ") || !strings.Contains(got, has) || not != "" && strings.Contains(got, not) {
				t.Fatalf("Claude is told %q", got)
			}
		case <-time.After(stopLimit):
			t.Fatal("Claude is still waiting")
		}
	}
	const words = "不用数了，说个大概"

	if a.Steer(t.Context(), "ses", words) == nil {
		t.Fatal("words were taken in that nothing carries to Claude")
	}
	ask("wc -l *.csv")
	first := next("approval")
	if a.Steer(t.Context(), "other", words) == nil {
		t.Fatal("another conversation took the words")
	}
	if err := a.Steer(t.Context(), "ses", words); err != nil {
		t.Fatal(err)
	}
	if err := a.ResolveApproval(t.Context(), "ses", first, false); err != nil {
		t.Fatal(err)
	}
	answer("接下来照本人刚说的做：\n"+words, "")
	ask("ls -la") // of the same breath: Claude has not read that yet
	answer("这一步也没有执行", words)

	if err := os.WriteFile(speaks, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	next("delta")
	ask("cat notes.md") // and this it wants knowing it
	second := next("approval")
	if err := a.ResolveApproval(t.Context(), "ses", second, false); err != nil {
		t.Fatal(err)
	}
	answer("本人没有同意", words)

	// The button is pressed just as the words come in: they win, and no words are lost.
	ask("rm notes.md")
	third := next("approval")
	if err := a.Steer(t.Context(), "ses", "留着它"); err != nil {
		t.Fatal(err)
	}
	if a.ResolveApproval(t.Context(), "ses", third, true) == nil {
		t.Fatal("the Hub would tell the owner that it ran")
	}
	answer("留着它", "")

	// None of them ran, so none has failed.
	for _, command := range []string{"wc -l *.csv", "ls -la", "cat notes.md", "rm notes.md"} {
		if status, shown := a.failedStep(command, "words for the model"); status != "denied" || shown != "" {
			t.Errorf("%s: %s %q", command, status, shown)
		}
	}
}
