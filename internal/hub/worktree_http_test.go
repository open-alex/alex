package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/testprog"
)

func TestEnrichNodePreservesNeedsAuthAndDegraded(t *testing.T) {
	h := newTestHub(t)
	n := domain.Node{
		ID:   "nod_auth",
		Name: "mbp",
		Harnesses: []domain.NodeHarness{
			{Harness: domain.HarnessAgy, Status: "needs_auth"},
			{Harness: domain.HarnessPi, Status: "degraded"},
			{Harness: domain.HarnessCodex, Status: "ready"},
		},
	}
	h.enrichNode(t.Context(), &n)
	if n.Harnesses[0].Health == nil || n.Harnesses[0].Health.State != domain.HealthNeedsAuth {
		t.Fatalf("expected agy HealthNeedsAuth preserved, got %+v", n.Harnesses[0].Health)
	}
	if n.Harnesses[1].Health == nil || n.Harnesses[1].Health.State != domain.HealthDegraded {
		t.Fatalf("expected pi HealthDegraded preserved, got %+v", n.Harnesses[1].Health)
	}
	if n.Harnesses[2].Health == nil || n.Harnesses[2].Health.State != domain.HealthHealthy {
		t.Fatalf("expected codex HealthHealthy, got %+v", n.Harnesses[2].Health)
	}

	// Simulate sign-in refresh turning Status -> "ready".
	n.Harnesses[0].Status = "ready"
	h.enrichNode(t.Context(), &n)
	if n.Harnesses[0].Health.State != domain.HealthHealthy {
		t.Fatalf("expected agy HealthHealthy after ready transition, got %+v", n.Harnesses[0].Health)
	}
}

func TestWorktreeAndUndoHTTPContract(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()

	repo := t.TempDir()
	runGit := func(dir string, args ...string) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, string(out))
		}
	}
	runGit(repo, "init")
	runGit(repo, "config", "user.email", "test@alex.local")
	runGit(repo, "config", "user.name", "Alex")
	_ = os.WriteFile(filepath.Join(repo, "f.txt"), []byte("base\n"), 0o644)
	runGit(repo, "add", ".")
	runGit(repo, "commit", "-m", "init")

	nodeDir := filepath.Join(h.cfg.HomeDir, "nodes", "local")
	wtPath := filepath.Join(nodeDir, "worktrees", "ses_wthttp")
	if err := node.CreateWorktree(ctx, repo, wtPath); err != nil {
		t.Fatal(err)
	}
	j, err := node.OpenJournal(ctx, filepath.Join(nodeDir, "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	_ = j.RecordWorktree(ctx, wtPath, repo, "ses_wthttp")
	_ = j.Close()

	// Create snapshot ref 1 before edits, then make a commit in the worktree.
	if _, _, err := node.SnapshotTurnRef(ctx, wtPath, "ses_wthttp", 1); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wtPath, "f.txt"), []byte("base\ncommitted\n"), 0o644)
	runGit(wtPath, "add", "f.txt")
	runGit(wtPath, "commit", "-m", "wt change")

	if err := h.store.UpsertNode(ctx, domain.Node{
		ID:     "nod_local",
		Name:   "local",
		Labels: map[string]string{"local": "true"},
		Status: domain.NodeOnline,
	}); err != nil {
		t.Fatal(err)
	}
	sess, err := h.store.CreateSession(ctx, domain.Session{
		ID:           "ses_wthttp",
		ThreadID:     "thr_wthttp",
		NodeID:       "nod_local",
		Harness:      domain.HarnessCodex,
		CWD:          repo,
		WorktreePath: wtPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	RecordToolRun(sess.ID, ToolRunSummary{ID: "tr1", Tool: "read", Path: "f.txt", Status: "ok", DurationMS: 12})

	// The conversation waits for this. It says where the work is without looking
	// at what changed there, which only the next request does.
	bin, ran := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := testprog.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"$@\" >> '"+ran+"'\nexec '"+git+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	extras := h.BuildThreadExtras(ctx, sess)
	if len(extras.ToolRuns) != 1 || extras.Worktree == nil || !strings.HasPrefix(extras.Worktree.Branch, "detached@") || len(extras.UndoRefs) != 1 {
		t.Fatalf("unexpected BuildThreadExtras: %+v", extras)
	}
	if log, _ := os.ReadFile(ran); regexp.MustCompile(` (diff|add|ls-files|status|write-tree|rev-list)\b`).Match(log) {
		t.Errorf("the conversation waited for\n%s", log)
	}

	// GET worktree/diff returns committed diff even when working tree is clean!
	dReq := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/ses_wthttp/worktree/diff", nil)
	dRec := httptest.NewRecorder()
	h.Handler() // ensure mux unused directly
	h.HandleSessionWorktreeDiff(dRec, dReq, sess.ID)
	if dRec.Code != http.StatusOK || !strings.Contains(dRec.Body.String(), "+committed") || !strings.Contains(dRec.Body.String(), `"ahead_count":1`) {
		t.Fatalf("unexpected worktree diff response: %d %s", dRec.Code, dRec.Body.String())
	}

	// POST undo restores clean tree to turn 1 ref.
	uReq := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/ses_wthttp/undo", bytes.NewReader([]byte(`{}`)))
	uRec := httptest.NewRecorder()
	h.HandleSessionUndo(uRec, uReq, sess.ID)
	if uRec.Code != http.StatusOK {
		t.Fatalf("undo failed: %d %s", uRec.Code, uRec.Body.String())
	}
	var uResp map[string]any
	_ = json.Unmarshal(uRec.Body.Bytes(), &uResp)
	if uResp["restored_ref"] != "refs/alex/turns/ses_wthttp/1" {
		t.Fatalf("unexpected undo resp: %+v", uResp)
	}

	// Clean dirty worktree without force -> 409; with force -> 200.
	cReq := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/ses_wthttp/worktree/clean", bytes.NewReader([]byte(`{}`)))
	cRec := httptest.NewRecorder()
	h.HandleSessionWorktreeClean(cRec, cReq, sess.ID)
	if cRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 cleaning dirty worktree, got %d %s", cRec.Code, cRec.Body.String())
	}
	cfReq := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/ses_wthttp/worktree/clean", bytes.NewReader([]byte(`{"force":true}`)))
	cfRec := httptest.NewRecorder()
	h.HandleSessionWorktreeClean(cfRec, cfReq, sess.ID)
	if cfRec.Code != http.StatusOK {
		t.Fatalf("expected 200 cleaning with force, got %d %s", cfRec.Code, cfRec.Body.String())
	}
}
