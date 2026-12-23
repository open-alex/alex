package adapter

import (
	"context"
	"strings"
	"testing"
	"time"
)

// steerable is a Codex that has written its answer and then does as told when
// more words come in.
func steerable(t *testing.T, onSteer string) *CodexAdapter {
	t.Helper()
	a := NewCodexAdapter(script(t, `while read -r line; do
id=$(expr "$line" : '.*"id":\([0-9]*\)')
case "$line" in
*thread/start*) echo '{"id":'$id',"result":{"thread":{"id":"native"}}}' ;;
*turn/start*) echo '{"id":'$id',"result":{"turn":{"id":"tu"}}}'
	echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"写好的回答"}}}' ;;
*turn/steer*) `+onSteer+` ;;
esac; done`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "")
	for limit := time.After(stopLimit); ; {
		select {
		case ev := <-a.Events():
			if ev.Kind == "delta" {
				return a
			}
		case <-limit:
			t.Fatal("no answer")
		}
	}
}

const codexDone = `echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}'`

// Codex refuses words that come after it has finished. That used to fail the
// whole turn, and with it the answer it had already written.
func TestCodexKeepsItsAnswerWhenItRefusesMoreWords(t *testing.T) {
	t.Parallel()
	a := steerable(t, `echo '{"id":'$id',"error":{"code":-32600,"message":"no active turn to steer"}}'; `+codexDone)
	if err := a.Steer(t.Context(), "ses", "再加一个日期"); err == nil || !strings.Contains(err.Error(), "no active turn to steer") {
		t.Errorf("the refusal was kept back: %v", err)
	}
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "写好的回答" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}
	expectNoMore(t, a)
}

// Only an answer from Codex tells whether it took the words in.
func TestCodexWordsCountOnceItHasAnswered(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer string
		taken  bool
	}{
		"taken":         {`sleep 0.3; echo '{"id":'$id',"result":{"turnId":"tu"}}'; ` + codexDone, true},
		"gone meantime": {`exit 0`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := steerable(t, tc.answer)
			begun := time.Now()
			err := a.Steer(t.Context(), "ses", "再加一个日期")
			if (err == nil) != tc.taken || tc.taken && time.Since(begun) < 300*time.Millisecond {
				t.Fatalf("after %s: %v", time.Since(begun), err)
			}
		})
	}
}

// Words can come before Codex has named the turn. They are refused, not lost.
func TestCodexRefusesWordsBeforeTheTurnHasAName(t *testing.T) {
	t.Parallel()
	a := NewCodexAdapter(script(t, `read -r init; read -r thread; echo '{"id":2,"result":{"thread":{"id":"native"}}}'
read -r turn; sleep 1; echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"完成"}}}'; `+codexDone+`; read -r end`), "")
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	startTurn(t, t.Context(), a, "")
	for ev := range a.Events() {
		if ev.Kind == "started" {
			break
		}
	}
	if err := a.Steer(t.Context(), "ses", "再加一个日期"); err == nil {
		t.Fatal("words nobody read were reported as taken in")
	}
	if text, end := turnEnd(t, a); end.Kind != "completed" || text != "完成" {
		t.Fatalf("the turn ended with %q and %+v", text, end)
	}
}
