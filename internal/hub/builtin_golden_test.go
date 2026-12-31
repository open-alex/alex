package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
)

func checkBuiltinGolden(t *testing.T, file string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "builtins", file+".json")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s changed, got\n%s", path, got)
	}
}

func TestBuiltinPolicyGolden(t *testing.T) {
	all := []string{"*"}
	args := json.RawMessage(`{"path":"/work/file"}`)
	rows := map[string]map[string]protocol.ToolAction{}
	for name := range protocol.DefaultToolPolicies() {
		row := map[string]protocol.ToolAction{}
		for _, test := range []struct {
			key     string
			persona []string
			env     protocol.ToolPolicyContext
		}{
			{key: "baseline"}, {key: "all", persona: all}, {key: "named", persona: []string{name}},
			{key: "read", persona: []string{"read"}}, {key: "write", persona: []string{"write"}}, {key: "admin", persona: []string{"admin"}},
			{"plan", all, protocol.ToolPolicyContext{ReadOnly: true}},
			{"outside", all, protocol.ToolPolicyContext{TrustDomain: "ext:dm:test"}},
			{"ceiling", all, protocol.ToolPolicyContext{TrustDomain: "ext:dm:test", ChatPersonaAllow: []string{"alex_ping"}}},
			{"extension-read", all, protocol.ToolPolicyContext{ExtensionRead: true, ReadOnly: true}},
		} {
			row[test.key] = protocol.EvaluateToolPolicyWithContext(name, args, test.persona, []string{"/work"}, test.env).Action
		}
		row["outside-root"] = protocol.EvaluateToolPolicy(name, args, all, []string{"/elsewhere"}).Action
		rows[name] = row
	}
	checkBuiltinGolden(t, "policy", rows)
	checkBuiltinGolden(t, "labels", protocol.AllInternalToolLabels())
}

// Record the actual gateway decision before argument validation in each
// handler. Missing required arguments keep writes inert in the temporary Hub.
func TestBuiltinGatewayGolden(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	per := domain.Persona{ID: "all", Name: "all", ToolAllow: []string{"*"}}
	if err := h.store.CreatePersona(ctx, per); err != nil {
		t.Fatal(err)
	}
	th := ownerToolThread(t, h, ag, per)
	if err := h.store.UpsertNode(ctx, domain.Node{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	sess, err := h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: "test", Harness: domain.HarnessFake, ScopeRoots: []string{"/work"}})
	if err != nil {
		t.Fatal(err)
	}
	var status string
	h.gateway.recordTool = func(_ context.Context, r domain.ToolRun) { status = r.Status }
	rows := map[string]map[string]protocol.ToolAction{}
	for _, mode := range []domain.PermissionMode{domain.PermDefault, domain.PermAuto, domain.PermBypass, domain.PermPlan} {
		if err := h.store.SetPermission(ctx, sess.ID, mode); err != nil {
			t.Fatal(err)
		}
		for _, main := range []bool{true, false} {
			h.turnPrompt[sess.ID] = turnInput{extensionOwner: main}
			key := string(mode)
			if !main {
				key += "-unbound"
			}
			for name := range protocol.DefaultToolPolicies() {
				if rows[name] == nil {
					rows[name] = map[string]protocol.ToolAction{}
				}
				status = ""
				out := h.gateway.Handle(ctx, protocol.MCPProxyRequest{SessionID: sess.ID, NodeID: sess.NodeID, ToolName: name, Arguments: json.RawMessage(`{"path":"/work/file","Service":"plugin:test","RequestID":"test"}`)})
				if strings.Contains(out.Reason, "unhandled tool") {
					t.Fatalf("%s: %s", name, out.Reason)
				}
				switch status {
				case "pending":
					rows[name][key] = protocol.ActionAsk
				case "refused":
					rows[name][key] = protocol.ActionDeny
				case "ok", "error":
					rows[name][key] = protocol.ActionAllow
				default:
					t.Fatalf("%s/%s: missing decision: %+v", key, name, out)
				}
			}
		}
	}
	checkBuiltinGolden(t, "gateway", rows)
}

func TestBuiltinGroupGolden(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	v := connections{Items: map[string]connection{"board": {Tools: []connector.Tool{{Name: "status", Digest: "v1"}}, Allowed: map[string]bool{"status": true}, Reads: map[string]bool{"status": true}}}}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetSystemState(ctx, connectionsKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	var picked domain.Profile
	picked.Tools = []domain.ProfileTool{{Service: "board", Tool: "status", Digest: "v1"}}
	rows := map[string][]string{"none": groupTools(ctx, h, domain.Profile{}), "service": groupTools(ctx, h, picked)}
	idx, err := sag2.Open(ctx, filepath.Join(t.TempDir(), "kb.db"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	h.gateway.SetSAG2(idx)
	rows["kb"], rows["both"] = groupTools(ctx, h, domain.Profile{}), groupTools(ctx, h, picked)
	checkBuiltinGolden(t, "groups", rows)
}
