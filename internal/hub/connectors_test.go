package hub

import (
	"context"
	"encoding/json"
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
)

func TestConnectionScopeAndRevisions(t *testing.T) {
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	ctx := t.Context()
	var calls atomic.Int32
	var changed atomic.Bool
	server := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		s := mcp.NewServer(&mcp.Implementation{Name: "source", Version: "1"}, nil)
		desc := "first"
		if changed.Load() {
			desc = "updated"
		}
		s.AddTool(&mcp.Tool{Name: "news", Description: desc, InputSchema: map[string]any{"type": "object"}, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			calls.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "monday meeting"}}}, nil
		})
		return s
	}, nil))
	defer server.Close()
	config := `{"fixture":{"url":"` + server.URL + `"}}`
	if e := os.WriteFile(filepath.Join(h.cfg.HomeDir, "connectors.json"), []byte(config), 0600); e != nil {
		t.Fatal(e)
	}
	var v connections
	act := func(action, tool string) {
		t.Helper()
		var e error
		digest := ""
		if action == "grant" {
			digest = v.Items["fixture"].tool(tool).Digest
		}
		v, e = h.changeConnection(ctx, connectionAction{Revision: v.Revision, Config: `{"mcpServers":` + config + "}", Name: "fixture", Tool: tool, Action: action, Digest: digest, ReadOnly: true})
		if e != nil {
			t.Fatal(action, e)
		}
	}
	act("import", "")
	act("inspect", "")
	if calls.Load() != 0 || len(v.Items["fixture"].Allowed) > 0 {
		t.Fatal("draft ran")
	}
	act("grant", "news")
	act("sync", "news")
	act("sync", "news")
	if v.Revision != 4 || len(v.Items["fixture"].Sources) != 1 {
		t.Fatal("duplicate revision")
	}
	session := domain.Session{ID: "qa"}
	if _, e := h.extension(ctx, session, true, nil); e == nil || len(h.externalSources(ctx, session, "meeting")) != 0 {
		t.Fatal("wrong identity")
	}
	h.turnPrompt[session.ID] = turnInput{extensionOwner: true}
	if len(h.externalSources(ctx, session, "meeting")) != 1 {
		t.Fatal("missing revision")
	}
	list, e := h.extension(ctx, session, true, nil)
	if e != nil {
		t.Fatal(e)
	}
	a := connectorArgs{RequestID: "qa", Service: "fixture", Tool: "news", Digest: list.(map[string][]connector.Tool)["fixture"][0].Digest}
	raw, _ := json.Marshal(a)
	if _, e = h.extension(ctx, session, false, raw); e != nil {
		t.Fatal(e)
	}
	if _, e = h.extension(ctx, session, false, raw); e == nil || calls.Load() != 3 {
		t.Fatal("duplicate execution")
	}
	if !grantArgsMatch("alex_extension_call", raw, raw) || grantArgsMatch("alex_extension_call", raw, []byte(strings.Replace(string(raw), "news", "other", 1))) {
		t.Fatal("grant mismatch")
	}
	act("pause", "")
	if len(h.externalSources(ctx, session, "meeting")) != 0 {
		t.Fatal("paused knowledge recalled")
	}
	hidden, e := h.extension(ctx, session, true, nil)
	if e != nil || len(hidden.(map[string][]connector.Tool)) != 0 {
		t.Fatal("paused tools exposed")
	}
	if _, e = h.extension(ctx, session, false, raw); e == nil {
		t.Fatal("paused tool invoked")
	}
	act("resume", "")
	if len(h.externalSources(ctx, session, "meeting")) != 1 {
		t.Fatal("resume lost authorization")
	}
	act("revoke", "news")
	if len(h.externalSources(ctx, session, "meeting")) > 0 {
		t.Fatal("revoked knowledge recalled")
	}
	act("grant", "news")
	act("sync", "news")
	changed.Store(true)
	act("inspect", "")
	if v.Items["fixture"].Allowed["news"] || len(h.externalSources(ctx, session, "meeting")) > 0 {
		t.Fatal("changed tool still active")
	}
	server.Close()
	if _, e = h.changeConnection(ctx, connectionAction{Action: "inspect", Name: "fixture", Revision: v.Revision}); e == nil {
		t.Fatal("offline")
	}
}
