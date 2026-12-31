package node

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestOpenRootsLiftTheGrantShortOfFullAccess(t *testing.T) {
	grants := testGrants(t)
	open, elsewhere := realTemp(t), realTemp(t)
	if err := os.Symlink(elsewhere, filepath.Join(open, "out")); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{grant: grants["full"], openRoots: []string{open}}
	turn := protocol.DispatchCommandParams{Harness: domain.HarnessCodex, CWD: open, PermissionMode: domain.PermAuto}
	// Also words passed on by another conversation, which the Hub does not vouch for.
	for _, by := range []string{"", protocol.ByOwner, protocol.ByTask} {
		p := turn
		p.By = by
		if d.limits(p) != nil || d.checkTurnWorkspace(p, open, []string{open}) != nil {
			t.Errorf("by %q is still held", by)
		}
	}
	held := map[string]func(*protocol.DispatchCommandParams){
		"elsewhere":   func(p *protocol.DispatchCommandParams) { p.CWD = elsewhere },
		"a link out":  func(p *protocol.DispatchCommandParams) { p.CWD = filepath.Join(open, "out") },
		"a wide root": func(p *protocol.DispatchCommandParams) { p.ScopeRoots = []string{open, elsewhere} },
		"bounded":     func(p *protocol.DispatchCommandParams) { p.BoundedWork = true },
		"one tool":    func(p *protocol.DispatchCommandParams) { p.OnlyTool = protocol.HistoryTool },
		"hosted":      func(p *protocol.DispatchCommandParams) { p.ObserveRepo = open },
		"skills":      func(p *protocol.DispatchCommandParams) { p.SkillDigest = protocol.SkillDigest(nil) },
		"outsider":    func(p *protocol.DispatchCommandParams) { p.By = protocol.ByOutsider },
	}
	for name, change := range held {
		p := turn
		change(&p)
		if d.limits(p) == nil {
			t.Errorf("%s: not held", name)
		}
	}
	full := turn
	full.PermissionMode = domain.PermBypass
	if d.checkTurnWorkspace(full, open, nil) == nil {
		t.Error("full access without his own word")
	}
	if d.mayShow(open) != nil || d.mayShow(elsewhere) == nil {
		t.Error("the page looks where it should not, or not where it should")
	}
	shut := &Daemon{grant: grants["full"]}
	if shut.limits(turn) == nil || shut.checkTurnWorkspace(turn, open, nil) == nil || shut.mayShow(open) == nil {
		t.Error("open without a list")
	}
}

func TestOpenRootsAreRefusedWhenTooWide(t *testing.T) {
	node, home := realTemp(t), realTemp(t)
	t.Setenv("HOME", home)
	work := filepath.Join(home, "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(node, "open-roots.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := readOpenRoots(node); err != nil || got != nil {
		t.Fatalf("no file: %v %v", got, err)
	}
	write(`["` + work + `"]`)
	if got, err := readOpenRoots(node); err != nil || len(got) != 1 || got[0] != work {
		t.Fatalf("one directory: %v %v", got, err)
	}
	for _, bad := range []string{`["/"]`, `["` + home + `"]`, `["` + node + `"]`, `["work"]`, `["` + filepath.Join(home, "gone") + `"]`, `{}`} {
		write(bad)
		if got, err := readOpenRoots(node); err == nil {
			t.Errorf("%s accepted as %v", bad, got)
		}
	}
}

// The Hub goes by this list to set up no home for a turn that works there.
func TestOpenRootsAreToldToTheHub(t *testing.T) {
	grants := testGrants(t)
	open := realTemp(t)
	for _, tc := range []struct {
		d    *Daemon
		want bool
	}{{&Daemon{grant: grants["full"], openRoots: []string{open}}, true}, {&Daemon{grant: grants["full"]}, false}, {&Daemon{openRoots: []string{open}}, false}} {
		got := tc.d.availableHarnesses([]domain.NodeHarness{{Harness: domain.HarnessCodex, Status: "ready"}})
		if _, told := got[0].Capabilities["open_roots"]; told != tc.want {
			t.Errorf("grant %v, roots %v: told %v", tc.d.grant != nil, tc.d.openRoots, told)
		}
	}
}
