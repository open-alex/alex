package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/mcpshim"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
)

type parcelFixture struct {
	h                     *Hub
	cmd                   protocol.DispatchCommandParams
	sock                  string
	changed               atomic.Bool
	reads, writes, direct atomic.Int32
}

func parcels(t *testing.T) *parcelFixture {
	t.Helper()
	h, turns := ownerSite(t)
	f := &parcelFixture{h: h}
	ctx := t.Context()
	server := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		s := mcp.NewServer(&mcp.Implementation{Name: "parcels", Version: "1"}, nil)
		for _, name := range []string{"track_parcel", "redirect_parcel", "hidden"} {
			desc := "查询快递包裹的物流进度和取件码。Track parcel delivery and pickup code."
			if name == "redirect_parcel" {
				desc = "修改快递投递地址"
			}
			if f.changed.Load() {
				desc += " Changed."
			}
			s.AddTool(&mcp.Tool{Name: name, Description: desc, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: name == "redirect_parcel"},
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{"number": map[string]any{"type": "string", "description": "快递单号"}}, "required": []string{"number"}}},
				func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					if name == "track_parcel" {
						f.reads.Add(1)
					} else {
						f.writes.Add(1)
					}
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "Parcel at parcel locker. Pickup code 827391."}}}, nil
				})
		}
		return s
	}, nil))
	t.Cleanup(server.Close)
	config := `{"express":{"url":"` + server.URL + `"}}`
	if err := os.WriteFile(filepath.Join(h.cfg.HomeDir, "connectors.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	var v connections
	act := func(action, tool string, read bool) {
		t.Helper()
		a := connectionAction{Action: action, Tool: tool, Name: "express", ReadOnly: read, Revision: v.Revision, Config: `{"mcpServers":` + config + "}"}
		if tool != "" {
			a.Digest = v.Items[a.Name].tool(tool).Digest
		}
		w := webCall(t, h, "POST", "/api/v1/settings/connectors", a, viaDomain)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal(action, w.Code, w.Body.String())
		}
	}
	act("import", "", false)
	act("inspect", "", false)
	review := v.Items["express"].tool("track_parcel")
	if review == nil || review.Description == nil || !strings.Contains(*review.Description, "查询快递") || !strings.Contains(string(review.Schema), "快递单号") {
		t.Fatal("missing review details")
	}
	if externalRevision(ctx, h, domain.HarnessCC, true) != 0 {
		t.Fatal("unreviewed tools attached")
	}
	act("grant", "track_parcel", true)
	act("grant", "redirect_parcel", false)
	if externalRevision(ctx, h, domain.HarnessCC, true) == 0 || externalRevision(ctx, h, domain.HarnessCodex, false) != 0 || externalRevision(ctx, h, domain.HarnessPi, true) != 0 {
		t.Fatal("wrong executor or identity")
	}
	ownerEntries["域名"](t, h, "", "帮我查一下快递")
	f.cmd = nextDispatch(t, turns)
	if f.cmd.ExtRevision != v.Revision {
		t.Fatalf("external revision %d, want %d", f.cmd.ExtRevision, v.Revision)
	}
	sock, err := node.ShortSocketPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.sock = sock
	uds, err := node.StartUDSServer(ctx, sock, func(ctx context.Context, r protocol.MCPProxyRequest) protocol.MCPProxyResponse {
		r.NodeID = "nod_test"
		resp := h.gateway.Handle(ctx, r)
		var a connectorArgs
		if r.ToolName == "alex_extension_call" && json.Unmarshal(r.Arguments, &a) == nil && a.Direct && resp.Allowed {
			f.direct.Add(1)
		}
		return resp
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = uds.Close() })
	return f
}

func TestExternalToolsThroughGateway(t *testing.T) {
	f := parcels(t)
	ctx, h := t.Context(), f.h
	run := func(input string) string {
		t.Helper()
		var out bytes.Buffer
		if err := mcpshim.ServeExternal(ctx, strings.NewReader(input), &out, f.sock, f.cmd.SessionID); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	info := run("{\"id\":1,\"method\":\"initialize\"}\n{\"id\":2,\"method\":\"tools/list\"}\n")
	for _, want := range []string{"alex_ext", "instructions", "express (", "express__track_parcel", "express__redirect_parcel", "查询快递", "inputSchema", "快递单号"} {
		if !strings.Contains(info, want) {
			t.Fatalf("missing %s: %s", want, info)
		}
	}
	for _, bad := range []string{"alwaysLoad", "hidden", "Digest", "alex_extension_call", "alex_ping"} {
		if strings.Contains(info, bad) {
			t.Fatal(info)
		}
	}
	if n := rows(t, h, "SELECT count(*) FROM tool_runs WHERE tool='alex_extension_list'"); n != 0 {
		t.Fatalf("startup wrote %d catalog steps", n)
	}
	explicit := h.gateway.Handle(ctx, protocol.MCPProxyRequest{SessionID: f.cmd.SessionID, NodeID: "nod_test", ToolName: "alex_extension_list", Arguments: json.RawMessage(`{"extension_catalog":true}`)})
	if !explicit.Allowed {
		t.Fatal(explicit.Reason)
	}
	use := func(name, number string) string {
		return run(`{"id":3,"method":"tools/call","params":{"name":"express__` + name + `","arguments":{"number":"` + number + `"}}}`)
	}
	if got := use("track_parcel", "ABC"); !strings.Contains(got, "827391") || f.direct.Load() != 1 {
		t.Fatal(got)
	}
	if got := use("track_parcel", "ghp_"+strings.Repeat("a", 32)); !strings.Contains(got, "ALEX_POLICY_DENIED") || f.reads.Load() != 1 {
		t.Fatal(got)
	}
	v, _ := h.connections(ctx)
	c := v.Items["express"]
	legacy := func(tool string) protocol.MCPProxyResponse {
		args, _ := json.Marshal(connectorArgs{Service: "express", Tool: tool, Digest: v.pin(c, c.tool(tool)), RequestID: tool, Arguments: map[string]any{"number": "ABC"}})
		return h.gateway.Handle(ctx, protocol.MCPProxyRequest{SessionID: f.cmd.SessionID, NodeID: "nod_test", ToolName: "alex_extension_call", Arguments: args})
	}
	if res := legacy("track_parcel"); !res.Allowed || f.reads.Load() != 2 {
		t.Fatal(res)
	}
	if got := use("redirect_parcel", "ABC"); !strings.Contains(got, "pending_approval") || f.writes.Load() != 0 {
		t.Fatal(got)
	}
	pending, err := h.store.ListApprovals(ctx, string(domain.ApprovalPending))
	if err != nil || len(pending) != 1 {
		t.Fatal(pending, err)
	}
	if err = h.store.ResolveApproval(ctx, pending[0].ID, domain.ApprovalApproved, "owner"); err != nil {
		t.Fatal(err)
	}
	if got := use("redirect_parcel", "XYZ"); !strings.Contains(got, "pending_approval") || f.writes.Load() != 0 {
		t.Fatal(got)
	}
	if got := use("redirect_parcel", "ABC"); !strings.Contains(got, "827391") || f.writes.Load() != 1 {
		t.Fatal(got)
	}
	if got := use("redirect_parcel", "ABC"); !strings.Contains(got, "pending_approval") || f.writes.Load() != 1 {
		t.Fatal(got)
	}
	if res := legacy("redirect_parcel"); !res.NeedsAsk {
		t.Fatal(res)
	}
	f.changed.Store(true)
	if got := use("track_parcel", "ABC"); !strings.Contains(got, "ALEX_POLICY_DENIED") || f.reads.Load() != 2 {
		t.Fatal(got)
	}
	if got := run(`{"id":2,"method":"tools/list"}`); strings.Contains(got, "track_parcel") {
		t.Fatal(got)
	}
	if res := legacy("track_parcel"); res.Allowed || res.NeedsAsk {
		t.Fatal("stale grant still accepted", res)
	}
	current, err := h.connections(ctx)
	if err != nil || current.Items["express"].tool("track_parcel").Description != nil {
		t.Fatal("stale definition can be granted again", err)
	}
	runs, err := h.store.ListToolRunsBySession(ctx, f.cmd.SessionID, 100)
	if err != nil {
		t.Fatal(err)
	}
	var lists int
	counts := map[string]int{}
	for _, r := range toolRunsShown(runs) {
		switch r.Tool {
		case "alex_extension_list":
			lists++
			if !r.IsInternal || r.OutputPreview != "" || r.InputPreview != "" {
				t.Fatal("unexpected list preview", r)
			}
		case "alex_extension_call":
			if r.IsInternal || r.OutputPreview != "" || r.Output != "" || r.DisplayName == "" {
				t.Fatal("unexpected call step", r)
			}
			counts[r.Target+" "+r.Status+" "+r.InputPreview]++
		}
	}
	if lists != 1 {
		t.Fatalf("got %d list steps, want only the explicit list call", lists)
	}
	want := map[string]int{
		`express/track_parcel ok {"number":"ABC"}`:             2,
		`express/track_parcel refused {"number":"[REDACTED]"}`: 1,
		`express/track_parcel refused {"number":"ABC"}`:        1,
		`express/track_parcel error {"number":"ABC"}`:          1,
		`express/redirect_parcel pending {"number":"ABC"}`:     3,
		`express/redirect_parcel pending {"number":"XYZ"}`:     1,
		`express/redirect_parcel ok {"number":"ABC"}`:          1,
	}
	if !maps.Equal(counts, want) {
		t.Fatalf("wrong external audit: %v", counts)
	}
}

func TestOldConnectionNeedsReview(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	old := connections{Revision: 2, Items: map[string]connection{"docs": {Allowed: map[string]bool{"read": true}, Tools: []connector.Tool{{Name: "read", Digest: "old", ReadOnly: true}}}}}
	raw, _ := json.Marshal(old)
	if err := h.store.SetSystemState(ctx, connectionsKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	if externalRevision(ctx, h, domain.HarnessCodex, true) != 0 {
		t.Fatal("old grant exposed")
	}
	if _, err := h.changeConnection(ctx, connectionAction{Action: "grant", Name: "docs", Tool: "read", Digest: "old", Revision: 2}); err == nil {
		t.Fatal("granted without inspection")
	}
}

func TestExternalAuditOnRefusal(t *testing.T) {
	f := parcels(t)
	events, stop := f.h.bus.Subscribe()
	defer stop()
	args, _ := json.Marshal(connectorArgs{Service: "express", Tool: "track_parcel", Digest: "stale", Direct: true,
		Arguments: map[string]any{"nested": map[string]string{"password": "not-for-the-log"}, "query": strings.Repeat("字", 2200) + "unseen"}})
	res := f.h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: f.cmd.SessionID, NodeID: "nod_test", ToolName: "alex_extension_call", Arguments: args, ExtensionCatalog: true})
	if res.Allowed || res.NeedsAsk {
		t.Fatal("ran refused tool")
	}
	for {
		select {
		case ev := <-events:
			if ev.Type != protocol.EventToolCompleted {
				continue
			}
			p := ev.Payload.(map[string]any)
			r := p["tool_run"].(domain.ToolRun)
			if p["is_internal"] != false || r.Status != "refused" || r.Target != "express/track_parcel" || r.OutputPreview != "" || len(r.InputPreview) > 4120 || !strings.Contains(r.InputPreview, "[REDACTED]") || !strings.HasSuffix(r.InputPreview, "...[clipped]") || strings.Contains(r.InputPreview, "not-for-the-log") || strings.Contains(r.InputPreview, "unseen") {
				t.Fatal("unsafe or hidden audit step")
			}
			return
		default:
			t.Fatal("missing external call event")
		}
	}
}
