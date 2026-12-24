package node

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/decide"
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
	// It may have thought all that time, so the Hub hears what it knows of that.
	soon, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if got, err := d.askOnce(soon, protocol.AskOnceParams{Harness: domain.HarnessCC, Prompt: "[FAKE:SLOW]"}); err == nil || got.Failed != "没有在时限内回答" {
		t.Fatalf("got %+v %v", got, err)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "alex-ask-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	if got, err := d.askOnce(t.Context(), protocol.AskOnceParams{Harness: "agy", Prompt: "x"}); err == nil {
		t.Fatal("an executor that cannot do without tools was asked")
	} else if got.Failed != "" {
		t.Fatal("it was never asked, so it costs nothing")
	}
}

// With ALEX_ASK_ONCE=cc:model or codex:model this asks the real executor, and
// with ALEX_ASK_ALL=1 it has it sort all the sentences of package decide.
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
	if os.Getenv("ALEX_ASK_ALL") == "" {
		return
	}
	// The same sentences decide.TestLive puts to an address.
	var mu sync.Mutex
	var group sync.WaitGroup
	var right, did, wrong, stopped, failed int
	var took []time.Duration
	var off []string
	var tokens protocol.AskOnceResult
	room := make(chan struct{}, 5)
	for _, c := range decide.Cases() {
		group.Go(func() {
			room <- struct{}{}
			defer func() { <-room }()
			from := time.Now()
			got, err := (&Daemon{}).askOnce(t.Context(), protocol.AskOnceParams{Harness: domain.HarnessKind(kind), Model: model, Effort: "low", Prompt: decide.Prompt(c.Question)})
			var a decide.Answer
			if err == nil {
				a, err = decide.Read(c.Question, got.Text)
			}
			mu.Lock()
			defer mu.Unlock()
			took = append(took, time.Since(from))
			tokens.Input, tokens.Cached, tokens.Output = tokens.Input+got.Input, tokens.Cached+got.Cached, tokens.Output+got.Output
			if err != nil {
				failed++
				off = append(off, fmt.Sprintf("%s → %v", c.Say, err))
				return
			}
			if c.Right(a) {
				right++
			} else {
				off = append(off, fmt.Sprintf("%s → %s %.2f，应为 %v", c.Say, a.Choice, a.Sure, c.Want))
			}
			if c.Settled(a) {
				did++
				if !c.Right(a) {
					wrong++
				}
			}
			if c.StopsWrongly(a) {
				stopped++
			}
		})
	}
	group.Wait()
	slices.Sort(took)
	t.Logf("判对 %d/%d，直接办 %d，办错 %d，误停 %d，没答成 %d；中位 %s，最慢一成 %s；输入 %d，缓存 %d，输出 %d\n%s", right, len(took), did, wrong, stopped, failed,
		took[len(took)/2].Round(time.Millisecond), took[len(took)*9/10].Round(time.Millisecond), tokens.Input, tokens.Cached, tokens.Output, strings.Join(off, "\n"))
	if stopped > 0 {
		t.Error("误停不为 0")
	}
}
