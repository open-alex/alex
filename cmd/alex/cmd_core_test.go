package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/testprog"
	"github.com/open-alex/alex/internal/version"
)

func TestBuildAdaptersAndHarnessesUsesResolvedFullPaths(t *testing.T) {
	ctx := context.Background()
	resolved := map[string]string{
		"claude": "/opt/homebrew/bin/claude",
		"codex":  "/usr/local/bin/codex",
		"agy":    "/Users/test/.local/bin/agy",
	}
	var mu sync.Mutex // the three are probed at once
	probed := make(map[domain.HarnessKind]string)
	adapters, nhs := buildAdaptersAndHarnessesWithResolver(
		ctx,
		[]string{"cc", "codex", "agy"},
		"/bin/alex-shim",
		func(name string) string { return resolved[name] },
		func(_ context.Context, kind domain.HarnessKind, binPath string) domain.HarnessCatalog {
			mu.Lock()
			defer mu.Unlock()
			probed[kind] = binPath
			return domain.HarnessCatalog{SupportedEfforts: []string{"low", "high"}, Source: "test"}
		},
	)
	if len(nhs) != 3 {
		t.Fatalf("expected 3 harnesses, got %d", len(nhs))
	}
	if probed[domain.HarnessCC] != resolved["claude"] {
		t.Fatalf("cc probe got %q, want %q", probed[domain.HarnessCC], resolved["claude"])
	}
	if probed[domain.HarnessCodex] != resolved["codex"] {
		t.Fatalf("codex probe got %q, want %q", probed[domain.HarnessCodex], resolved["codex"])
	}
	if probed[domain.HarnessAgy] != resolved["agy"] {
		t.Fatalf("agy probe got %q, want %q", probed[domain.HarnessAgy], resolved["agy"])
	}
	ccAd, ok := adapters[domain.HarnessCC].(*adapter.ClaudeAdapter)
	if !ok || ccAd.BinaryPath != resolved["claude"] {
		t.Fatalf("ClaudeAdapter BinaryPath mismatch: %+v", adapters[domain.HarnessCC])
	}
	cxAd, ok := adapters[domain.HarnessCodex].(*adapter.CodexAdapter)
	if !ok || cxAd.BinaryPath != resolved["codex"] {
		t.Fatalf("CodexAdapter BinaryPath mismatch: %+v", adapters[domain.HarnessCodex])
	}
	agyAd, ok := adapters[domain.HarnessAgy].(*adapter.AgyAdapter)
	if !ok || agyAd.BinaryPath != resolved["agy"] {
		t.Fatalf("AgyAdapter BinaryPath mismatch: %+v", adapters[domain.HarnessAgy])
	}
}

// The device program starts with whatever is installed, and may not wait for each in turn.
func TestHangingExecutorsAreFoundAtTheStart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cli := filepath.Join(t.TempDir(), "cli")
	if err := testprog.WriteFile(cli, []byte("#!/bin/sh\nsleep 300\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_, found := buildAdaptersAndHarnessesWithResolver(t.Context(), []string{"cc", "codex", "agy", "fake"}, "", func(string) string { return cli }, adapter.ProbeHarnessCatalog)
	if took := time.Since(began); took > adapter.StartLimit+4*time.Second {
		t.Fatalf("the device came up after %s", took)
	}
	for _, h := range found {
		if want := map[bool]string{true: "ready", false: adapter.Stuck}[h.Harness == domain.HarnessFake]; h.Status != want {
			t.Errorf("%s is %q, want %q", h.Harness, h.Status, want)
		}
	}
}

func TestClassifyHarnessStatusFixesFalseGreen(t *testing.T) {
	stAuth, hAuth := classifyHarnessStatus(domain.HarnessCatalog{Source: "agy_needs_auth"})
	if stAuth != "needs_auth" || hAuth == nil || hAuth.State != domain.HealthNeedsAuth {
		t.Fatalf("expected needs_auth, got status=%q health=%+v", stAuth, hAuth)
	}
	stDeg, hDeg := classifyHarnessStatus(domain.HarnessCatalog{Source: "agy_fallback", Models: nil})
	if stDeg != "degraded" || hDeg == nil || hDeg.State != domain.HealthDegraded {
		t.Fatalf("expected degraded for 0-model fallback, got status=%q health=%+v", stDeg, hDeg)
	}
	stOK, hOK := classifyHarnessStatus(domain.HarnessCatalog{
		Source: "codex_model_list",
		Models: []domain.ModelOption{{ID: "m1", Label: "M1"}},
	})
	if stOK != "ready" || hOK == nil || hOK.State != domain.HealthHealthy {
		t.Fatalf("expected ready/healthy, got status=%q health=%+v", stOK, hOK)
	}
}

func TestDoctorChecksHealthyMismatchAndUnreachable(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "alex.db"), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "recovery.key"), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/status" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": map[string]any{
				"version":          version.Version,
				"protocol_version": version.ProtocolVersion,
			},
		})
	}))
	defer okSrv.Close()

	deps := doctorDeps{
		findBinary: func(bin string) string {
			switch bin {
			case "git":
				return "/usr/bin/git"
			case "codex":
				return "/usr/local/bin/codex"
			case "claude":
				return "/opt/homebrew/bin/claude"
			case "agy":
				return "/Users/test/.local/bin/agy"
			default:
				return ""
			}
		},
		httpClient: okSrv.Client(),
		udsPathFn:  func(string) (string, error) { return "/tmp/alex-501/deadbeef.sock", nil },
	}

	rep := runDoctorChecks(ctx, appConfig{Home: home, HubURL: okSrv.URL}, deps)
	if !rep.OK || !rep.HubReachable || !rep.ProtocolMatched {
		t.Fatalf("expected healthy doctor report, got %+v", rep)
	}
	if len(rep.InstalledCLIs) != 3 || !rep.InstalledCLIs[0].Found || !rep.InstalledCLIs[1].Found || !rep.InstalledCLIs[2].Found {
		t.Fatalf("expected all 3 CLIs found, got %+v", rep.InstalledCLIs)
	}

	// Protocol mismatch must fail.
	mismatchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": map[string]any{
				"version":          "9.9.9",
				"protocol_version": version.ProtocolVersion + 5,
			},
		})
	}))
	defer mismatchSrv.Close()
	repMismatch := runDoctorChecks(ctx, appConfig{Home: home, HubURL: mismatchSrv.URL}, deps)
	if repMismatch.OK || repMismatch.ProtocolMatched || !repMismatch.HubReachable {
		t.Fatalf("expected protocol mismatch failure, got %+v", repMismatch)
	}
	foundProtoFail := false
	for _, c := range repMismatch.Checks {
		if c.Name == "protocol_version" && c.Status == "fail" {
			foundProtoFail = true
		}
	}
	if !foundProtoFail {
		t.Fatalf("missing protocol_version fail check: %+v", repMismatch.Checks)
	}

	// Unreachable Hub must fail.
	mismatchSrv.Close()
	repDown := runDoctorChecks(ctx, appConfig{Home: home, HubURL: mismatchSrv.URL}, deps)
	if repDown.OK || repDown.HubReachable {
		t.Fatalf("expected unreachable failure, got %+v", repDown)
	}

	// Loose recovery key permissions must warn (not fail).
	_ = os.Chmod(filepath.Join(home, "recovery.key"), 0o644)
	repPerm := runDoctorChecks(ctx, appConfig{Home: home, HubURL: okSrv.URL}, deps)
	if !repPerm.OK {
		t.Fatalf("expected warning (not fail) on loose key perms, got %+v", repPerm)
	}
	foundWarn := false
	for _, c := range repPerm.Checks {
		if c.Name == "recovery_key" && c.Status == "warn" {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected recovery_key warn check, got %+v", repPerm.Checks)
	}
}

func TestWorktreeCLILifecycle(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	nodeDir := filepath.Join(home, "nodes", "local")
	j, err := node.OpenJournal(ctx, filepath.Join(nodeDir, "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = j.Close() }()

	repo := t.TempDir()
	for _, args := range [][]string{
		{"init"},
		{"config", "user.email", "test@alex.local"},
		{"config", "user.name", "Alex"},
	} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, string(out))
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("line1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-m", "init"}} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, string(out))
		}
	}

	wt := filepath.Join(nodeDir, "worktrees", "ses_wt1")
	if err := node.CreateWorktree(ctx, repo, wt); err != nil {
		t.Fatal(err)
	}
	if err := j.RecordWorktree(ctx, wt, repo, "ses_wt1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "a.txt"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := appConfig{Home: home, JSONOut: true}
	if err := runWorktreeCmd(ctx, cfg, []string{"ls"}); err != nil {
		t.Fatalf("worktree ls: %v", err)
	}
	if err := runWorktreeCmd(ctx, cfg, []string{"diff", "ses_wt1"}); err != nil {
		t.Fatalf("worktree diff: %v", err)
	}
	// Not while a turn writes there, not even by force.
	note := func(query string, args ...any) {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(nodeDir, "journal.db"))
		if err == nil {
			_, err = db.ExecContext(ctx, query, args...)
			_ = db.Close()
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	const mark = `INSERT INTO turn_changes(session_id,root,running) VALUES('ses_wt1','',?) ON CONFLICT DO UPDATE SET running=excluded.running`
	note(mark, "abc")
	for _, args := range [][]string{{"merge", "ses_wt1"}, {"clean", "--force", "ses_wt1"}} {
		if err := runWorktreeCmd(ctx, cfg, args); err == nil || !strings.Contains(err.Error(), "这条对话还在做") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	note(mark, "")
	// Nor into the repository, while another conversation is at work there.
	note(`INSERT INTO turn_places(session_id,dir,pid) VALUES('ses_other',?,?)`, repo, os.Getpid())
	if err := runWorktreeCmd(ctx, cfg, []string{"merge", "--keep", "ses_wt1"}); err == nil || !strings.Contains(err.Error(), "你的目录里还有另一条对话没做完") {
		t.Fatalf("merge into a busy repository: %v", err)
	}
	note(`DELETE FROM turn_places`)
	if err := runWorktreeCmd(ctx, cfg, []string{"merge", "--keep", "ses_wt1"}); err != nil {
		t.Fatalf("worktree merge --keep: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(repo, "a.txt"))
	if err != nil || !strings.Contains(string(got), "line2") {
		t.Fatalf("expected merged content in repo a.txt, got %q err=%v", string(got), err)
	}
	if err := runWorktreeCmd(ctx, cfg, []string{"clean", "--force", "ses_wt1"}); err != nil {
		t.Fatalf("worktree clean: %v", err)
	}
	list, err := collectWorktrees(ctx, home, "")
	if err != nil || len(list) != 0 {
		t.Fatalf("expected 0 worktrees after clean, got %+v err=%v", list, err)
	}

	// What goes from the repository is agreed to first, the way it says itself.
	wt = filepath.Join(nodeDir, "worktrees", "ses_wt2")
	if err := errors.Join(node.CreateWorktree(ctx, repo, wt), j.RecordWorktree(ctx, wt, repo, "ses_wt2"), os.WriteFile(filepath.Join(repo, "a.txt"), []byte("line1\n"), 0o600), os.Remove(filepath.Join(wt, "a.txt"))); err != nil {
		t.Fatal(err)
	}
	if err := runWorktreeCmd(ctx, cfg, []string{"merge", "ses_wt2"}); err == nil || !strings.Contains(err.Error(), "会从你的目录里删掉 a.txt") {
		t.Fatalf("merge that removes a file: %v", err)
	}
	stdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, cfg.JSONOut = writer, false
	err = runWorktreeCmd(ctx, cfg, []string{"diff", "ses_wt2"})
	os.Stdout = stdout
	_ = writer.Close()
	said, _ := io.ReadAll(reader)
	_, how, found := strings.Cut(string(said), "To agree to that: alex worktree ")
	if err != nil || !found {
		t.Fatalf("worktree diff: %v, says %s", err, said)
	}
	if err := runWorktreeCmd(ctx, cfg, strings.Fields(how)); err != nil {
		t.Fatalf("worktree %s: %v", how, err)
	}
	if _, err := os.Stat(filepath.Join(repo, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a.txt is still there: %v", err)
	}
}

func TestHelpSubcommandsAndKBRebuild(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	cfg := appConfig{Home: home, JSONOut: true}

	if err := runHubCmd(ctx, cfg, []string{"--help"}); err != nil {
		t.Fatalf("hub --help failed: %v", err)
	}
	if err := runWorktreeCmd(ctx, cfg, []string{"--help"}); err != nil {
		t.Fatalf("worktree --help failed: %v", err)
	}
	if err := runWorktreeCmd(ctx, cfg, []string{"-h"}); err != nil {
		t.Fatalf("worktree -h failed: %v", err)
	}

	kDir := filepath.Join(home, "hub", "knowledge")
	if err := os.MkdirAll(kDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kDir, "note.md"), []byte("# Test\n\nhello sag2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runKBCmd(ctx, cfg, []string{"rebuild"}); err != nil {
		t.Fatalf("kb rebuild failed: %v", err)
	}
}

// The Hub keeps what the owner set. This machine only repeats what it knows of
// itself, or a name they took away would be back after the next start.
func TestThisMachineDoesNotRepeatWhatTheOwnerSet(t *testing.T) {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	dir := t.TempDir()
	first, _, err := ensureLocalNodeToken(t.Context(), st, "local", dir)
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.GetNodeByName(t.Context(), "local")
	if err != nil {
		t.Fatal(err)
	}
	n.Labels["alias"] = "小黑"
	if err = st.UpsertNode(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	again, labels, err := ensureLocalNodeToken(t.Context(), st, "local", dir)
	if err != nil || again != first || labels["alias"] != "" || labels["local"] != "true" {
		t.Fatalf("%v %v %v", again == first, labels, err)
	}
	// A lost token is replaced without losing the name.
	if err = os.Remove(filepath.Join(dir, "token")); err != nil {
		t.Fatal(err)
	}
	if _, labels, err = ensureLocalNodeToken(t.Context(), st, "local", dir); err != nil || labels["alias"] != "" {
		t.Fatal(labels, err)
	}
	if n, err = st.GetNodeByName(t.Context(), "local"); err != nil || n.Labels["alias"] != "小黑" || readLine(dir, "node_id") != string(n.ID) {
		t.Fatal(n.ID, n.Labels, err)
	}
}
