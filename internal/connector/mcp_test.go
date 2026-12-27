package connector

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sample() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	s.AddTool(&mcp.Tool{Name: "read", InputSchema: map[string]any{"type": "object", "additionalProperties": false}, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		text := "revision-one"
		if strings.Contains(strings.Join(os.Args, " "), "^TestStdioPeer$") {
			if os.Getenv("FORBIDDEN") != "" {
				text = "leak"
			}
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
	})
	return s
}
func TestStdioPeer(t *testing.T) {
	if os.Getenv("CONNECTOR_CHILD") == "" {
		return
	}
	if err := sample().Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
func TestTransports(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return sample() }, nil))
	defer srv.Close()
	exe, _ := os.Executable()
	t.Setenv("CONNECTOR_CHILD", "isolated-child")
	t.Setenv("FORBIDDEN", "private")
	for _, ep := range []Endpoint{{URL: srv.URL}, {Command: exe, Args: []string{"-test.run=^TestStdioPeer$"}, Env: []string{"CONNECTOR_CHILD"}}} {
		b, _ := json.Marshal(map[string]Endpoint{"fixture": ep})
		if err := os.WriteFile(filepath.Join(dir, "connectors.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
		ref, err := Parse(`{"mcpServers":` + string(b) + "}")
		if err != nil {
			t.Fatal(err)
		}
		q := Request{Ref: ref}
		list := Run(ctx, dir, q)
		if len(list.Tools) != 1 || !list.Tools[0].ReadOnly {
			t.Fatal(ref.Kind, list)
		}
		q.Tool = "read"
		q.Digest = list.Tools[0].Digest
		if r := Run(ctx, dir, q); r.Text != "revision-one" {
			t.Fatal(r)
		}
		q.Args = map[string]any{"extra": "x"}
		if r := Run(ctx, dir, q); !strings.Contains(r.Error, "参数") {
			t.Fatal(r)
		}
		q.Digest = "old"
		if r := Run(ctx, dir, q); !strings.Contains(r.Error, "变化") {
			t.Fatal(r)
		}
	}
	ref, e := Parse("[mcp_servers.demo]\nurl='https://example.invalid/mcp'\nbearer_token_env_var='MISSING_TEST_KEY'")
	if e != nil || ref.Kind != "http" {
		t.Fatal(e)
	}
	if err := os.WriteFile(filepath.Join(dir, "connectors.json"), []byte(`{"demo":{"url":"https://example.invalid/mcp","bearer_token_env_var":"MISSING_TEST_KEY"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if r := Run(ctx, dir, Request{Ref: ref}); r.Error != "缺少凭据引用" {
		t.Fatal(r)
	}
	for _, bad := range []string{`{"mcpServers":{"demo":{"url":"https://user:secret@example.invalid"}}}`, `{"mcpServers":{"demo":{"url":"https://example.invalid","headers":{"authorization":"secret"}}}}`} {
		if _, e := Parse(bad); e == nil {
			t.Fatal("unsafe import")
		}
	}
}

// Both paste formats must enforce the same credential boundary as discovery.
// No actual values are needed to check the shapes of environment references.
func TestPasteKeepsOnlyNamedCredentialReferences(t *testing.T) {
	for _, raw := range []string{
		`{"mcpServers":{"docs":{"url":"https://example.invalid/docs","bearer_token_env_var":"KEY=sample"}}}`,
		"[mcp_servers.docs]\ncommand='tool'\nenv_vars=['KEY=sample']",
		`{"mcpServers":{"docs":{"url":"https://example.invalid/docs","bearer_token_env_var":"Bearer placeholder"}}}`,
	} {
		if _, err := Parse(raw); err == nil || strings.Contains(err.Error(), "sample") {
			t.Errorf("accepted or echoed an invalid credential reference: %v", err)
		}
	}
}
