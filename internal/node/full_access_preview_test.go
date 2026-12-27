package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// The read-only exception belongs to the native turn recorded by the device.
// Opening a new repository for browsing never applies it to older sessions.
func TestFullAccessPreviewNeedsTheRecordedTurnAndCurrentRoots(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	r, _ := newChangesRig(t)
	r.turn("echo before > old.txt")
	allow := func(device, dir string) {
		t.Helper()
		raw, err := json.Marshal([]string{dir})
		if err != nil {
			t.Fatal(err)
		}
		put(t, device, "project-roots.json", string(raw))
	}
	allow(r.d.cfg.NodeDir, r.repo)
	grant := testGrants(t)["full"]
	// This is a different daemon looking at the same journal after a restart.
	d := &Daemon{cfg: DaemonConfig{NodeDir: r.d.cfg.NodeDir}, journal: r.d.journal, grant: grant}
	if _, err := d.turnChanges(t.Context(), "ses", protocol.AllTurns); err == nil {
		t.Fatal("retroactive access to an old session")
	}
	w := protocol.DispatchCommandParams{Harness: domain.HarnessCC, By: protocol.ByOwner, PermissionMode: domain.PermBypass}
	if !grant.FullAccess || d.limits(w) != nil {
		t.Fatal("bad fixture")
	}
	for _, mode := range []domain.PermissionMode{domain.PermDefault, domain.PermAuto, domain.PermPlan} {
		w.By, w.PermissionMode, w.ObserveRepo = protocol.ByTask, mode, grant.Checkout
		if err := d.checkTurnWorkspace(w, r.repo, []string{grant.Work}); err == nil {
			t.Fatalf("managed %s turn ran in another directory", mode)
		}
		if err := d.checkTurnWorkspace(w, grant.Work, []string{r.repo}); err == nil {
			t.Fatalf("managed %s turn widened its file scope", mode)
		}
	}
	marked := func(p *protocol.DispatchCommandParams) { p.PermissionMode = domain.PermBypass; p.By = protocol.ByOwner }
	other, _ := newChangesRig(t, func(d *Daemon) { d.grant = grant })
	other.turn("echo new > new.txt", marked)
	if _, refused := other.ask(); refused == nil {
		t.Fatal("no configured browsing roots")
	}
	roots := filepath.Join(other.d.cfg.NodeDir, "project-roots.json")
	allow(other.d.cfg.NodeDir, other.repo)
	if diff, refused := other.ask(); refused != nil || diff.CanUndo || !strings.Contains(diff.Diff, "new.txt") || !strings.Contains(diff.UndoNote, "只允许查看改动") {
		t.Fatalf("preview: %+v %v", diff, refused)
	}
	if _, refused := other.askUndo(""); refused == "" {
		t.Fatal("a preview granted undo rights")
	}
	if err := os.Remove(roots); err != nil {
		t.Fatal(err)
	}
	if _, refused := other.ask(); refused == nil {
		t.Fatal("still visible after access was withdrawn")
	}
}
