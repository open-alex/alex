package connector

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

func TestPinnedDescriptionAndParameters(t *testing.T) {
	dir := t.TempDir()
	const configured = "fixture-value-only"
	t.Setenv("FIXTURE_ACCESS", configured)
	var variant atomic.Int32
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		s := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
		description := strings.Repeat("查", 1000) + "a"
		typ := "string"
		switch variant.Load() {
		case 1:
			description = strings.Repeat("查", 1000) + "b"
		case 2:
			typ = "integer"
		case 3:
			description = "Uses Bearer authentication"
		case 4:
			description = "Uses Bearer authorization"
		case 5:
			description = strings.Repeat("查", 1001) + configured
		case 6:
			description = strings.Repeat("查", 990) + "ghp_" + strings.Repeat("a", 32)
		}
		s.AddTool(&mcp.Tool{Name: "read", Description: description, InputSchema: map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": typ}}}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return nil, nil })
		return s
	}, nil))
	defer srv.Close()
	config := `{"fixture":{"url":"` + srv.URL + `","bearer_token_env_var":"FIXTURE_ACCESS"}}`
	if err := os.WriteFile(filepath.Join(dir, "connectors.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	ref, err := Parse(`{"mcpServers":` + config + "}")
	if err != nil {
		t.Fatal(err)
	}
	list := func() Result { return Run(t.Context(), dir, Request{Ref: ref}) }
	first := list()
	if len(first.Tools) != 1 || first.Tools[0].Description == nil || *first.Tools[0].Description != strings.Repeat("查", 1000) {
		t.Fatal("wrong description preview", first.Error)
	}
	for _, v := range []int32{1, 2} {
		variant.Store(v)
		if next := list(); len(next.Tools) != 1 || next.Tools[0].Digest == first.Tools[0].Digest {
			t.Fatal("change did not affect pin", v, next.Error)
		}
	}
	var pin string
	for _, v := range []int32{3, 4, 6} {
		variant.Store(v)
		result := list()
		if result.Error != "" || len(result.Tools) != 1 || result.Tools[0].Description == nil {
			t.Fatalf("generic pattern blocked inspection: %v", result.Error)
		}
		desc := *result.Tools[0].Description
		if !strings.Contains(desc, "[REDACTED]") || strings.Contains(desc, "ghp_") || strings.Contains(desc, "Bearer") {
			t.Fatal("unmasked description")
		}
		if result.Tools[0].Digest == pin {
			t.Fatal("masked text used for pinning")
		}
		pin = result.Tools[0].Digest
	}
	variant.Store(5)
	if result := list(); result.Error == "" || len(result.Tools) != 0 || strings.Contains(result.Error, configured) {
		t.Fatal("configured secret in description did not fail closed")
	}
}

func TestToolSchemaDecodedSecrets(t *testing.T) {
	const secret = "fixture&<value>\""
	t.Setenv("TEST_AUTH", secret)
	for _, key := range []bool{false, true} {
		schema := map[string]any{"type": "object", "examples": []any{map[string]any{"text": secret}}}
		if key {
			schema = map[string]any{"type": "object", "properties": map[string]any{secret: map[string]any{"type": "string"}}}
		}
		srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
			s := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
			s.AddTool(&mcp.Tool{Name: "read", InputSchema: schema}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) { return nil, nil })
			return s
		}, nil))
		ep := Endpoint{URL: srv.URL, Bearer: "TEST_AUTH"}
		ref, err := ep.ref("demo")
		if err != nil {
			t.Fatal(err)
		}
		result := RunEndpoint(t.Context(), ep, Request{Ref: ref}, nil)
		srv.Close()
		if len(result.Tools) != 0 || !strings.Contains(result.Error, "敏感信息") {
			t.Errorf("credential not rejected in decoded schema (key=%v)", key)
		}
	}
}
