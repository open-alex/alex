package adapter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// asking is a Codex that wants a command approved and writes down what it hears.
func codexAsks(t *testing.T, onSteer string) (a *CodexAdapter, ask protocol.AdapterEvent, lines func(n int) []string) {
	t.Helper()
	heard := filepath.Join(t.TempDir(), "heard")
	a = NewCodexAdapter(script(t, `while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*) echo '{"id":'$id',"result":{"thread":{"id":"native"}}}' ;;
*turn/start*) echo '{"id":'$id',"result":{"turn":{"id":"tu"}}}'
	echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"id":77,"method":"item/commandExecution/requestApproval","params":{"itemId":"i1","command":"go test ./..."}}' ;;
*turn/steer*) echo "$line" >>"`+heard+`"; `+onSteer+` ;;
*decision*) echo "$line" >>"`+heard+`" ;;
esac; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "")
	for ask.Kind != "approval" {
		select {
		case ask = <-a.Events():
		case <-time.After(stopLimit):
			t.Fatal("it never asked")
		}
	}
	return a, ask, func(n int) (got []string) {
		t.Helper()
		for limit := time.Now().Add(stopLimit); time.Now().Before(limit); time.Sleep(20 * time.Millisecond) {
			b, _ := os.ReadFile(heard)
			if got = strings.Split(strings.TrimSpace(string(b)), "\n"); len(got) >= n && got[0] != "" {
				return got
			}
		}
		t.Fatalf("heard %q", got)
		return nil
	}
}

// "decline" alone ends one step, and Codex tried another way without a word.
func TestCodexHearsWhatARefusalMeans(t *testing.T) {
	t.Parallel()
	for name, onSteer := range map[string]string{
		"takes it in": `echo '{"id":'$id',"result":{"turnId":"tu"}}'`,
		"refuses it":  `echo '{"id":'$id',"error":{"code":-32600,"message":"unknown"}}'`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, ask, lines := codexAsks(t, onSteer)
			if err := a.ResolveApproval(t.Context(), "ses", ask.ApprovalID, false); err != nil {
				t.Fatal(err)
			}
			got := lines(2)
			if !strings.Contains(got[0], "turn/steer") || !strings.Contains(got[0], "不要换个写法再试") || !strings.Contains(got[1], `"decision":"decline"`) {
				t.Fatalf("heard %q", got)
			}
		})
	}
}

func TestCodexHearsNothingElseWithAnApproval(t *testing.T) {
	t.Parallel()
	a, ask, lines := codexAsks(t, "true")
	if err := a.ResolveApproval(t.Context(), "ses", ask.ApprovalID, true); err != nil {
		t.Fatal(err)
	}
	if got := lines(1); len(got) != 1 || !strings.Contains(got[0], `"decision":"accept"`) {
		t.Fatalf("heard %q", got)
	}
}
