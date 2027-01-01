package node

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

func TestAskOnce(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	d := &Daemon{cfg: DaemonConfig{Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessCC: adapter.NewFakeAdapter("")}}}
	ask := func(prompt string) (protocol.AskOnceResult, error) {
		return d.askOnce(t.Context(), protocol.AskOnceParams{Harness: domain.HarnessCC, Prompt: prompt})
	}
	if got, err := ask("[FAKE:PICK:say_T1:0.9]"); err != nil || got.Text != `{"choice":"say_T1","sure":0.9}` || got.Input == 0 || got.CostUSD == nil || *got.CostUSD != 0.001 {
		t.Fatalf("got %+v %v", got, err)
	}
	if got, err := ask("[FAKE:429]"); err == nil || !strings.Contains(err.Error(), "429") || got.CostUSD != nil || !got.Class.Limited() {
		t.Fatalf("got %+v %v", got, err)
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

// Both RPCs carry a single optional amount. Exercise the translation from
// adapter events through the wire, including zero and incomplete totals.
func TestReplyUsageOnWire(t *testing.T) {
	t.Parallel()
	type price struct {
		usd      float64
		reported bool
	}
	for _, tc := range []struct {
		name     string
		kind     domain.HarnessKind
		prices   []price
		input    int64
		expected any
	}{
		{"equal totals", domain.HarnessCC, []price{{0.5, true}, {0.5, true}}, 24, 0.5},
		{"latest covers gap", domain.HarnessCC, []price{{0.5, true}, {}, {0.7, true}}, 36, 0.7},
		{"missing last", domain.HarnessCC, []price{{0.5, true}, {}}, 24, nil},
		{"reset", domain.HarnessCC, []price{{0.5, true}, {0, true}}, 24, 0.0},
		{"all cumulative", domain.HarnessAgy, []price{{0.5, true}, {0.8, true}}, 10, 0.8},
		{"per request", domain.HarnessPi, []price{{0.25, true}, {0.5, true}}, 20, 0.75},
		{"incomplete", domain.HarnessPi, []price{{}, {0.25, true}}, 20, nil},
		{"unpriced", domain.HarnessCodex, []price{{}}, 12, nil},
		{"legacy positive", domain.HarnessCC, []price{{0.5, false}}, 12, 0.5},
		{"negative", domain.HarnessCC, []price{{-1, true}}, 12, nil},
		{"invalid", domain.HarnessCC, []price{{math.NaN(), true}}, 12, nil},
		{"infinite", domain.HarnessCC, []price{{math.Inf(1), true}}, 12, nil},
		{"overflow", domain.HarnessPi, []price{{math.MaxFloat64, true}, {math.MaxFloat64, true}}, 20, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var u replyUsage
			var in, cached, out int64
			var cost *float64
			for _, p := range tc.prices {
				in, cached, out, cost = u.add(tc.kind, protocol.AdapterEvent{
					Kind: "usage", InputTokens: 10, CachedTokens: 4, CacheWrite: 2, OutputTokens: 1,
					CostUSD: p.usd, CostReported: p.reported,
				})
			}
			rows := int64(len(tc.prices))
			if tc.kind == domain.HarnessAgy {
				rows = 1
			}
			if in != tc.input || cached != 4*rows || out != rows {
				t.Fatalf("wrong tokens: input=%d cached=%d output=%d", in, cached, out)
			}
			for _, reply := range []any{protocol.AskOnceResult{CostUSD: cost}, protocol.OutsiderResult{CostUSD: cost}} {
				raw, err := json.Marshal(reply)
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]any
				if err := json.Unmarshal(raw, &fields); err != nil {
					t.Fatal(err)
				}
				if got, present := fields["cost_usd"]; got != tc.expected || present != (tc.expected != nil) {
					t.Fatalf("%T: %s, want cost %v", reply, raw, tc.expected)
				}
			}
		})
	}
	var once protocol.AskOnceResult
	var group protocol.OutsiderResult
	for _, result := range []any{&once, &group} {
		if err := json.Unmarshal([]byte(`{"text":"ok","input_tokens":3}`), result); err != nil {
			t.Fatal(err)
		}
	}
	if once.CostUSD != nil || group.CostUSD != nil || once.Input != 3 || group.Input != 3 {
		t.Fatalf("legacy reply changed: %+v %+v", once, group)
	}
}

// The program leaves while an executor still thinks about its one question. Nobody
// is there to hear the answer, so that goes first.
func TestAskOnceDoesNotOutliveTheProgram(t *testing.T) {
	dir := t.TempDir()
	pid := filepath.Join(dir, "pid")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := testprog.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\necho $$ >'"+pid+".new'\nmv '"+pid+".new' '"+pid+"'\nexec sleep 300\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.CloseNow() }()
		for {
			var msg protocol.WireMessage
			if wsjson.Read(r.Context(), c, &msg) != nil {
				return
			}
			if msg.Method != protocol.MethodNodeRegister {
				continue
			}
			result, _ := json.Marshal(protocol.NodeRegisterResult{NodeID: "nod_mac"})
			_ = wsjson.Write(r.Context(), c, protocol.WireMessage{ID: msg.ID, Result: result})
			question, _ := json.Marshal(protocol.AskOnceParams{Harness: domain.HarnessCC, Prompt: "起个标题"})
			_ = wsjson.Write(r.Context(), c, protocol.WireMessage{ID: "ask", Method: protocol.MethodAskOnce, Params: question})
		}
	}))
	defer srv.Close()
	d, err := NewDaemon(t.Context(), DaemonConfig{NodeName: "mac", NodeDir: t.TempDir(), HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http")})
	if err != nil {
		t.Fatal(err)
	}
	life, leave := context.WithCancel(t.Context())
	defer leave()
	stop := runTestDaemon(life, d)
	defer stop()
	asked := func() int {
		raw, _ := os.ReadFile(pid)
		n, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		return n
	}
	for end := time.Now().Add(20 * time.Second); asked() == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("nobody was asked")
		}
	}
	leave()
	if err := d.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(asked(), 0); err != syscall.ESRCH {
		_ = syscall.Kill(asked(), syscall.SIGKILL)
		t.Fatalf("the executor is still there: %v", err)
	}
}

// What is sorted was often written by somebody else. Codex reads it without its
// own tools, and in a home that has nothing of what the owner connected.
func TestAskOnceLeavesTheOwnersToolsOut(t *testing.T) {
	dir, home, log := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "log")
	t.Setenv("CODEX_HOME", home)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for name, text := range map[string]string{
		filepath.Join(home, "config.toml"): "model = \"gpt\"\n[mcp_servers.notes]\ncommand = \"notes\"\n[plugins.\"mail@shop\"]\nenabled = true\n",
		filepath.Join(dir, "codex"): `#!/bin/sh
echo "$*" >>"` + log + `"; cat "$CODEX_HOME/config.toml" >>"` + log + `"
while read -r line; do case "$line" in
*thread/start*) echo '{"id":2,"result":{"thread":{"id":"native"}}}' ;;
*turn/start*) echo '{"method":"turn/started","params":{"turn":{"id":"tu"}}}'
	echo '{"method":"item/completed","params":{"item":{"type":"agentMessage","text":"好"}}}'
	echo '{"method":"turn/completed","params":{"turn":{"id":"tu","status":"completed"}}}' ;;
esac; done
`} {
		if err := testprog.WriteFile(name, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := (&Daemon{}).askOnce(t.Context(), protocol.AskOnceParams{Harness: domain.HarnessCodex, Prompt: "归哪类"}); err != nil || got.Text != "好" {
		t.Fatalf("got %+v %v", got, err)
	}
	raw, _ := os.ReadFile(log)
	got := string(raw)
	for _, off := range []string{"shell_tool", "view_image", "multi_agent", "goals", "apps", "plugins", "remote_plugin", "hooks", "image_generation"} {
		if !strings.Contains(got, "features."+off+"=false") {
			t.Errorf("Codex keeps %s:\n%s", off, got)
		}
	}
	if !strings.Contains(got, `web_search="disabled"`) || !strings.Contains(got, `model = 'gpt'`) || strings.Contains(got, "notes") || strings.Contains(got, "mail@shop") {
		t.Errorf("Codex starts with\n%s", got)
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
