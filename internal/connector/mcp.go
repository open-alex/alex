// Package connector implements pinned MCP connections. A browser can name
// an endpoint, but only an executor-local grant can supply its transport.
package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
	"github.com/pelletier/go-toml/v2"
)

const Method = "node.connector"

// Leave time at each hop for a final receipt, especially after writes.
const (
	executionTimeout = 12 * time.Second
	RPCTimeout       = executionTimeout + 3*time.Second
	ProxyTimeout     = RPCTimeout + 5*time.Second
)

var valid = regexp.MustCompile("^[a-zA-Z0-9_.-]{1,64}$")
var envName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]*$")

type Endpoint struct {
	Command string   `json:"command" toml:"command"`
	Args    []string `json:"args" toml:"args"`
	URL     string   `json:"url" toml:"url"`
	Bearer  string   `json:"bearer_token_env_var" toml:"bearer_token_env_var"`
	Env     []string `json:"env_vars" toml:"env_vars"`
	Type    string   `json:"type" toml:"type"`
}
type Ref struct{ Name, Kind, Pin string }
type Tool struct {
	Name, Digest string
	Description  *string // nil on older devices that did not report descriptions
	Schema       json.RawMessage
	ReadOnly     bool
}
type Request struct {
	Ref          Ref
	Tool, Digest string
	Args         map[string]any
}
type Result struct {
	Tools       []Tool
	Text, Error string
	Changed     bool
}

func hash(v any) string { b, _ := json.Marshal(v); return domain.ComputeHash(string(b)) }
func (e Endpoint) ref(name string) (Ref, error) {
	bad := say.Errorf("请指定单个服务，移除内嵌凭据、查询串和未支持的启动选项")
	if !valid.MatchString(name) || (e.URL == "") == (e.Command == "") {
		return Ref{}, bad
	}
	kind := "stdio"
	if e.URL != "" {
		u, err := url.Parse(e.URL)
		if err != nil || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || len(e.Args)+len(e.Env) > 0 || (u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "127.0.0.1" && u.Hostname() != "::1")) {
			return Ref{}, bad
		}
		kind = "http"
	} else if e.Bearer != "" {
		return Ref{}, bad
	}
	if e.Type != "" && e.Type != kind && (kind != "http" || e.Type != "streamable-http") {
		return Ref{}, bad
	}
	e.Type = kind
	return Ref{name, kind, hash(e)}, nil
}
func Parse(raw string) (Ref, error) {
	var file struct {
		JSON map[string]Endpoint `json:"mcpServers" toml:"-"`
		TOML map[string]Endpoint `json:"-" toml:"mcp_servers"`
	}
	err := say.Errorf("请用 JSON 或 TOML 只导入一个服务。密钥请改为环境变量名")
	if strings.HasPrefix(strings.TrimSpace(raw), "{") {
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		if !json.Valid([]byte(raw)) || dec.Decode(&file) != nil {
			return Ref{}, err
		}
	} else if toml.NewDecoder(strings.NewReader(raw)).DisallowUnknownFields().Decode(&file) != nil {
		return Ref{}, err
	}
	if len(file.JSON)+len(file.TOML) != 1 {
		return Ref{}, err
	}
	entries := file.JSON
	if len(entries) == 0 {
		entries = file.TOML
	}
	for name, e := range entries {
		// Apply the same checks after decoding either format. Never retain or
		// echo a value pasted in a field intended for an environment name.
		if e.Bearer != "" && !envName.MatchString(e.Bearer) {
			return Ref{}, err
		}
		for _, key := range e.Env {
			if !envName.MatchString(key) {
				return Ref{}, err
			}
		}
		encoded, _ := json.Marshal(e)
		if store.RedactAndBoundPreview(name, len(name)) != name || store.RedactAndBoundPreview(string(encoded), len(encoded)) != string(encoded) {
			return Ref{}, err
		}
		return e.ref(name)
	}
	return Ref{}, err
}

type authTransport string

func (t authTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t != "" {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+string(t))
	}
	return http.DefaultTransport.RoundTrip(r)
}
func Run(parent context.Context, dir string, q Request) Result {
	fail := func(s string) Result { return Result{Error: s} }
	if !filepath.IsAbs(dir) {
		return fail(say.T("执行端尚未配置 connectors.json 授权"))
	}
	data, err := os.ReadFile(filepath.Join(dir, "connectors.json"))
	var grants map[string]Endpoint
	if dir == "" || err != nil || json.Unmarshal(data, &grants) != nil {
		return fail(say.T("执行端尚未配置 connectors.json 授权"))
	}
	return RunEndpoint(parent, grants[q.Ref.Name], q, nil)
}

// Walk JSON tokens so escapes in property names and nested values cannot
// hide a credential. A serialized search also matches JSON punctuation.
func safeSchema(raw []byte, safe func(string) bool) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		token, err := dec.Token()
		if err != nil {
			return err == io.EOF && len(raw) > 0
		}
		if s, ok := token.(string); ok && !safe(s) {
			return false
		}
	}
}

// Runtime is supplied only for plugins. Never fall back to host variables
// for missing plugin inputs. The pin covers the reviewed, stable paths.
type Runtime struct {
	Installed, Work string
	Values, Secrets map[string]string
}

func RunEndpoint(parent context.Context, ep Endpoint, q Request, runtime *Runtime) Result {
	fail := func(s string) Result { return Result{Error: s} }
	ref, err := ep.ref(q.Ref.Name)
	if err != nil || ref != q.Ref {
		return fail(say.T("连接与本机授权不符"))
	}
	ctx, cancel := context.WithTimeout(parent, executionTimeout)
	defer cancel()
	secrets := []string{}
	containsSecret := func(s string) bool {
		for _, v := range secrets {
			if strings.Contains(s, v) {
				return true
			}
		}
		return false
	}
	safe := func(s string) bool {
		return !containsSecret(s) && store.RedactAndBoundPreview(s, len(s)) == s
	}
	var tr mcp.Transport
	if ref.Kind == "http" {
		token := ""
		if ep.Bearer != "" {
			if runtime != nil {
				return fail(say.T("缺少凭据引用"))
			}
			token = os.Getenv(ep.Bearer)
			if token == "" {
				return fail(say.T("缺少凭据引用"))
			}
			secrets = append(secrets, token)
		}
		tr = &mcp.StreamableClientTransport{Endpoint: ep.URL, HTTPClient: &http.Client{Timeout: executionTimeout, Transport: authTransport(token), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, MaxRetries: -1, DisableStandaloneSSE: true, MaxEventSize: 1 << 20}
	} else {
		if !filepath.IsAbs(ep.Command) {
			return fail(say.T("请使用已授权程序的绝对路径"))
		}
		tmp, e := os.MkdirTemp("", "alex-mcp-")
		if e != nil {
			return fail(say.T("临时工作区不可用"))
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		if runtime != nil && runtime.Installed != "" {
			rebase := func(s string) string { return strings.ReplaceAll(s, runtime.Installed, runtime.Work) }
			ep.Command = rebase(ep.Command)
			ep.Args = slices.Clone(ep.Args)
			for i, arg := range ep.Args {
				ep.Args[i] = rebase(arg)
			}
		}
		cmd := exec.CommandContext(ctx, ep.Command, ep.Args...)
		cmd.Dir = tmp
		search := "/usr/bin:/bin"
		if runtime != nil {
			search = filepath.Dir(ep.Command) + ":" + search
		}
		cmd.Env = []string{"HOME=" + tmp, "PATH=" + search, "TMPDIR=" + tmp}
		for _, key := range ep.Env {
			var v string
			sensitive := true
			if runtime == nil {
				v = os.Getenv(key)
			} else {
				v, sensitive = runtime.Secrets[key]
				if !sensitive {
					v = runtime.Values[key]
				}
			}
			if v == "" {
				return fail(say.T("缺少凭据引用"))
			}
			cmd.Env = append(cmd.Env, key+"="+v)
			if sensitive {
				secrets = append(secrets, v)
			}
		}
		tr = &mcp.CommandTransport{Command: cmd}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "Alex", Version: "1"}, nil)
	session, err := client.Connect(ctx, tr, nil)
	if err != nil {
		return fail(say.T("连接失败，请检查网络、凭据与程序"))
	}
	defer func() { _ = session.Close() }()
	out := Result{Tools: []Tool{}}
	var match *Tool
	seen := map[string]bool{}
	total := 0
	for t, e := range session.Tools(ctx, nil) {
		if e != nil || !valid.MatchString(t.Name) || seen[t.Name] || len(seen) >= 128 {
			return fail(say.T("工具清单不可用或超限"))
		}
		seen[t.Name] = true
		schema, _ := json.Marshal(t.InputSchema)
		// Pin the entire definition, including the suffix beyond the review preview.
		// Mask patterns before clipping so a credential straddling the limit
		// cannot leak a prefix. Actual device secrets always fail inspection.
		desc := []rune(protocol.Scrub(t.Description))
		preview := string(desc[:min(1000, len(desc))])
		total += len(schema) + len(preview)
		if total > 128<<10 || !safeSchema(schema, safe) || !safe(t.Name) || containsSecret(t.Description) {
			return fail(say.T("工具描述超限或包含敏感信息"))
		}
		tool := Tool{Name: t.Name, Digest: hash(t), Description: &preview, Schema: schema, ReadOnly: t.Annotations != nil && t.Annotations.ReadOnlyHint}
		out.Tools = append(out.Tools, tool)
		if t.Name == q.Tool && tool.Digest == q.Digest {
			match = &tool
		}
	}
	if q.Tool == "" {
		return out
	}
	if match == nil {
		return Result{Changed: true, Error: say.T("工具清单已变化，请重新检查并授权")}
	}
	var schema jsonschema.Schema
	if json.Unmarshal(match.Schema, &schema) != nil {
		return fail(say.T("工具参数模式无效"))
	}
	resolved, err := schema.Resolve(nil)
	if q.Args == nil {
		q.Args = map[string]any{}
	}
	if err != nil || resolved.Validate(q.Args) != nil {
		return fail(say.T("工具参数与清单不符"))
	}
	response, err := session.CallTool(ctx, &mcp.CallToolParams{Name: q.Tool, Arguments: q.Args})
	if err != nil || response.IsError {
		return fail(say.T("工具失败或结果未知，请先核对再操作"))
	}
	var parts []string
	for _, v := range response.Content {
		if t, ok := v.(*mcp.TextContent); ok {
			parts = append(parts, t.Text)
		}
	}
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	if text == "" || len(text) > 65536 || !safe(text) {
		return fail(say.T("结果为空、过长或含敏感信息，已拦截"))
	}
	return Result{Text: text}
}
