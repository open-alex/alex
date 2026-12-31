package larkarchive

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestReadOnlyFeed(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	t.Setenv("TEST_ARCHIVE_READER", "synthetic")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("missing reader")
			return
		}
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer func() { _ = c.CloseNow() }()
		for {
			var req struct {
				ID     int
				Method string
				Params map[string]any
			}
			if wsjson.Read(r.Context(), c, &req) != nil {
				return
			}
			var result any
			switch req.Method {
			case "hello":
				result = map[string]any{"protocol": "openlark/0", "account": map[string]any{"tenant": map[string]string{"id": "tenant"}, "user": map[string]string{"id": "owner"}, "session": "ok"}, "scopes": []string{"messages.read", "calendar.read", "docs.read"}, "features": []string{"changes.v1"}}
			case "calendar.events.list":
				result = json.RawMessage(`{"events":[]}`)
			case "messages.history":
				result = json.RawMessage(`{"items":[{"id":"hist","chat":"room","sender":{"id":"peer","kind":"user"},"content":{"text":"old question"},"created_ms":` + fmt.Sprint(time.Now().Add(-time.Hour).UnixMilli()) + `}]}`)
			case "docs.meta":
				result = json.RawMessage(`{"authority":{"copy":true,"export":true}}`)
			case "docs.read":
				result = json.RawMessage(`{"token":"approved","title":"note","content":"allowed body","revision":"v1"}`)
			case "docs.recent":
				result = json.RawMessage(`{"items":[{"token":"doc","readable":true,"title":"Schedule"}]}`)
			case "changes.subscribe":
				if req.Params["from_head"] == true {
					result = map[string]int{"after": 42, "head": 42}
				} else {
					if req.Params["after"] != float64(42) {
						t.Error(req.Params)
					}
					result = map[string]int{"after": 42, "head": 47}
				}
			default:
				t.Error("unexpected operation", req.Method)
				return
			}
			if wsjson.Write(r.Context(), c, map[string]any{"id": req.ID, "result": result}) != nil {
				return
			}
			if req.Method == "changes.subscribe" && req.Params["after"] != nil {
				msg := json.RawMessage(`{"method":"changes.batch","params":{"items":[
     {"seq":43,"kind":"message","op":"upsert","message":{"id":"m","chat":"room","sender":{"id":"peer","kind":"user"},"content":{"text":"question"},"created_ms":42}},
     {"seq":44,"kind":"message","op":"upsert","mine":true,"message":{"id":"mine","chat":"room","sender":{"id":"owner","kind":"user"},"content":{"text":"answer"},"created_ms":43}},
     {"seq":45,"kind":"message","op":"upsert","message":{"id":"other","chat":"skip","sender":{"id":"peer"},"content":{"text":"excluded"}}},
     {"seq":46,"kind":"calendar","object_id":"event/1","event":{"title":"review"}},
     {"seq":47,"kind":"message","op":"recall","chat":"room","message_id":"m"}
    ]}}`)
				_ = wsjson.Write(r.Context(), c, msg)
			}
		}
	}))
	defer srv.Close()
	s := Config{Binding: Binding{Name: "work", Tenant: "tenant", Account: "owner", Provider: "openlark", Calendar: true, Documents: true, HistoryDays: 2, DocIDs: []string{"approved"}, Chats: []string{"room"}, Exclude: []string{"skip"}}, URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/v0/agent", TokenEnv: "TEST_ARCHIVE_READER"}
	write := func() {
		b, _ := json.Marshal([]Config{s})
		if e := os.WriteFile(filepath.Join(dir, "feishu-sources.json"), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	write()
	preview, e := Read(ctx, dir, Request{Name: "work"}, nil)
	if e != nil || len(preview.Records) != 0 || preview.Binding.Pin == "" {
		t.Fatal(preview, e)
	}
	q := Request{Name: "work", Pin: preview.Binding.Pin}
	first, e := Read(ctx, dir, q, nil)
	if e != nil || first.Next == "" || len(first.Records) != 2 || !first.Records[0].Metadata || !strings.Contains(first.Records[1].Text, "allowed body") {
		t.Fatal(first, e)
	}
	q.Cursor = first.Next
	p, e := Read(ctx, dir, q, nil)
	if e != nil || p.Gap || p.Next == q.Cursor || len(p.Records) != 5 || p.Records[0].Live || !p.Records[1].Incoming || p.Records[2].Incoming || p.Records[3].Kind != "calendar" || !p.Records[4].Deleted {
		t.Fatal(p, e)
	}
	s.Account = "changed"
	write()
	if _, e = Read(ctx, dir, q, nil); e == nil {
		t.Fatal("accepted altered source")
	}
	if _, e = Read(ctx, dir, Request{Name: "work"}, nil); e == nil {
		t.Fatal("accepted another user")
	}
}
func TestArchiveExcludesBeforeTransfer(t *testing.T) {
	dir := t.TempDir()
	cfg := `[{"Name":"work","Provider":"larkagentx","Account":"1","Tenant":"2","Chats":["allowed"],"Exclude":["allowed"],"Service":"s","Definition":"d","ToolDigest":"x"}]`
	if e := os.WriteFile(filepath.Join(dir, "feishu-sources.json"), []byte(cfg), 0600); e != nil {
		t.Fatal(e)
	}
	read := func(context.Context, Config, string) (Page, error) {
		return Page{Records: []Record{{Kind: "message", Chat: "allowed"}, {Kind: "message", Chat: "unknown"}, {Kind: "calendar"}, {Kind: "document"}}}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	p, e := Read(ctx, dir, Request{Name: "work"}, read)
	if e != nil {
		t.Fatal(e)
	}
	p, e = Read(ctx, dir, Request{Name: "work", Pin: p.Binding.Pin}, read)
	if e != nil || len(p.Records) != 0 {
		t.Fatal(e, p)
	}
}
