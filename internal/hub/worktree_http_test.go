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
	"slices"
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

func TestWorktreeHTTPContract(t *testing.T) {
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

	// Make a commit in the worktree.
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

	// The conversation waits for this, so no Git runs. What is in its copy is
	// what the next request asks for.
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
	if len(extras.ToolRuns) != 1 {
		t.Fatalf("unexpected BuildThreadExtras: %+v", extras)
	}
	if log, _ := os.ReadFile(ran); len(log) > 0 {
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

	_ = os.WriteFile(filepath.Join(wtPath, "f.txt"), []byte("base\nnot committed\n"), 0o644)
	// Clean dirty worktree without force -> 409; with force -> 200.
	cReq := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/ses_wthttp/worktree/clean", bytes.NewReader([]byte(`{}`)))
	cRec := httptest.NewRecorder()
	h.HandleSessionWorktreeClean(cRec, cReq, sess.ID)
	if cRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 cleaning dirty worktree, got %d %s", cRec.Code, cRec.Body.String())
	}
	force := func(agreed string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"force": true, "agreed": agreed})
		rec := httptest.NewRecorder()
		h.HandleSessionWorktreeClean(rec, httptest.NewRequest(http.MethodPost, "/api/v1/sessions/ses_wthttp/worktree/clean", bytes.NewReader(body)), sess.ID)
		return rec
	}
	// Even so only what is on the page goes.
	if rec := force(""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "还没放回的改动：f.txt；1 个提交还没有合并") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	lRec := httptest.NewRecorder()
	h.HandleSessionWorktreeDiff(lRec, dReq, sess.ID)
	var shown struct {
		Losses []string `json:"losses"`
		Key    string   `json:"losses_key"`
	}
	if err := json.Unmarshal(lRec.Body.Bytes(), &shown); err != nil || !slices.Equal(shown.Losses, []string{"还没放回的改动：f.txt", "1 个提交还没有合并"}) {
		t.Fatalf("%s %v", lRec.Body, err)
	}
	if rec := force(shown.Key); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 cleaning with force, got %d %s", rec.Code, rec.Body)
	}

	// Where files go through a filter all is left to the owner. He is told why and where.
	runGit(repo, "config", "filter.strip.clean", "sed /^out:/d")
	_ = os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.ipynb filter=strip\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "a.ipynb"), []byte("code\n"), 0o644)
	runGit(repo, "add", ".")
	runGit(repo, "commit", "-m", "notebook")
	if err := node.CreateWorktree(ctx, repo, wtPath); err != nil {
		t.Fatal(err)
	}
	if j, err = node.OpenJournal(ctx, filepath.Join(nodeDir, "journal.db")); err != nil {
		t.Fatal(err)
	}
	_ = j.RecordWorktree(ctx, wtPath, repo, "ses_wthttp")
	_ = j.Close()
	_ = os.WriteFile(filepath.Join(wtPath, "a.ipynb"), []byte("code\nmore\nout: 1\n"), 0o644)
	mRec := httptest.NewRecorder()
	h.HandleSessionWorktreeMerge(mRec, httptest.NewRequest(http.MethodPost, "/api/v1/sessions/ses_wthttp/worktree/merge", strings.NewReader(`{}`)), sess.ID)
	if mRec.Code != http.StatusConflict || !strings.Contains(mRec.Body.String(), "这个仓库存取文件时会改写内容（Git LFS 或别的过滤器），副本里的改动放不回去。请到副本 "+wtPath+" 里看") {
		t.Fatalf("%d %s", mRec.Code, mRec.Body)
	}
	for dir, want := range map[string]string{repo: "code\n", wtPath: "code\nmore\nout: 1\n"} {
		if got, _ := os.ReadFile(filepath.Join(dir, "a.ipynb")); string(got) != want {
			t.Fatalf("%s has %q", dir, got)
		}
	}
}

func TestWindowToolsFallbackDoesNotRestoreHiddenRuns(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	sess := domain.Session{ID: domain.SessionID(domain.NewID("ses")), ThreadID: "thread"}
	RecordToolRun(sess.ID, ToolRunSummary{ID: "legacy", Tool: "read", Status: "ok"})
	RecordToolRun(sess.ID, ToolRunSummary{ID: "unrelated", Tool: "read", MessageID: "other"})
	t.Cleanup(func() { toolRunsMu.Lock(); delete(toolRunsBy, sess.ID); toolRunsMu.Unlock() })
	if got := h.BuildThreadExtras(ctx, sess).ToolRuns; len(got) != 1 || got[0].ID != "legacy" {
		t.Fatalf("legacy runs: %+v", got)
	}
	m, err := h.store.AppendMessage(ctx, domain.Message{ThreadID: sess.ThreadID, SessionID: sess.ID, SenderType: "assistant", Recalled: true, Content: "已撤回"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.UpsertToolRun(ctx, domain.ToolRun{ID: "hidden", SessionID: sess.ID, ThreadID: sess.ThreadID, MessageID: m.ID, Tool: "read"}); err != nil {
		t.Fatal(err)
	}
	if got := h.BuildThreadExtras(ctx, sess).ToolRuns; len(got) != 0 {
		t.Fatalf("fallback restored hidden steps: %+v", got)
	}
}
