package larkarchive

import (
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
)

// Journal positions are global: filtering can legally skip sequence numbers.
// Losing a reply must leave the committed position usable. A broken history
// endpoint must never keep the subscriber from seeing a recall.
func TestOpenLarkInterruptedSubscription(t *testing.T) {
	var subscriptions atomic.Int32
	var history atomic.Int32
	at := time.Now().UnixMilli()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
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
			respond := func(v any) { _ = wsjson.Write(r.Context(), c, map[string]any{"id": req.ID, "result": v}) } //nolint:contextcheck // the request's own
			switch req.Method {
			case "hello":
				respond(json.RawMessage(`{"protocol":"openlark/0","account":{"tenant":{"id":"org"},"user":{"id":"owner"},"session":"ok"},"features":["changes.v1"],"scopes":["messages.read"]}`))
			case "messages.history":
				history.Add(1)
				if req.Params["chat"] != "room" {
					t.Error("unapproved room")
				}
				return
			case "changes.subscribe":
				n := subscriptions.Add(1)
				if n == 1 {
					respond(map[string]int{"after": 40, "head": 40})
					continue
				}
				if req.Params["after"] != float64(40) {
					t.Errorf("unexpected recovery cursor %+v", req.Params)
				}
				respond(map[string]int{"after": 40, "head": 46})
				if n == 2 {
					return
				}
				_ = wsjson.Write(r.Context(), c, map[string]any{"method": "changes.batch", "params": map[string]any{"items": []any{
					map[string]any{"seq": 43, "kind": "message", "op": "upsert", "message": map[string]any{"id": "m", "chat": "room", "sender": map[string]string{"kind": "user", "id": "peer"}, "created_ms": at, "content": map[string]string{"text": "one"}}},
					map[string]any{"seq": 46, "kind": "message", "op": "recall", "chat": "room", "message_id": "m"},
				}}})
			default:
				t.Errorf("unexpected %s", req.Method)
				return
			}
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	t.Setenv("TEST_GATEWAY_KEY", "synthetic")
	raw, _ := json.Marshal([]Config{{Binding: Binding{Provider: "openlark", Name: "work", Chats: []string{"room"}, HistoryDays: 1}, URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/v0/agent", TokenEnv: "TEST_GATEWAY_KEY"}})
	if e := os.WriteFile(filepath.Join(dir, "feishu-sources.json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	q := Request{Name: "work"}
	read := func() (Page, error) { return Read(t.Context(), dir, q, nil) }
	p, e := read()
	if e != nil {
		t.Fatal(e)
	}
	q.Pin = p.Binding.Pin
	p, e = read()
	if e != nil {
		t.Fatal(e)
	}
	q.Cursor = p.Next
	q.Part = Changes
	if _, e = read(); e == nil {
		t.Fatal("interrupted batch committed")
	}
	p, e = read()
	if e != nil || history.Load() != 0 || len(p.Records) != 2 || !p.Records[1].Deleted || p.Gap {
		t.Fatalf("blocked by history or lost recall: %v %+v, history calls %d", e, p, history.Load())
	}
	replay, e := read()
	if e != nil || replay.Next != p.Next || len(replay.Records) != 2 {
		t.Fatal("uncommitted page cannot replay", e)
	}
}

func TestOpenLarkReplayFenceAndGap(t *testing.T) {
	s := Config{Binding: Binding{Account: "owner", Chats: []string{"a"}, HistoryDays: 1}}
	c := checkpoint{Seq: 8, Head: 15, ReplayTo: 12, Cut: 1, Checked: 2}
	entry := func(n uint64, chat, app string) change {
		raw, _ := json.Marshal(map[string]any{"seq": n, "op": "upsert", "kind": "message", "message": map[string]any{
			"id": "m", "chat": chat, "created_ms": 99, "from_app": app,
			"content": map[string]string{"text": "hello"}, "sender": map[string]string{"id": "peer", "kind": "user"},
		}})
		var v change
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	var first Page
	if err := c.apply(s, &first, []change{entry(8, "a", ""), entry(10, "a", ""), entry(12, "excluded", "")}); err != nil {
		t.Fatal(err)
	}
	if !first.More || first.Gap || len(first.Records) != 1 || first.Records[0].Live || c.Seq != 12 {
		t.Fatal(first, c)
	}
	var next Page
	if err := c.apply(s, &next, []change{entry(13, "a", ""), entry(15, "a", "app")}); err != nil {
		t.Fatal(err)
	}
	if next.Gap || next.More || !next.Records[0].Live || next.Records[1].Live {
		t.Fatal(next)
	}
	var lost Page
	if err := c.apply(s, &lost, []change{{Kind: "gap", Seq: 20, From: 16, To: 19}, entry(21, "a", "")}); err != nil {
		t.Fatal(err)
	}
	cov := c.coverage(s)
	if !lost.Gap || lost.Records[0].Live || cov.GapCount != 1 || cov.GapFrom != 16 || cov.GapTo != 19 || cov.LastCheck != 0 {
		t.Fatal(cov, lost)
	}
	var late Page
	if e := c.apply(s, &late, []change{{Kind: "message", Seq: 22, Op: "recall", Chat: "a", ID: "m"}}); e != nil || len(late.Records) != 1 || !late.Records[0].Deleted || c.coverage(s).GapCount != 1 {
		t.Fatal(late, e)
	}
	bad := []change{{Kind: "gap", Seq: 30, From: 32, To: 31}, {Kind: "gap", Seq: 35, From: 33, To: 36}}
	for _, b := range bad {
		if err := c.apply(s, &Page{}, []change{b}); err == nil {
			t.Fatal("malformed gap accepted")
		}
	}
}

func TestOpenLarkAuditRestartAndScope(t *testing.T) {
	now := time.Now().UnixMilli()
	var history atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer func() { _ = c.CloseNow() }()
		for {
			var q struct {
				ID     int
				Method string
				Params map[string]any
			}
			if wsjson.Read(r.Context(), c, &q) != nil {
				return
			}
			var result any
			switch q.Method {
			case "hello":
				result = json.RawMessage(`{"protocol":"openlark/0","account":{"tenant":{"id":"tenant"},"user":{"id":"owner"},"session":"ok"},"features":["changes.v1"],"scopes":["messages.read"]}`)
			case "messages.history":
				if q.Params["chat"] != "approved" {
					t.Error("excluded chat requested")
					return
				}
				history.Add(1)
				msg := func(key string, when int64) any {
					return map[string]any{"chat": "approved", "id": key, "sender": map[string]string{"kind": "user", "id": "peer"}, "created_ms": when, "content": map[string]string{"text": "historical"}}
				}
				switch q.Params["before"] {
				case nil:
					result = map[string]any{"items": []any{msg("newer", now-50)}, "prev": "older"}
				case "older":
					result = map[string]any{"items": []any{msg("before-consent", now-50000), msg("missed", now-3000)}}
				default:
					t.Error("wrong history cursor")
					return
				}
			default:
				t.Errorf("unrelated operation %s", q.Method)
				return
			}
			_ = wsjson.Write(r.Context(), c, map[string]any{"id": q.ID, "result": result})
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	t.Setenv("TEST_SOURCE_KEY", "synthetic")
	raw, _ := json.Marshal([]Config{{Binding: Binding{Name: "source", Provider: "openlark", HistoryDays: 1, Chats: []string{"denied", "approved"}, Exclude: []string{"denied"}}, URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/v0/agent", TokenEnv: "TEST_SOURCE_KEY"}})
	if err := os.WriteFile(filepath.Join(dir, "feishu-sources.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	preview, err := Read(t.Context(), dir, Request{Name: "source"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a durable cursor left behind by the subscription and the
	// independent initial import. A repair cannot consume either position.
	raw, _ = json.Marshal(checkpoint{Seq: 50, Head: 57, Cut: now - 10000, Before: "initial", Lost: &lostRange{From: 35, To: 49, Count: 1}})
	q := Request{Name: "source", Pin: preview.Binding.Pin, Cursor: string(raw), Part: Audit}
	for i, want := range []string{"newer", "missed"} {
		p, e := Read(t.Context(), dir, q, nil)
		if e != nil || p.More != (i == 0) || len(p.Records) != 1 || p.Records[0].ID != want || p.Records[0].Live {
			t.Fatal(i, e, p)
		}
		var saved checkpoint
		if json.Unmarshal([]byte(p.Next), &saved) != nil || saved.Seq != 50 || saved.Head != 57 || saved.Before != "initial" || saved.Lost == nil {
			t.Fatal(saved)
		}
		q.Cursor = p.Next
		if i == 1 && (p.Coverage.CheckedRecords != 2 || p.Coverage.LastCheck == 0 || p.Coverage.Checking) {
			t.Fatal(p.Coverage)
		}
	}
	if history.Load() != 2 {
		t.Fatal(history.Load())
	}
}

func TestOpenLarkWaitsAtHeadAndHonorsHistoryOptOut(t *testing.T) {
	var history atomic.Int32
	now := time.Now().UnixMilli()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := websocket.Accept(w, r, nil)
		if e != nil {
			t.Error(e)
			return
		}
		defer func() { _ = c.CloseNow() }()
		for {
			var q struct {
				ID     int
				Method string
			}
			if wsjson.Read(r.Context(), c, &q) != nil {
				return
			}
			var result any
			switch q.Method {
			case "hello":
				result = json.RawMessage(`{"protocol":"openlark/0","account":{"user":{"id":"me"},"tenant":{"id":"org"},"session":"ok"},"scopes":["messages.read","chats.read"],"features":["changes.v1"]}`)
			case "changes.subscribe":
				result = map[string]int{"head": 33, "after": 33}
			default:
				history.Add(1)
				return
			}
			_ = wsjson.Write(r.Context(), c, map[string]any{"id": q.ID, "result": result})
			if q.Method == "changes.subscribe" {
				msg := map[string]any{"id": "one", "chat": "room", "created_ms": now, "sender": map[string]string{"id": "someone", "kind": "user"}, "content": map[string]string{"text": "real time"}}
				_ = wsjson.Write(r.Context(), c, map[string]any{"method": "changes.batch", "params": map[string]any{"items": []any{map[string]any{"seq": 35, "kind": "message", "op": "upsert", "message": msg}}}})
			}
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	t.Setenv("TEST_FEED", "synthetic")
	raw, _ := json.Marshal([]Config{{Binding: Binding{Name: "current", Provider: "openlark"}, URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/v0/agent", TokenEnv: "TEST_FEED"}})
	if e := os.WriteFile(filepath.Join(dir, "feishu-sources.json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	q := Request{Name: "current"}
	preview, e := Read(t.Context(), dir, q, nil)
	if e != nil {
		t.Fatal(e)
	}
	q.Pin, q.Cursor, q.Part, q.Watch = preview.Binding.Pin, `{"Seq":33,"Cut":1}`, Changes, true
	p, e := Read(t.Context(), dir, q, nil)
	if e != nil || len(p.Records) != 1 || !p.Records[0].Live || p.Coverage.Sequence != 35 || p.Gap {
		t.Fatal(p, e)
	}
	q.Part = Audit
	if _, e = Read(t.Context(), dir, q, nil); e == nil || history.Load() != 0 {
		t.Fatal("unapproved audit")
	}
}
