package node

import (
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestContinueTrialDeviceBoundary(t *testing.T) {
	d := &Daemon{grant: &protocol.WorkspaceGrant{Work: "/work", Checkout: "/work/repo", Verification: "go-test", ClaudeUnrestricted: true, FullAccess: true}}
	d.cfg.NodeDir = t.TempDir()
	p := protocol.DispatchCommandParams{SessionID: "test", CWD: d.grant.Checkout, BoundedWork: true, By: protocol.ByTask, PermissionMode: domain.PermAuto, Harness: domain.HarnessCC, SkillDigest: protocol.SkillDigest(nil)}
	if !d.mayContinue(p) || (&Daemon{}).mayContinue(p) {
		t.Fatal("must require grant")
	}
	b, err := d.boundaryFor(p, protocol.Asked{By: p.By}, true, nil)
	if err != nil || b.Own || b.Grant != d.grant || b.Commands || b.Network != "" || len(b.Alex) > 0 || !slices.Equal(b.Tools, []string{"Read", "Glob", "Grep", "Edit", "Write"}) || !slices.Equal(b.Write, []string{p.CWD}) {
		t.Fatalf("wrong boundary: %+v %v", b, err)
	}
	for _, kind := range []domain.HarnessKind{domain.HarnessCodex, domain.HarnessPi, domain.HarnessAgy, "unknown", domain.HarnessFake} {
		q := p
		q.Harness = kind
		if d.mayContinue(q) != (kind == domain.HarnessFake) {
			t.Errorf("wrong harness policy: %s", kind)
		}
	}
	for name, change := range map[string]func(*protocol.DispatchCommandParams){
		"owner":          func(p *protocol.DispatchCommandParams) { p.By = protocol.ByOwner },
		"network":        func(p *protocol.DispatchCommandParams) { p.ChatNetwork = true },
		"bypass":         func(p *protocol.DispatchCommandParams) { p.PermissionMode = domain.PermBypass },
		"missing digest": func(p *protocol.DispatchCommandParams) { p.SkillDigest = "" },
		"bad digest":     func(p *protocol.DispatchCommandParams) { p.SkillDigest = "stale" },
		"tool":           func(p *protocol.DispatchCommandParams) { p.OnlyTool = protocol.HistoryTool },
	} {
		q := p
		change(&q)
		if d.mayContinue(q) || d.limits(q) != d.grant {
			t.Errorf("allowed %s", name)
		}
	}
	p.Skills = []protocol.Skill{{Name: "notes", Description: "notes", Content: "check files"}}
	p.SkillDigest = protocol.SkillDigest(p.Skills)
	if !d.mayContinue(p) {
		t.Fatal("plain text skill rejected")
	}
	p.Skills[0].Files = map[string]string{"templates/notes.md": "notes"}
	p.SkillDigest = protocol.SkillDigest(p.Skills)
	if !d.mayContinue(p) || d.limits(p) != d.grant {
		t.Fatal("read-only template stopped a bounded round or changed its access")
	}
	for name, body := range map[string]string{
		"notes.txt": "notes", "scripts/tool.sh": "exit 1", "assets/big.txt": strings.Repeat("x", protocol.MaxSkillText),
	} {
		p.Skills[0].Files = map[string]string{name: body}
		p.SkillDigest = protocol.SkillDigest(p.Skills)
		if d.mayContinue(p) {
			t.Fatalf("accepted invalid resource %s", name)
		}
	}
}
