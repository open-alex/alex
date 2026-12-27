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

func TestWorkspaceGrant(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := func(s string) string {
		p := filepath.Join(root, s)
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
		return p
	}
	nodeDir, work, tmp, prod := dir("node"), dir("work"), dir("scratch"), dir("production")
	if g, e := readGrant(nodeDir); g != nil || e != nil {
		t.Fatalf("without opt-in: %v %v", g, e)
	}
	write := func(b []byte) {
		if err := os.WriteFile(filepath.Join(nodeDir, "workspace-grant.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"", "null", "{}", `{"work_root":"/","scratch_root":"/"}`, `{"unknown":true}`, `{}{}`} {
		write([]byte(bad))
		if _, err := readGrant(nodeDir); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	b, _ := json.Marshal(protocol.WorkspaceGrant{Work: work, Scratch: tmp, Loopback: true})
	write(b)
	g, err := readGrant(nodeDir)
	if err != nil || !g.Loopback || g.Work != work {
		t.Fatalf("%v %v", g, err)
	}
	link := filepath.Join(work, "escape")
	if err = os.Symlink(prod, link); err != nil {
		t.Fatal(err)
	}
	if err = checkWorkspace(g, work, []string{work}); err != nil {
		t.Fatal(err)
	}
	for _, outside := range []string{prod, link, nodeDir, root, ".", tmp} {
		if checkWorkspace(g, work, []string{outside}) == nil || checkWorkspace(g, outside, nil) == nil {
			t.Errorf("scope escape %s", outside)
		}
	}
	if noFullAccess(g, domain.PermBypass) == nil {
		t.Fatal("bypass accepted")
	}
	if noFullAccess(nil, domain.PermBypass) != nil {
		t.Fatal("unconfigured node changed")
	}
}

func TestWorkspaceApprovals(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g := &protocol.WorkspaceGrant{Work: filepath.Join(root, "work"), Scratch: filepath.Join(root, "tmp")}
	for _, p := range []string{g.Work, g.Scratch, filepath.Join(root, "work-other")} {
		if err = os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(p, "report"), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Symlink(filepath.Join(root, "work-other"), filepath.Join(g.Work, "link")); err != nil {
		t.Fatal(err)
	}
	event := func(command string, extra map[string]any) protocol.AdapterEvent {
		args := map[string]any{"kind": "command", "command": command, "cwd": g.Work}
		for k, v := range extra {
			args[k] = v
		}
		data, _ := json.Marshal(args)
		return protocol.AdapterEvent{ApprovalKind: domain.ApprovalToolPerm, ApprovalMethod: "item/commandExecution/requestApproval", ApprovalBody: string(data)}
	}
	for _, ok := range []string{"pwd", "/bin/pwd && /bin/cat report", "/bin/zsh -lc '/usr/bin/tail report 2>&1'", "/usr/bin/wc " + filepath.Join(g.Scratch, "report")} {
		if !approvedInspection(g, event(ok, nil)) {
			t.Errorf("safe inspection not matched %q", ok)
		}
	}
	for _, bad := range []string{
		"", "pwd && git push", "pwd; rm report", "pwd | /bin/bash", "/bin/zsh -lc 'pwd; rm report'", "/bin/zsh -lc 'pwd; python3 -c x'",
		"pwd > report", "pwd 2> /dev/null", "pwd >> /tmp/log", "pwd | eval x", "pwd &", "! pwd", "A=0 pwd",
		"/bin/cat /etc/passwd", "/bin/cat link/report", "/bin/cat ../work-other/report", "/bin/cat " + filepath.Join(root, "work-other/report"),
		"/bin/cat $HOME/.alex", "/bin/cat $(pwd)", "/bin/cat <(pwd)", "/bin/cat *", "/bin/cat report; ./foo.sh", "/bin/cat report 2>&3",
		"echo pwd | sh", "curl http://127.0.0.1:9740", "git -C /prod push", "make regression", "sudo pwd", "/tmp/pwd", "/bin/bash -lc 'pwd' --x",
	} {
		if approvedInspection(g, event(bad, nil)) {
			t.Errorf("unsafe %q", bad)
		}
	}
	for _, bad := range []map[string]any{{"cwd": root}, {"additionalPermissions": map[string]any{}}, {"networkApprovalContext": true}, {"kind": "writeStdin"}, {"kind": "requiredHumanApproval"}, {"approvalId": "other"}} {
		if approvedInspection(g, event("pwd", bad)) {
			t.Errorf("unexpected approval %v", bad)
		}
	}
	ev := event("pwd", nil)
	if approvedInspection(nil, ev) {
		t.Fatal("unconfigured node approved")
	}
	ev.ApprovalMethod = "mcpServer/elicitation/request"
	if approvedInspection(g, ev) {
		t.Fatal("MCP elicitation treated as command")
	}
}

func TestSocketPathUsesPrivateTempDirWhenShort(t *testing.T) {
	base, err := os.MkdirTemp("", "ct-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	t.Setenv("TMPDIR", base)
	p, err := ShortSocketPath("test")
	if err != nil || len(p) >= 104 || !protocol.IsWithinScopeRoots(p, []string{base}) {
		t.Fatalf("private socket %q, %v", p, err)
	}
	t.Setenv("TMPDIR", filepath.Join(base, "这个中文目录的字节数超过了套接字能容纳的上限这个中文目录的字节数超过了套接字能容纳的上限"))
	p, err = ShortSocketPath("test")
	if err != nil || len(p) >= 104 || filepath.Dir(filepath.Dir(p)) != "/tmp" {
		t.Fatalf("long socket %q, %v", p, err)
	}
}

func TestGrantedNodeAdvertisesOnlyContainedTools(t *testing.T) {
	list := []domain.NodeHarness{{Harness: domain.HarnessCC, Capabilities: map[string]any{"catalog": 1}}, {Harness: domain.HarnessAgy}, {Harness: domain.HarnessCodex}}
	d := &Daemon{}
	if got := d.availableHarnesses(list); len(got) != 3 || got[0].Capabilities["asks"] != true || got[0].Capabilities["catalog"] == nil {
		t.Fatalf("ordinary node lost capabilities %+v", got)
	}
	d.grant = &protocol.WorkspaceGrant{}
	got := d.availableHarnesses(list)
	if len(got) != 2 || got[0].Harness != domain.HarnessCC || got[1].Harness != domain.HarnessCodex || list[1].Harness != domain.HarnessAgy {
		t.Fatalf("bad filtered list %+v", got)
	}
	if got[0].Capabilities["asks"] != false {
		t.Fatal("this device pretends Claude can ask")
	}
	if got[1].Capabilities["asks"] != true {
		t.Fatal("the Hub cannot tell that Codex can be made to ask here")
	}
	if _, told := got[0].Capabilities["unrestricted"]; told {
		t.Fatal("this device pretends that its grant does not hold Claude")
	}
	d.grant = &protocol.WorkspaceGrant{ClaudeUnrestricted: true}
	if got := d.availableHarnesses(list); len(got) != 2 || got[0].Capabilities["asks"] != true || got[0].Capabilities["unrestricted"] != true || got[0].Capabilities["edits"] != "" || got[1].Capabilities["unrestricted"] != nil {
		t.Fatalf("Claude goes by the tier here, and nothing else changes: %+v", got)
	}
}

// What a device says about Claude is what claudePermissionArgs then lets it do.
// Codex writes everywhere it was given, without asking, and the owner may think
// that it asks. So the page has to know.
func TestLimitedDeviceTellsWhereFilesAreChanged(t *testing.T) {
	list := []domain.NodeHarness{{Harness: domain.HarnessCC}, {Harness: domain.HarnessCodex}}
	for _, tc := range []struct {
		name  string
		grant *protocol.WorkspaceGrant
		want  any
	}{
		{"no limit", nil, nil},
		{"only reads", &protocol.WorkspaceGrant{Work: "/w"}, ""},
		{"a checkout nothing checks", &protocol.WorkspaceGrant{Work: "/w", Checkout: "/w/repo"}, ""},
		{"one checkout", &protocol.WorkspaceGrant{Work: "/w", Checkout: "/w/repo", Verification: "make check"}, "/w/repo"},
	} {
		got := (&Daemon{grant: tc.grant}).availableHarnesses(list)
		if edits := got[0].Capabilities["edits"]; edits != tc.want {
			t.Errorf("%s: Claude may edit %v, want %v", tc.name, edits, tc.want)
		}
		want := any(nil)
		if tc.grant != nil {
			want = "/w"
		}
		if edits := got[1].Capabilities["edits"]; edits != want {
			t.Errorf("%s: Codex may edit %v, want %v", tc.name, edits, want)
		}
	}
}

func TestDeviceTellsThatClaudeAnswersNobodyElse(t *testing.T) {
	own := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", own)
	for key, alone := range map[string]any{"": true, "sk-stand-in": nil, "in a file": nil} {
		if key == "in a file" {
			key = ""
			if err := os.WriteFile(filepath.Join(own, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"MARK-KEY"}}`), 0600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.RemoveAll(filepath.Join(own, ".credentials.json")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ANTHROPIC_API_KEY", key)
		t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
		t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
		got := (&Daemon{}).availableHarnesses([]domain.NodeHarness{{Harness: domain.HarnessCC}, {Harness: domain.HarnessCodex}})
		if got[0].Capabilities["his_alone"] != alone || got[1].Capabilities["his_alone"] != nil {
			t.Errorf("with key %q it says %+v", key, got)
		}
	}
}

// Without this the Hub takes the device for an old one that cannot do auto.
func TestDeviceTellsWhichTierTheProgramWorksIn(t *testing.T) {
	_, h := connectStandIn(t, t.Context(), `echo '{"type":"system","subtype":"init","session_id":"native","permissionMode":"auto"}'; echo '{"type":"result","result":"完成"}'`)
	h.send(protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: "cmd", SessionID: "ses", Harness: domain.HarnessCC, UserPrompt: "干活", CWD: t.TempDir(), PermissionMode: domain.PermAuto})
	h.wait("the tier it works in", func(m protocol.WireMessage) bool {
		return strings.Contains(string(m.Params), protocol.EventSessionStarted) && strings.Contains(string(m.Params), `"permission_mode":"auto"`)
	})
}

func TestLimitedDeviceSaysWhyItTurnsAJobDown(t *testing.T) {
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	g := &protocol.WorkspaceGrant{Work: work}
	for want, got := range map[string]error{
		"这台设备限定了目录，不能用「完全放开」。换成「询问」或「自动」，或者换一台设备": noFullAccess(g, domain.PermBypass),
		"这个目录不在这台设备限定的范围里：/":                      checkWorkspace(g, "/", nil),
		"这个目录不在这台设备限定的范围里：repo":                   checkWorkspace(g, "repo", nil),
	} {
		if got == nil || got.Error() != want {
			t.Errorf("the device says %v, want %s", got, want)
		}
	}

	// Nothing is wrong with the executor.
	_, h := connectStandIn(t, t.Context(), "exit 0", func(d *Daemon) { d.grant = g })
	h.send(protocol.MethodDispatchCommand, protocol.DispatchCommandParams{CommandID: "cmd_out", SessionID: "ses", Harness: domain.HarnessCC, UserPrompt: "干活", CWD: "/"})
	end := h.wait("the end of the turn", func(m protocol.WireMessage) bool {
		return strings.Contains(string(m.Params), protocol.EventSessionError)
	})
	if got := string(end.Params); !strings.Contains(got, `"policy_blocked"`) || !strings.Contains(got, "这个目录不在这台设备限定的范围里：/") {
		t.Error(got)
	}
}

func TestChatNetworkBoundaries(t *testing.T) {
	p := protocol.DispatchCommandParams{ChatNetwork: true, Harness: domain.HarnessCodex, CWD: ".", ScopeRoots: []string{"."}, PermissionMode: domain.PermDefault}
	d := &Daemon{}
	for _, p.PermissionMode = range []domain.PermissionMode{domain.PermAuto, domain.PermDefault} {
		if !d.chatNetwork(p) {
			t.Fatalf("ordinary chat in %s offline", p.PermissionMode)
		}
	}
	d.grant = &protocol.WorkspaceGrant{Loopback: true}
	if d.chatNetwork(p) {
		t.Fatal("expanded loopback grant")
	}
	d.grant = &protocol.WorkspaceGrant{ChatNetwork: true}
	if !d.chatNetwork(p) {
		t.Fatal("authorized chat offline")
	}
	for _, change := range []func(*protocol.DispatchCommandParams){
		func(x *protocol.DispatchCommandParams) { x.ChatNetwork = false },
		func(x *protocol.DispatchCommandParams) { x.ObserveRepo = "/project" },
		func(x *protocol.DispatchCommandParams) { x.CWD = "/project" },
		func(x *protocol.DispatchCommandParams) { x.ScopeRoots = []string{"/project"} },
		func(x *protocol.DispatchCommandParams) { x.WorktreeMode = "auto" },
		func(x *protocol.DispatchCommandParams) { x.PermissionMode = domain.PermPlan },
		func(x *protocol.DispatchCommandParams) { x.PermissionMode = domain.PermBypass },
	} {
		x := p
		change(&x)
		if d.chatNetwork(x) {
			t.Fatalf("unexpected network %+v", x)
		}
	}
}

func TestFullAccessRequiresTheDeviceAndAProvedTurn(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	grant := testGrants(t)["full"]
	d := &Daemon{grant: grant, cfg: DaemonConfig{NodeDir: t.TempDir()}}
	outside := t.TempDir()
	var candidates []domain.NodeHarness
	for _, kind := range []domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex, domain.HarnessAgy, domain.HarnessPi} {
		candidates = append(candidates, domain.NodeHarness{Harness: kind})
		for _, by := range []string{protocol.ByOwner, protocol.ByTask, protocol.ByOutsider, ""} {
			for _, mode := range []domain.PermissionMode{domain.PermDefault, domain.PermAuto, domain.PermPlan, domain.PermBypass} {
				p := protocol.DispatchCommandParams{Harness: kind, By: by, PermissionMode: mode, ThreadID: askedThread, CWD: outside, SessionID: "ses_test"}
				want := (by == protocol.ByOwner || by == protocol.ByTask) && mode == domain.PermBypass
				if err := d.checkTurnWorkspace(p, outside, []string{outside}); (err == nil) != want {
					t.Errorf("%s %s %s: %v", kind, by, mode, err)
				}
				if !want {
					continue
				}
				b, err := d.boundaryFor(p, protocol.Asked{By: by}, false, nil)
				if err != nil || !b.Own || b.Grant != nil || b.Mode != domain.PermBypass || b.Commands != (kind != domain.HarnessPi) {
					t.Errorf("%s: %+v %v", kind, b, err)
				}
				p.SkillDigest = "from a managed run"
				if d.checkTurnWorkspace(p, outside, nil) == nil {
					t.Errorf("%s: changed the limits of an existing managed turn", kind)
				}
			}
		}
	}
	got := d.availableHarnesses(candidates)
	if len(got) != len(candidates) {
		t.Fatalf("missing executor: %+v", got)
	}
	for _, on := range got {
		if on.Capabilities["full_access"] != true {
			t.Errorf("not advertised: %+v", on)
		}
	}
	d.grant.FullAccess = false
	for _, on := range d.availableHarnesses(got) {
		if on.Harness == domain.HarnessAgy || on.Capabilities["full_access"] == true {
			t.Errorf("catalog overrides grant: %+v", on)
		}
	}
}
