package adapter

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

type turnBuffer struct{ bytes.Buffer }

func (*turnBuffer) Close() error { return nil }

func TestCodexNamedPermissions(t *testing.T) {
	g := &protocol.WorkspaceGrant{Work: "/tmp/work.dir", Scratch: "/tmp/cache", ReadOnly: []string{"/tmp/read only"}, Loopback: true, GitConfig: "/tmp/one/gitconfig"}
	for mode, profile := range map[domain.PermissionMode]string{domain.PermDefault: "alex-workspace", domain.PermPlan: "alex-reading"} {
		req := protocol.AdapterStartRequest{Grant: g, PermissionMode: mode, ScopeRoots: []string{g.Work}, CleanEnv: []string{"TMPDIR=/old", "HOME=/user"}}
		args := strings.Join(codexGrantArgs(req), " ")
		if !strings.Contains(args, `-c default_permissions="`+profile+`"`) || !strings.Contains(args, "permissions."+profile+"={") {
			t.Errorf("older app-servers reject the named profile without a default")
		}
		if !strings.Contains(args, `"/tmp/read only" = "read"`) {
			t.Errorf("missing read-only path %s", args)
		}
		if mode == domain.PermPlan && (strings.Contains(args, "write") || strings.Contains(args, "true")) {
			t.Errorf("plan expanded %s", args)
		}
		if mode != domain.PermPlan && (!strings.Contains(args, "--enable network_proxy") || !strings.Contains(args, `"127.0.0.1" = "allow"`)) {
			t.Errorf("missing proxy %s", args)
		}
		env := strings.Join(buildEnvironment(req.Grant), " ")
		if strings.Contains(env, "/old") || !strings.Contains(env, "HOME=/tmp/cache") || !strings.Contains(env, "TMPDIR=/tmp/cache") {
			t.Errorf("bad env %s", env)
		}
		if !strings.Contains(args, `shell_environment_policy.set.GIT_CONFIG_GLOBAL="/tmp/one/gitconfig"`) {
			t.Errorf("does not know whose commits it makes: %s", args)
		}
		for _, granted := range []bool{true, false} {
			if !granted {
				req.Grant = nil
			}
			buf := &turnBuffer{}
			if e := NewCodexAdapter("", "").startTurn(&codexSession{stdin: buf, threadID: "thread"}, req); e != nil {
				t.Fatal(e)
			}
			var msg struct{ Params map[string]any }
			if e := json.NewDecoder(buf).Decode(&msg); e != nil {
				t.Fatal(e)
			}
			if granted {
				if msg.Params["permissions"] != profile || msg.Params["sandboxPolicy"] != nil || msg.Params["approvalPolicy"] != "on-request" {
					t.Fatalf("bad scope %+v", msg.Params)
				}
			} else if len(codexGrantArgs(req)) != 0 || msg.Params["permissions"] != nil {
				t.Fatal("ordinary node received grant")
			}
		}
	}
}

// From a copy Codex can look at the owner's checkout and not write there. A program
// that was started so is of no use once the copy has gone back.
func TestCodexInACopyLeavesTheOwnersCheckoutAlone(t *testing.T) {
	g := &protocol.WorkspaceGrant{Work: "/tmp/work", Scratch: "/tmp/cache"}
	req := protocol.AdapterStartRequest{Grant: g, PermissionMode: domain.PermAuto, CWD: "/node/worktrees/ses", ScopeRoots: []string{"/node/worktrees/ses"},
		Copy: &protocol.OwnCopy{Dir: "/node/worktrees/ses", Of: "/tmp/work/repo", Index: "/tmp/work/repo/.git/worktrees/ses/index"}}
	workspace := codexGrantArgs(req)[3]
	for _, want := range []string{`"/tmp/work" = "write"`, `"/tmp/work/repo" = "read"`, `"/node/worktrees/ses" = "write"`,
		`"/tmp/work/repo/.git/worktrees/ses/index" = "write"`, `"/tmp/work/repo/.git/worktrees/ses/index.lock" = "write"`} {
		if !strings.HasPrefix(workspace, "permissions.alex-workspace=") || !strings.Contains(workspace, want) {
			t.Errorf("no %s in %s", want, workspace)
		}
	}
	began, back := rightsOf(req), req
	if !began.allow(req) {
		t.Error("starts Codex anew for every turn")
	}
	if back.Copy = nil; began.allow(back) {
		t.Error("goes on with a program that cannot write where it works now")
	}
	if strings.Contains(strings.Join(codexGrantArgs(back), " "), "/tmp/work/repo") {
		t.Error("knows of the checkout without a copy")
	}
	for platform, opens := range map[string]bool{"linux": false, "darwin": true} {
		_, args, err := codexLaunch("/bin/sh", platform, req)
		if said := strings.Join(args, " "); err != nil || strings.Contains(said, "ses/index") != opens || !strings.Contains(said, `"/tmp/work/repo" = "read"`) {
			t.Errorf("%s: %v %s", platform, err, said)
		}
	}
}

func TestCodexDarwinLaunchResolvesOnlyTheHelper(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, link := filepath.Join(dir, "codex-bin"), filepath.Join(dir, "codex")
	if err := testprog.WriteFile(real, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	grant := &protocol.WorkspaceGrant{Work: filepath.Join(dir, "work"), Scratch: filepath.Join(dir, "scratch")}
	for _, mode := range []domain.PermissionMode{domain.PermDefault, domain.PermPlan} {
		req := protocol.AdapterStartRequest{Grant: grant, PermissionMode: mode}
		binary, args, e := codexLaunch(link, "darwin", req)
		joined := strings.Join(args, " ")
		if e != nil || binary != real || !strings.Contains(joined, `"`+real+`" = "read"`) || strings.Contains(joined, `"`+dir+`" = `) || strings.Contains(joined, `"`+link+`" = `) {
			t.Fatalf("unexpected helper scope %s %v %v", binary, args, e)
		}
		if len(grant.ReadOnly) != 0 || (mode == domain.PermPlan && strings.Contains(joined, `"write"`)) {
			t.Fatal("mutated shared grant or expanded plan access")
		}
		if !strings.Contains(joined, "enabled = false") {
			t.Fatal("expanded network")
		}
	}
	binary, args, err := codexLaunch(link, "darwin", protocol.AdapterStartRequest{})
	if err != nil || binary != link || len(args) != 2 {
		t.Fatal("ordinary launch changed")
	}
}

func TestCodexChatNetwork(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		req := protocol.AdapterStartRequest{ChatNetwork: enabled, PermissionMode: domain.PermAuto, ScopeRoots: []string{"/work"}}
		buf := &turnBuffer{}
		if err := NewCodexAdapter("", "").startTurn(&codexSession{stdin: buf, threadID: "thread"}, req); err != nil {
			t.Fatal(err)
		}
		var msg struct {
			Params struct {
				SandboxPolicy struct {
					Type          string
					WritableRoots []string
					NetworkAccess *bool
				}
			}
		}
		if err := json.Unmarshal(buf.Bytes(), &msg); err != nil {
			t.Fatal(err)
		}
		p := msg.Params.SandboxPolicy
		if p.NetworkAccess == nil || *p.NetworkAccess != enabled || p.Type != "workspaceWrite" || len(p.WritableRoots) != 1 || p.WritableRoots[0] != "/work" {
			t.Fatal(buf.String())
		}
		// On a device that allows certain directories only, these are the limit.
		for _, local := range []bool{true, false} {
			req.PermissionMode = domain.PermDefault
			req.Grant = &protocol.WorkspaceGrant{Work: "/work", Scratch: "/scratch", ChatNetwork: local}
			args := strings.Join(codexGrantArgs(req), " ")
			if strings.Contains(args, "network = { enabled = true }") != (enabled && local) || !strings.Contains(args, `":minimal" = "read"`) || !strings.Contains(args, `"/work" = "write"`) {
				t.Fatal(args)
			}
			req.PermissionMode = domain.PermPlan
			if args := strings.Join(codexGrantArgs(req), " "); !strings.Contains(args, "enabled = false") || strings.Contains(args, `"write"`) {
				t.Fatal(args)
			}
		}
	}
}

func TestCodexChangesCheckoutOnResume(t *testing.T) {
	for _, grant := range []*protocol.WorkspaceGrant{nil, {Work: "/work", Scratch: "/scratch"}} {
		original := protocol.AdapterStartRequest{Grant: grant, PermissionMode: domain.PermDefault, CWD: "/work/repo", ResumeRef: "native"}
		copy := original
		copy.CWD = "/work/copy"
		copy.Copy = &protocol.OwnCopy{Dir: copy.CWD, Of: original.CWD}
		if rightsOf(original).allow(copy) || rightsOf(copy).allow(original) {
			t.Fatal("reused process in another checkout")
		}
		for _, req := range []protocol.AdapterStartRequest{copy, original} {
			buf := &turnBuffer{}
			if err := NewCodexAdapter("", "").beginThread(&codexSession{stdin: buf}, req); err != nil {
				t.Fatal(err)
			}
			var msg struct {
				Method string
				Params struct{ ThreadID, CWD string }
			}
			if err := json.Unmarshal(buf.Bytes(), &msg); err != nil || msg.Method != "thread/resume" || msg.Params.ThreadID != "native" || msg.Params.CWD != req.CWD {
				t.Fatalf("bad resume %v %s", err, buf)
			}
		}
	}
}
