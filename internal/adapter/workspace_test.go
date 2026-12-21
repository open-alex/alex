package adapter

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

type turnBuffer struct{ bytes.Buffer }

func (*turnBuffer) Close() error { return nil }

func TestCodexNamedPermissions(t *testing.T) {
	g := &protocol.WorkspaceGrant{Work: "/tmp/work.dir", Scratch: "/tmp/cache", ReadOnly: []string{"/tmp/read only"}, Loopback: true}
	for _, mode := range []domain.PermissionMode{domain.PermDefault, domain.PermPlan} {
		req := protocol.AdapterStartRequest{Grant: g, PermissionMode: mode, ScopeRoots: []string{g.Work}, CleanEnv: []string{"TMPDIR=/old", "HOME=/user"}}
		args := strings.Join(codexGrantArgs(req), " ")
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
		for _, granted := range []bool{true, false} {
			if !granted {
				req.Grant = nil
			}
			buf := &turnBuffer{}
			if e := new(CodexAdapter).startTurn(&codexSession{stdin: buf, threadID: "thread"}, req); e != nil {
				t.Fatal(e)
			}
			var msg struct{ Params map[string]any }
			if e := json.NewDecoder(buf).Decode(&msg); e != nil {
				t.Fatal(e)
			}
			if granted {
				if msg.Params["permissions"] != codexWorkspace || msg.Params["sandboxPolicy"] != nil || msg.Params["approvalPolicy"] != "on-request" {
					t.Fatalf("bad scope %+v", msg.Params)
				}
			} else if len(codexGrantArgs(req)) != 0 || msg.Params["permissions"] != nil {
				t.Fatal("ordinary node received grant")
			}
		}
	}
}
