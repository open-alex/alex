package node

import (
	"encoding/json"
	"errors"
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

func TestFullAccessCopyPreview(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	grant := testGrants(t)["full"]
	r, _ := newChangesRig(t, func(d *Daemon) { d.grant = grant })
	put(t, r.d.cfg.NodeDir, "project-roots.json", `["`+r.repo+`"]`)
	bypass := func(p *protocol.DispatchCommandParams) {
		p.By, p.PermissionMode = protocol.ByOwner, domain.PermBypass
	}
	r.turn("true", bypass, func(p *protocol.DispatchCommandParams) { p.SessionID = "direct" })
	if diff, err := r.d.turnChanges(t.Context(), "direct", protocol.AllTurns); err != nil || diff.Diff != "" || len(diff.Files) != 0 || diff.RepoRoot != "" {
		t.Errorf("empty direct turn: %+v %v", diff, err)
	}
	r.turn("true", bypass, auto)
	put(t, r.own(), "new.txt", "from copy\n")
	check := func(sid domain.SessionID) {
		t.Helper()
		diff, err := r.d.readTurnChanges(t.Context(), sid, protocol.AllTurns, r.own())
		if err != nil || !diff.Isolated || !diff.ReadOnly || diff.CanUndo || !strings.Contains(diff.UndoNote, "到这条对话里说一声") || !strings.Contains(diff.Diff, "from copy") {
			t.Errorf("%s preview: %+v %v", sid, diff, err)
		}
	}
	check("ses")
	check("later")
	r.turn("echo changed > changed.txt", bypass, resumed)
	check("ses")
	check("later")

	ctx := t.Context()
	c, err := r.d.journal.changes(ctx, "ses")
	if err != nil || c.after == "" {
		t.Fatalf("missing undo target: %+v %v", c, err)
	}
	for _, method := range []string{protocol.MethodTurnUndo, protocol.MethodPutBack, protocol.MethodDropCopy} {
		q := protocol.TurnUndoRequest{SessionID: "ses", Copy: r.own(), Force: true, Agreed: "*"}
		if method == protocol.MethodTurnUndo {
			q.Turn = c.after
		}
		msg := r.reply(r.send(method, q))
		if msg.Error == nil || msg.Error.Message != errNotOpened.Error() {
			t.Errorf("%s: got %v, want the ordinary workspace refusal", method, msg.Error)
		}
	}
	if _, err := os.Stat(filepath.Join(r.repo, "changed.txt")); !os.IsNotExist(err) {
		t.Fatalf("original changed: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(r.own(), "changed.txt")); err != nil || string(b) != "changed\n" {
		t.Fatalf("copy changed: %q %v", b, err)
	}
	if owner, err := r.d.journal.has(ctx, r.own()); err != nil || owner != "ses" {
		t.Fatalf("copy reassigned to %q: %v", owner, err)
	}
	denied := func(d *Daemon) {
		t.Helper()
		for _, sid := range []domain.SessionID{"ses", "later"} {
			if _, err := d.readTurnChanges(ctx, sid, protocol.AllTurns, r.own()); !errors.Is(err, errNotOpened) {
				t.Errorf("unexpected access for %s: %v", sid, err)
			}
		}
	}
	restricted := *grant
	restricted.FullAccess = false
	denied(&Daemon{cfg: DaemonConfig{NodeDir: r.d.cfg.NodeDir}, journal: r.d.journal, grant: &restricted})
	put(t, r.d.cfg.NodeDir, "project-roots.json", `["`+grant.Work+`"]`)
	denied(r.d)
}

func TestCopyPreviewRequiresTheHoldersOwnRecord(t *testing.T) {
	r, _ := newChangesRig(t)
	r.turn("true", auto)
	put(t, r.own(), "private.txt", "private\n")
	put(t, r.d.cfg.NodeDir, "project-roots.json", `["`+r.repo+`"]`)
	d := &Daemon{cfg: DaemonConfig{NodeDir: r.d.cfg.NodeDir}, journal: r.d.journal, grant: testGrants(t)["full"]}
	// Even a full-access caller with a matching repository cannot lend its
	// note to a copy made without that permission.
	ctx := t.Context()
	if err := d.journal.began(ctx, "later", r.repo, turnNote{Of: "start", PreviewRepo: r.repo}); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		for _, sid := range []domain.SessionID{"ses", "later"} {
			if _, err := d.readTurnChanges(ctx, sid, protocol.AllTurns, r.own()); !errors.Is(err, errNotOpened) {
				t.Errorf("unexpected preview for %s: %v", sid, err)
			}
		}
	}
	check()
	r.turn("echo more >> private.txt", resumed)
	check()
	if diff, err := d.readTurnChanges(ctx, "unknown", protocol.AllTurns, r.repo); err != nil || diff.WorktreePath != "" || len(diff.Files) > 0 {
		t.Errorf("accepted unrecorded path: %+v %v", diff, err)
	}
}
