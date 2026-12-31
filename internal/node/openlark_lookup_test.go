package node

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/testprog"
)

// Optional contract test with the actual private MCP executable. Both
// clients use ephemeral test files and an isolated loopback gateway.
func TestOpenLarkMCPContract(t *testing.T) {
	command := os.Getenv("ALEX_TEST_OPENLARK_MCP")
	real := command != ""
	if !real {
		command = filepath.Join(t.TempDir(), "openlark-mcp")
		if e := testprog.WriteFile(command, []byte(mockOpenLarkMCP), 0700); e != nil {
			t.Fatal(e)
		}
	}
	bin, err := os.ReadFile(command)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(bin)
	var searches atomic.Int32
	now := time.Now().UnixMilli()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer simulated-only" || r.URL.Path != "/v0/agent" {
			t.Errorf("unexpected gateway request")
			return
		}
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer func() { _ = c.CloseNow() }()
		for {
			var q struct {
				ID     json.RawMessage
				Method string
				Params map[string]any
			}
			if wsjson.Read(r.Context(), c, &q) != nil {
				return
			}
			var result any
			switch q.Method {
			case "hello":
				result = json.RawMessage(`{"protocol":"openlark/0","account":{"tenant":{"id":"org"},"user":{"id":"me"},"session":"ok"},"features":["changes.v1","search.v1","im.v1"],"scopes":["messages.read","search.read"]}`)
			case "search.messages":
				searches.Add(1)
				if q.Params["chat"] != "11" || q.Params["query"] != "deadline" {
					t.Error("missing chat filter")
				}
				result = map[string]any{"items": []any{map[string]any{"chat": "11", "chat_name": "sample", "message": "41", "sender_name": "someone", "snippet": "stale"}, map[string]any{"chat": "11", "chat_name": "sample", "message": "42", "sender_name": "someone", "snippet": "deleted"}}}
			case "messages.get":
				id := q.Params["message"]
				result = map[string]any{"id": id, "chat": "11", "created_ms": now - 300, "recalled": id == "42", "content": map[string]string{"text": "verified deadline"}}
			default:
				t.Errorf("unexpected gateway method %s", q.Method)
				return
			}
			_ = wsjson.Write(r.Context(), c, map[string]any{"id": q.ID, "jsonrpc": "2.0", "result": result})
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	save := func(name string, v any) {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, name), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(dir, "test.token"), []byte("simulated-only"), 0600); e != nil {
		t.Fatal(e)
	}
	save("feishu-sources.json", []larkarchive.Config{{Binding: larkarchive.Binding{Name: "sample", Provider: "openlark", HistoryDays: 1, Chats: []string{"11"}}, URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/v0/agent", TokenFile: "test.token"}})
	save("openlark-readers.json", map[string]personalReader{"sample": {Command: command, SHA256: hex.EncodeToString(digest[:])}})
	p, e := larkarchive.Read(t.Context(), dir, larkarchive.Request{Name: "sample"}, nil)
	if e != nil {
		t.Fatal(e)
	}
	d := Daemon{cfg: DaemonConfig{NodeDir: dir}}
	q := larkarchive.Lookup{Name: "sample", Pin: p.Binding.Pin, Query: "deadline", Chat: "11", Since: now - 5000, Until: now, Limit: 5}
	v, e := d.onlineLookup(t.Context(), q)
	if e != nil {
		t.Fatalf("search count %d: %v", searches.Load(), e)
	}
	got := v.(larkarchive.LookupResult)
	if len(got.Records) != 1 || got.Records[0].Text != "verified deadline" || !got.Incomplete {
		t.Fatal(got)
	}
	before := searches.Load()
	if real && before != 1 {
		t.Fatal("expected one search request")
	}
	q.Chat = "22"
	if _, e = d.onlineLookup(t.Context(), q); e == nil || searches.Load() != before {
		t.Fatal("cross chat lookup")
	}
}

// Public CI can run the same protocol and privacy assertions without the
// private executable. The optional native run exercises its Gateway calls.
const mockOpenLarkMCP = `#!/usr/bin/env python3
import sys, json
for line in sys.stdin:
    q = json.loads(line)
    if 'id' not in q:
        continue
    method = q['method']
    if method == 'initialize':
        result = dict(protocolVersion=q['params']['protocolVersion'], capabilities={'tools':{}}, serverInfo={'name':'fixture','version':'1'})
    elif method == 'tools/list':
        result = dict(tools=[dict(name="lark_search_messages", annotations=dict(readOnlyHint=True), inputSchema=dict(type="object"))])
    elif method == 'tools/call':
        args = q['params']['arguments']
        assert q['params']['name']=='lark_search_messages' and args['chat']=='11' and args['query']=='deadline'
        assert args['start_ms'] < args['end_ms'] and args['limit']==5
        payload = dict(items=[dict(chat="11",message=i,snippet="not a verified body") for i in ["41","42"]])
        result = dict(content=[dict(type='text',text=json.dumps(payload))])
    else:
        print(json.dumps(dict(jsonrpc="2.0",id=q["id"],error=dict(code=-32601,message="method not found"))),flush=True)
        continue
    print(json.dumps(dict(jsonrpc='2.0',id=q['id'],result=result)), flush=True)
`
