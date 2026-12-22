package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestAskOnce(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	d := &Daemon{cfg: DaemonConfig{Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessCC: adapter.NewFakeAdapter("")}}}
	ask := func(prompt string) (protocol.AskOnceResult, error) {
		return d.askOnce(t.Context(), protocol.AskOnceParams{Harness: domain.HarnessCC, Prompt: prompt})
	}
	if got, err := ask("[FAKE:PICK:say_T1:0.9]"); err != nil || got.Text != `{"choice":"say_T1","sure":0.9}` || got.Input == 0 {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := ask("[FAKE:429]"); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("got %v", err)
	}
	if _, err := ask("[FAKE:APPROVAL]"); err == nil || !strings.Contains(err.Error(), "想用工具") {
		t.Fatalf("got %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "alex-ask-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	if _, err := d.askOnce(t.Context(), protocol.AskOnceParams{Harness: "agy", Prompt: "x"}); err == nil {
		t.Fatal("an executor that cannot do without tools was asked")
	}
}

// With ALEX_ASK_ONCE=cc:model or codex:model this asks the real executor.
func TestAskOnceLive(t *testing.T) {
	kind, model, ok := strings.Cut(os.Getenv("ALEX_ASK_ONCE"), ":")
	if !ok {
		t.Skip("needs a real executor")
	}
	from := time.Now()
	got, err := (&Daemon{}).askOnce(t.Context(), protocol.AskOnceParams{Harness: domain.HarnessKind(kind), Model: model, Effort: "low", Prompt: `只输出 {"choice":"a"}，不要别的。`})
	if err != nil || !strings.Contains(got.Text, `"a"`) {
		t.Fatalf("got %+v %v", got, err)
	}
	t.Logf("%s %+v", time.Since(from).Round(time.Millisecond), got)
}
