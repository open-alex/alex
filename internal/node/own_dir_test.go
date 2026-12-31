package node

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A conversation keeps to the directory it began in, also when it began before Alex
// gave each one its own: its files are there, and an executor finds its own
// conversation by that directory.
func TestAConversationStaysWhereItBegan(t *testing.T) {
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	d.cfg.NodeDir = filepath.Join(t.TempDir(), "alex", "nodes", "local")
	real := func(dir string) string {
		dir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	base := real(t.TempDir())
	shared, project, granted := filepath.Join(d.cfg.NodeDir, "work"), filepath.Join(base, ".site", "project"), filepath.Join(base, ".site", "work")
	for _, dir := range []string{shared, project, granted} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for sid, dir := range map[domain.SessionID]string{"ses_project": project, "ses_shared": shared, "ses_own": filepath.Join(shared, "thr_was"), "ses_gone": filepath.Join(base, "gone")} {
		if err := d.journal.recordDirs(t.Context(), sid, []string{dir}); err != nil {
			t.Fatal(err)
		}
	}
	grant := &protocol.WorkspaceGrant{Work: granted}
	for _, c := range []struct {
		what        string
		start       string
		grant       *protocol.WorkspaceGrant
		sid, before domain.SessionID
		resumed     bool
		want        string
	}{
		{"new", "/", nil, "ses_new", "", false, filepath.Join(shared, "thr")},
		{"new, started by hand below a hidden directory", project, nil, "ses_new", "", false, project},
		{"new, under a grant", granted, grant, "ses_new", "", false, filepath.Join(granted, "conversations", "thr")},
		{"new, under a grant and started in a project of it", filepath.Join(granted, "repo"), grant, "ses_new", "", false, filepath.Join(granted, "repo")},
		{"resumed", "/", nil, "ses_project", "", true, project},
		{"resumed in the directory all once shared", "/", nil, "ses_shared", "", true, shared},
		{"resumed in its own, which was empty and is gone", "/", nil, "ses_own", "", true, filepath.Join(shared, "thr_was")},
		{"resumed, begun by an Alex that noted nothing", "/", nil, "ses_old", "", true, "/"},
		{"the same under a grant", granted, grant, "ses_old", "", true, granted},
		{"another executor after one in the shared directory", "/", nil, "ses_new", "ses_shared", false, shared},
		{"another executor after one that was started by hand", "/", nil, "ses_new", "ses_project", false, project},
		{"another executor, the directory is gone", "/", nil, "ses_new", "ses_gone", false, filepath.Join(shared, "thr")},
		{"another executor after an Alex that noted nothing", "/", nil, "ses_new", "ses_old", false, filepath.Join(shared, "thr")},
		{"the same under a grant", granted, grant, "ses_new", "ses_old", false, granted},
	} {
		if err := os.MkdirAll(c.start, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Chdir(c.start)
		d.grant = c.grant
		p := protocol.DispatchCommandParams{CWD: ".", SessionID: c.sid, ThreadID: "thr", EarlierSession: c.before}
		if c.resumed {
			p.ResumeRef = "native"
		}
		at, err := d.workDir(t.Context(), p)
		if err != nil || at != c.want || !isDir(at) {
			t.Errorf("%s: %s, not %s (%v)", c.what, at, c.want, err)
		}
	}
}

// A question leaves nothing behind. What a conversation made stays for good, and
// so does the place of one that is at work or was a moment ago.
func TestDirectoriesNobodyUsedAreRemoved(t *testing.T) {
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	d.cfg.NodeDir = t.TempDir()
	t.Chdir("/")
	at := func(id domain.ThreadID) string {
		dir, err := d.workDir(t.Context(), protocol.DispatchCommandParams{SessionID: "ses", ThreadID: id})
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	made, asked, busy, now := at("thr_made"), at("thr_asked"), at("thr_busy"), at("thr_now")
	his := filepath.Join(d.ownRoot(), "drafts")
	if err := os.Mkdir(his, 0o700); err != nil {
		t.Fatal(err)
	}
	writeBytes(t, filepath.Join(made, "a.txt"), nil)
	long := time.Now().Add(-2 * unusedAfter)
	for _, dir := range []string{made, asked, busy, his} {
		if err := os.Chtimes(dir, long, long); err != nil {
			t.Fatal(err)
		}
	}
	d.mu.Lock()
	d.access["ses_busy"] = sessionAccess{roots: []string{busy}, giveUp: func() {}}
	d.mu.Unlock()
	at("thr_next")
	for dir, stays := range map[string]bool{made: true, asked: false, busy: true, now: true, his: true} {
		if isDir(dir) != stays {
			t.Errorf("%s: %v", filepath.Base(dir), isDir(dir))
		}
	}
	if !isDir(at("thr_asked")) {
		t.Error("it is not there when the conversation goes on")
	}
}

func TestUnboundTurnLeavesTheStartupRepository(t *testing.T) {
	d, _ := connectStandIn(t, t.Context(), hello+"\n"+result)
	d.cfg.NodeDir = t.TempDir()
	old := t.TempDir()
	t.Chdir(old)
	if err := d.journal.recordDirs(t.Context(), "previous", []string{old}); err != nil {
		t.Fatal(err)
	}
	p := protocol.DispatchCommandParams{CWD: ".", ThreadID: "thr_unbound", EarlierSession: "previous", OwnDir: true}
	if got, err := d.workDir(t.Context(), p); err != nil || got != filepath.Join(d.ownRoot(), "thr_unbound") || !isDir(got) {
		t.Fatal(got, err)
	}
}
