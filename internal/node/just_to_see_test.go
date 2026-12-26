package node

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Who works for the owner and can write is given a place for what he only wants to look
// at. Nobody else gets one, but what is there already stays in reach of the conversation.
func TestWhoHasAPlaceForWhatHeOnlyWantsToSee(t *testing.T) {
	d, _ := connectStandIn(t, t.Context(), "exit 0")
	d.cfg.NodeDir = t.TempDir()
	g := testGrants(t)["hosted"]
	free, held := filepath.Join(d.cfg.NodeDir, "work"), filepath.Join(g.Scratch, "conversations")
	his := protocol.DispatchCommandParams{By: protocol.ByOwner, Harness: domain.HarnessCodex, PermissionMode: domain.PermAuto, SessionID: "ses"}
	for name, c := range map[string]struct {
		grant *protocol.WorkspaceGrant
		cwd   string
		edit  func(*protocol.DispatchCommandParams)
		want  string
	}{
		"Codex":                          {nil, g.Checkout, func(*protocol.DispatchCommandParams) {}, free},
		"Claude":                         {nil, g.Checkout, func(p *protocol.DispatchCommandParams) { p.Harness = domain.HarnessCC }, free},
		"agy":                            {nil, g.Checkout, func(p *protocol.DispatchCommandParams) { p.Harness = domain.HarnessAgy }, free},
		"asks before it writes":          {nil, g.Checkout, func(p *protocol.DispatchCommandParams) { p.PermissionMode = domain.PermDefault }, free},
		"a task of his":                  {nil, g.Checkout, func(p *protocol.DispatchCommandParams) { p.By = protocol.ByTask }, free},
		"Codex under a grant":            {g, g.Checkout, func(*protocol.DispatchCommandParams) {}, held},
		"Claude in the one it may edit":  {g, g.Checkout, func(p *protocol.DispatchCommandParams) { p.Harness = domain.HarnessCC }, held},
		"Claude where it may only read":  {g, g.Work, func(p *protocol.DispatchCommandParams) { p.Harness = domain.HarnessCC }, ""},
		"only looks":                     {nil, g.Checkout, func(p *protocol.DispatchCommandParams) { p.PermissionMode = domain.PermPlan }, ""},
		"only looks, under a grant":      {g, g.Checkout, func(p *protocol.DispatchCommandParams) { p.PermissionMode = domain.PermPlan }, ""},
		"Pi, which only talks":           {nil, g.Checkout, func(p *protocol.DispatchCommandParams) { p.Harness = domain.HarnessPi }, ""},
		"nobody vouches for it":          {nil, g.Checkout, func(p *protocol.DispatchCommandParams) { p.By = "" }, ""},
		"somebody else":                  {nil, g.Checkout, func(p *protocol.DispatchCommandParams) { p.By = "outsider" }, ""},
		"has one tool":                   {nil, g.Checkout, func(p *protocol.DispatchCommandParams) { p.OnlyTool = protocol.HistoryTool }, ""},
		"in a directory of its own":      {nil, filepath.Join(free, "thr_own"), func(*protocol.DispatchCommandParams) {}, ""},
		"in its own one, under a grant ": {g, filepath.Join(g.Work, "conversations", "thr_own"), func(*protocol.DispatchCommandParams) {}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			d.grant = c.grant
			p := his
			p.ThreadID = domain.ThreadID("thr_" + strings.ReplaceAll(name, " ", "_"))
			c.edit(&p)
			want := c.want
			if want != "" {
				want = filepath.Join(want, string(p.ThreadID))
			}
			dir, tell := d.justToSee(p, c.cwd, nil)
			if dir != want || isDir(dir) != (want != "") || strings.Contains(tell, dir+"，") != (want != "") {
				t.Fatalf("%q %q, not %q", dir, tell, want)
			}
			if want == "" {
				return
			}
			p.PermissionMode, p.By = domain.PermPlan, ""
			if again, tell := d.justToSee(p, c.cwd, nil); again != dir || tell != "" {
				t.Errorf("then %q %q", again, tell)
			}
		})
	}
}

// It is told once, and again to a conversation that begins anew or was summed up.
func TestThePlaceIsToldOnce(t *testing.T) {
	d, h := connectStandIn(t, t.Context(), hello+"\n"+result)
	repo := t.TempDir()
	d.cfg.NodeDir = t.TempDir()
	p := protocol.DispatchCommandParams{By: protocol.ByOwner, Harness: domain.HarnessCC, PermissionMode: domain.PermAuto, ThreadID: "thr_a", SessionID: "ses"}
	tells := func() bool {
		dir, tell := d.justToSee(p, repo, nil)
		if !isDir(dir) {
			t.Fatal("it is not there")
		}
		return tell != ""
	}
	for range 2 {
		if !tells() {
			t.Error("an executor that starts afresh is not told")
		}
	}
	p.ResumeRef = "native"
	if tells() {
		t.Error("it is told again")
	}
	d.handleAdapterEvent(t.Context(), protocol.AdapterEvent{SessionID: "ses", Kind: "compacted"})
	h.wait("the news of it", func(m protocol.WireMessage) bool {
		return strings.Contains(string(m.Params), protocol.EventContextCompacted)
	})
	if !tells() {
		t.Error("it was summed up, and is not told once more")
	}
}

// A device that starts anew still hands out what lies there, and removes what nobody used.
func TestWhatHeWasShownStaysOnTheDevice(t *testing.T) {
	d, h := connectStandIn(t, t.Context(), hello+"\n"+result)
	repo := t.TempDir()
	turn := func(id string) string {
		h.send(protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: "cmd_" + id, SessionID: domain.SessionID("ses_" + id), ThreadID: domain.ThreadID("thr_" + id),
			By: protocol.ByOwner, Harness: domain.HarnessCC, PermissionMode: domain.PermAuto, CWD: repo, ScopeRoots: []string{repo}, UserPrompt: "画张图给我看看"})
		h.wait("the end of the turn", func(m protocol.WireMessage) bool {
			return strings.Contains(string(m.Params), protocol.EventSessionCompleted) && strings.Contains(string(m.Params), "ses_"+id)
		})
		return filepath.Join(d.cfg.NodeDir, "work", "thr_"+id)
	}
	drew, talked := turn("drew"), turn("talked")
	chart := filepath.Join(drew, "图.png")
	if err := os.WriteFile(chart, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	long := time.Now().Add(-2 * unusedAfter)
	for _, dir := range []string{drew, talked} {
		if err := os.Chtimes(dir, long, long); err != nil {
			t.Fatal(err)
		}
	}
	d.mu.Lock()
	clear(d.access) // as after a start
	d.mu.Unlock()
	if turn("next"); !isDir(drew) || isDir(talked) {
		t.Errorf("%v %v", isDir(drew), isDir(talked))
	}
	again := &Daemon{cfg: d.cfg, journal: d.journal}
	if path, err := again.fileForOwner(t.Context(), "ses_drew", chart); err != nil || filepath.Base(path) != "图.png" {
		t.Errorf("%q %v", path, err)
	}
	if _, err := again.fileForOwner(t.Context(), "ses_talked", chart); err == nil {
		t.Error("another conversation can name it")
	}
}
