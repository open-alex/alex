package node

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/mcpshim"
	"github.com/open-alex/alex/internal/protocol"
)

type fakeClock struct {
	now time.Time
}

func (f *fakeClock) Now() time.Time { return f.now }

func TestBuildCleanEnvZeroSecretExposure(t *testing.T) {
	base := []string{
		"HOME=/Users/example",
		"PATH=/usr/bin:/bin",
		"ANTHROPIC_API_KEY=sk-ant-ok",
		"OPENAI_API_KEY=sk-oai-ok",
		"ALEX_HUB_TOKEN=secret_hub_tok",
		"VAULT_MASTER_KEY=secret_vault",
		"GITHUB_TOKEN=ghp_secret",
		"FEISHU_APP_SECRET=fs_secret",
	}
	clean := BuildCleanEnv(base, map[string]string{"ALEX_NODE_SECRET": "nope", "TERM": "xterm-256color"})
	joined := strings.Join(clean, "\n")
	for _, banned := range []string{"ALEX_HUB_TOKEN", "VAULT_MASTER_KEY", "GITHUB_TOKEN", "FEISHU_APP_SECRET", "ALEX_NODE_SECRET"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("forbidden secret %q leaked into clean env:\n%s", banned, joined)
		}
	}
	for _, wanted := range []string{"HOME=/Users/example", "ANTHROPIC_API_KEY=sk-ant-ok", "OPENAI_API_KEY=sk-oai-ok", "TERM=xterm-256color"} {
		if !strings.Contains(joined, wanted) {
			t.Fatalf("expected %q preserved in clean env:\n%s", wanted, joined)
		}
	}
}

// What the owner has set for his own tools holds for an executor as well. Tokens do
// not, and nothing there waits for a password.
func TestExecutorsBuildWhereTheOwnerDoes(t *testing.T) {
	kept := []string{"TZ=Asia/Taipei", "GOPATH=/g", "GOMODCACHE=/g/mod", "GOCACHE=/g/build", "CARGO_HOME=/c", "RUSTUP_HOME=/r", "npm_config_cache=/n", "PIP_CACHE_DIR=/p", "UV_CACHE_DIR=/u"}
	left := []string{"CARGO_REGISTRY_TOKEN=x", "NPM_TOKEN=x", "npm_config__authToken=x", "GITLAB_TOKEN=x", "GH_TOKEN=x", "AWS_ACCESS_KEY_ID=x", "SSH_AUTH_SOCK=/s", "KUBECONFIG=/k", "GIT_ASKPASS=/a"}
	for _, hub := range []string{"", "ws://127.0.0.1:19761/ws/node"} {
		d := &Daemon{cfg: DaemonConfig{HubWSURL: hub}}
		env := d.executorEnv(slices.Concat(kept, left, []string{"GIT_TERMINAL_PROMPT=1", "NO_COLOR="}))
		for _, want := range append(slices.Clone(kept), "GIT_TERMINAL_PROMPT=0", "NO_COLOR=1") {
			if !slices.Contains(env, want) {
				t.Errorf("%s is missing: %v", want, env)
			}
		}
		for _, not := range append(slices.Clone(left), "GIT_TERMINAL_PROMPT=1", "NO_COLOR=") {
			if slices.Contains(env, not) {
				t.Errorf("%s got through", not)
			}
		}
	}
}

// An executor that runs the alex command by itself once wrote a schedule into the
// owner's Hub, though its work came from another one on the same machine.
func TestExecutorsReachTheHubTheirWorkCameFrom(t *testing.T) {
	for hub, want := range map[string]string{
		"ws://127.0.0.1:19761/ws/node":           "ALEX_HUB=http://127.0.0.1:19761",
		"wss://alex.example.org/ws/node":         "ALEX_HUB=https://alex.example.org",
		"wss://someone:secret@alex.example.org/": "ALEX_HUB=https://alex.example.org",
		"":                                       "",
	} {
		d := &Daemon{cfg: DaemonConfig{HubWSURL: hub}}
		var got []string
		for _, kv := range d.executorEnv([]string{"HOME=/Users/example", "ALEX_HUB=http://127.0.0.1:9740", "ALEX_HOME=/Users/example/.alex", "ALEX_HUB_TOKEN=x"}) {
			if strings.HasPrefix(kv, "ALEX_") {
				got = append(got, kv)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: got %q, want %q", hub, got, want)
		}
	}
}

func TestSafeGitWorktreeAndNoHooks(t *testing.T) {
	args := SafeGitArgs("status")
	if len(args) < 5 || args[0] != "-c" || args[1] != "core.hooksPath=/dev/null" || args[2] != "-c" || args[3] != "core.fsmonitor=false" {
		t.Fatalf("SafeGitArgs missing required hook/fsmonitor protections: %v", args)
	}

	ctx := context.Background()
	repo := t.TempDir()
	for _, c := range [][]string{
		{"init"},
		{"config", "user.email", "test@alex.local"},
		{"config", "user.name", "Alex"},
	} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, c...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", c, err, string(out))
		}
	}
	_ = os.WriteFile(filepath.Join(repo, "README.md"), []byte("hello\n"), 0o644)
	for _, c := range [][]string{{"add", "."}, {"commit", "-m", "init"}} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, c...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", c, err, string(out))
		}
	}

	root, ok := ProbeGitRoot(ctx, repo)
	if !ok || root == "" {
		t.Fatalf("expected ProbeGitRoot ok, got root=%q ok=%v", root, ok)
	}
	wt := filepath.Join(t.TempDir(), "wt-ses-1")
	if err := CreateWorktree(ctx, root, wt); err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt, "README.md")); err != nil {
		t.Fatalf("worktree missing README.md: %v", err)
	}
	_ = RemoveWorktree(ctx, root, wt)
}

func TestJournalDedupAndUnackedReplayOrder(t *testing.T) {
	ctx := context.Background()
	j, err := OpenJournal(ctx, filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()

	dup1, err := j.TryRecordInboundCommand(ctx, "cmd_1", "ses_1", "hub.dispatch_command")
	if err != nil || dup1 {
		t.Fatalf("first insert should not be dup: dup=%v err=%v", dup1, err)
	}
	dup2, err := j.TryRecordInboundCommand(ctx, "cmd_1", "ses_1", "hub.dispatch_command")
	if err != nil || !dup2 {
		t.Fatalf("second insert must be dup: dup=%v err=%v", dup2, err)
	}

	s1, _ := j.AppendOutboundEvent(ctx, "ses_1", "session.started", `{}`)
	s2, _ := j.AppendOutboundEvent(ctx, "ses_1", "assistant.message", `{"text":"hi"}`)
	s3, _ := j.AppendOutboundEvent(ctx, "ses_1", "session.completed", `{}`)
	if s1 >= s2 || s2 >= s3 {
		t.Fatalf("sequences not strictly increasing: %d %d %d", s1, s2, s3)
	}
	if err := j.MarkHubAcked(ctx, s1); err != nil {
		t.Fatal(err)
	}
	unacked, err := j.ListUnackedEvents(ctx, s1)
	if err != nil || len(unacked) != 2 || unacked[0].Seq != s2 || unacked[1].Seq != s3 {
		t.Fatalf("unexpected unacked replay slice: %+v err=%v", unacked, err)
	}
}

func TestWatchdogPausesOnWaitingApprovalAndPausedQuota(t *testing.T) {
	clk := &fakeClock{now: time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)}
	wd := NewWatchdog(clk)
	wd.Track("ses_wait", 10*time.Second)
	wd.Track("ses_quota", 10*time.Second)
	wd.Track("ses_hung", 10*time.Second)

	wd.SetStatus("ses_wait", domain.SessionWaitingApproval)
	wd.SetStatus("ses_quota", domain.SessionPausedQuota)

	clk.now = clk.now.Add(60 * time.Second)
	expired := wd.PollExpired()
	if len(expired) != 1 || expired[0] != "ses_hung" {
		t.Fatalf("expected only ses_hung expired (paused sessions must NOT be killed), got %v", expired)
	}
}

func TestUDSAndMCPShimProtocolHandshakeAndProxy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sock, err := ShortSocketPath("test-shim-" + t.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(sock) >= 104 {
		t.Fatalf("UDS socket path too long for macOS: %d (%s)", len(sock), sock)
	}

	srv, err := StartUDSServer(ctx, sock, func(_ context.Context, req protocol.MCPProxyRequest) protocol.MCPProxyResponse {
		if req.ToolName == "alex_ping" {
			return protocol.MCPProxyResponse{Allowed: true, Result: []byte(`{"pong":"OK"}`)}
		}
		return protocol.MCPProxyResponse{Allowed: false, Reason: "denied in test"}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":0,"method":"server/discover","params":{}}`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"alex_ping","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"alex_secret_use","arguments":{"name":"x"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := mcpshim.ServeStdio(ctx, strings.NewReader(in), &out, srv.Path(), "ses_test", false, false); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	res := out.String()
	lines := strings.Split(strings.TrimSpace(res), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 JSON-RPC responses (notification ignored), got %d:\n%s", len(lines), res)
	}
	if !strings.Contains(lines[2], "alex_mission_revise") || !strings.Contains(lines[3], "OK") {
		t.Fatalf("unexpected tools/list or tools/call output:\n%s", res)
	}
	// Claude goes by this in its plan mode.
	var list struct {
		Result struct {
			Tools []struct {
				Name        string
				Annotations struct{ ReadOnlyHint bool }
			}
		}
	}
	if err := json.Unmarshal([]byte(lines[2]), &list); err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Result.Tools {
		asks := tool.Name == "alex_owner_request" || tool.Name == protocol.ChoiceTool // and changes nothing by that
		if tool.Annotations.ReadOnlyHint != (protocol.DefaultToolPolicies()[tool.Name].Tier == protocol.TierRead || asks) {
			t.Errorf("%s: only reads %v", tool.Name, tool.Annotations.ReadOnlyHint)
		}
	}
	if !strings.Contains(lines[4], `\"error\":\"ALEX_POLICY_DENIED\"`) || !strings.Contains(lines[4], `\"reason\":\"denied in test\"`) {
		t.Fatalf("expected structured JSON ALEX_POLICY_DENIED denial, got:\n%s", lines[4])
	}
}

func TestBoundNodeFieldAndReconnectBackoff(t *testing.T) {
	short := "hello"
	if got := boundNodeField(short, 16); got != short {
		t.Fatalf("expected unchanged short string, got %q", got)
	}
	// Multi-byte UTF-8 clipping must stay valid and bounded.
	cn := strings.Repeat("中", 20)
	clipped := boundNodeField(cn, 10)
	if !strings.HasSuffix(clipped, "\n...[clipped]") {
		t.Fatalf("expected clipped suffix, got %q", clipped)
	}
	prefix := strings.TrimSuffix(clipped, "\n...[clipped]")
	if len(prefix) > 10 || len(prefix)%3 != 0 {
		t.Fatalf("expected rune-aligned prefix <= 10 bytes, got len=%d %q", len(prefix), prefix)
	}

	if got := nextReconnectBackoff(0); got != defaultReconnectDelay {
		t.Fatalf("want %s, got %s", defaultReconnectDelay, got)
	}
	if got := nextReconnectBackoff(defaultReconnectDelay); got != 2*defaultReconnectDelay {
		t.Fatalf("want %s, got %s", 2*defaultReconnectDelay, got)
	}
	if got := nextReconnectBackoff(4 * time.Second); got != maxReconnectDelay {
		t.Fatalf("want capped %s, got %s", maxReconnectDelay, got)
	}
}
