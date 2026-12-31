package larkarchive

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type gateway struct {
	c   *websocket.Conn
	seq int
}
type reply struct {
	ID             int
	Result, Params json.RawMessage
	Method         string
}

func (g *gateway) call(ctx context.Context, method string, params, out any) error {
	g.seq++
	if wsjson.Write(ctx, g.c, map[string]any{"jsonrpc": "2.0", "id": g.seq, "method": method, "params": params}) != nil {
		return ErrSource
	}
	var v reply
	if wsjson.Read(ctx, g.c, &v) != nil || v.ID != g.seq || string(v.Result) == "null" || json.Unmarshal(v.Result, out) != nil {
		return ErrSource
	}
	return nil
}

type hello struct {
	Protocol string
	Account  struct {
		User, Tenant struct{ ID string }
		Session      string
	}
	Scopes, Features []string
}

func readGateway(ctx context.Context, dir string, src *Config, q Request) (Page, error) {
	token, err := readerToken(dir, *src)
	if err != nil {
		return Page{}, ErrSource
	}
	s := *src
	u, e := url.Parse(s.URL)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/v0/agent" || token == "" ||
		(u.Scheme != "wss" && (u.Scheme != "ws" || u.Hostname() != "127.0.0.1" && u.Hostname() != "::1")) {
		return Page{}, ErrSource
	}
	c, resp, e := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}, HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if e != nil {
		return Page{}, ErrSource
	}
	defer func() { _ = c.CloseNow() }()
	c.SetReadLimit(1 << 20)
	g := gateway{c: c}
	var h hello
	if g.call(ctx, "hello", map[string]any{"protocol": "openlark/0", "client": map[string]any{"name": "alex", "version": "1"}, "capabilities": map[string]bool{"changes": true}}, &h) != nil ||
		h.Protocol != "openlark/0" || h.Account.Session != "ok" || h.Account.User.ID == "" || h.Account.Tenant.ID == "" || !slices.Contains(h.Features, "changes.v1") || !slices.Contains(h.Scopes, "messages.read") {
		return Page{}, ErrSource
	}
	for _, cap := range h.Scopes {
		if !readScope(cap) {
			return Page{}, ErrSource
		}
	}
	if s.Account == "" {
		s.Account, s.Tenant = h.Account.User.ID, h.Account.Tenant.ID
	}
	// This must precede any subscription, history, calendar or document read.
	if h.Account.User.ID != s.Account || h.Account.Tenant.ID != s.Tenant || s.verifyPin(q) != nil {
		return Page{}, ErrSource
	}
	src.Binding = s.Binding
	kinds := []string{"message"}
	if s.Calendar {
		if !slices.Contains(h.Scopes, "calendar.read") {
			return Page{}, ErrSource
		}
		kinds = append(kinds, "calendar")
	}
	if (s.Documents || len(s.DocIDs) > 0) && !slices.Contains(h.Scopes, "docs.read") {
		return Page{}, ErrSource
	}
	if s.HistoryDays > 0 && len(s.Chats) == 0 && !slices.Contains(h.Scopes, "chats.read") {
		return Page{}, ErrSource
	}
	if q.Pin == "" {
		return Page{}, nil
	}
	var cursor checkpoint
	if q.Cursor != "" && json.Unmarshal([]byte(q.Cursor), &cursor) != nil {
		return Page{}, ErrSource
	}
	page := Page{}
	if q.Cursor != "" {
		if e := g.history(ctx, s, &cursor, &page); e != nil {
			return Page{}, e
		}
		if s.Calendar {
			if e := g.calendar(ctx, &cursor, &page); e != nil {
				return Page{}, e
			}
		}
	}
	if s.Documents && time.Since(time.UnixMilli(cursor.DocsAt)) >= 15*time.Minute {
		var docs struct {
			Items []struct {
				Token, Title string
				Readable     *bool
				Edited       int64 `json:"edited_ms"`
			}
		}
		if g.call(ctx, "docs.recent", map[string]any{}, &docs) != nil {
			return Page{}, ErrSource
		}
		cursor.DocsAt = time.Now().UnixMilli()
		for _, d := range docs.Items {
			if d.Token == "" || d.Readable == nil || slices.Contains(s.DocIDs, d.Token) {
				continue
			}
			page.Records = append(page.Records, Record{Kind: "document", ID: d.Token, At: cmp.Or(d.Edited, cursor.DocsAt), Text: d.Title, Metadata: true, Deleted: !*d.Readable})
		}
	}
	if e := g.document(ctx, s, &cursor, &page); e != nil {
		return Page{}, e
	}
	params := map[string]any{"kinds": kinds}
	if q.Cursor == "" {
		params["from_head"] = true
	} else {
		params["after"] = cursor.Seq
	}
	var sub struct{ After, Head *uint64 }
	if g.call(ctx, "changes.subscribe", params, &sub) != nil || sub.After == nil || sub.Head == nil || *sub.After > *sub.Head || q.Cursor != "" && *sub.After != cursor.Seq || q.Cursor == "" && *sub.After != *sub.Head {
		return Page{}, ErrSource
	}
	if q.Cursor == "" {
		cursor.Cut = time.Now().UnixMilli()
		page.More = page.More || s.Calendar || s.HistoryDays > 0
	}
	cursor.Seq = *sub.After
	if cursor.Seq < *sub.Head {
		var v reply
		var batch struct{ Items []change }
		wait, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		if err := wsjson.Read(wait, c, &v); err != nil {
			// A filtered stream can advance without a matching event. Never move
			// past it on timeout: the gateway does not prove the scan is complete.
			if wait.Err() == nil || ctx.Err() != nil {
				return Page{}, ErrSource
			}
		} else {
			if v.Method != "changes.batch" || json.Unmarshal(v.Params, &batch) != nil || len(batch.Items) == 0 {
				return Page{}, ErrSource
			}
			for _, item := range batch.Items {
				if item.Seq <= cursor.Seq {
					return Page{}, ErrSource
				}
				r, ok := item.record(s.Account)
				if !ok {
					page.Gap = true
				} else if s.Allows(r) {
					page.Records = append(page.Records, r)
				}
				cursor.Seq = item.Seq

			}
		}
	}
	page.More = page.More || cursor.Seq > *sub.After && cursor.Seq < *sub.Head
	next, _ := json.Marshal(cursor)
	page.Next = string(next)
	return page, nil
}

type change struct {
	Seq            uint64
	Kind, Op, Chat string
	Mine           bool
	Object         string `json:"object_id"`
	ID             string `json:"message_id"`
	At             int64  `json:"at_ms"`
	Event          *struct {
		ID, Title, Status, Timezone string
		Occurrence                  int64 `json:"occurrence_start_ms"`
		Start                       int64 `json:"start_ms"`
		End                         int64 `json:"end_ms"`
	}
	Message *struct {
		ID, Chat, Thread, Parent string
		Recalled                 bool
		Sender                   struct{ ID, Kind string }
		Created                  int64 `json:"created_ms"`
		Edited                   int64 `json:"edited_ms"`
		Content                  struct{ Type, Text, Markdown, Title string }
	}
}

func (v change) record(owner string) (Record, bool) {
	r := Record{Kind: v.Kind, ID: v.ID, Chat: v.Chat, At: v.At, Deleted: v.Op == "recall" || v.Op == "delete"}
	switch v.Kind {
	case "calendar":
		r.ID = v.Object
		if e := v.Event; e != nil {
			r.Text = fmt.Sprintf("%s — %s / %s · %s %s", e.Title, time.UnixMilli(e.Start).UTC().Format(time.RFC3339), time.UnixMilli(e.End).UTC().Format(time.RFC3339), e.Timezone, e.Status)
		} else if !r.Deleted {
			return r, false
		}
		return r, strings.HasPrefix(r.ID, "event/")
	case "message":
		if m := v.Message; m != nil {
			r.ID, r.Chat, r.Thread, r.Parent, r.Sender = m.ID, m.Chat, m.Thread, m.Parent, m.Sender.ID
			r.At = cmp.Or(m.Edited, m.Created, v.At)
			r.Deleted = r.Deleted || m.Recalled
			r.Text = strings.TrimSpace(m.Content.Title + " " + cmp.Or(m.Content.Text, m.Content.Markdown))
			if r.Text == "" {
				r.Text = "[" + m.Content.Type + "]"
				r.Metadata = true
			}
			r.Incoming = !v.Mine && r.Sender != "" && r.Sender != owner && m.Sender.Kind == "user"
			r.Live = v.Op == "upsert" && m.Edited == 0 && m.Created > 0
		}
		return r, r.ID != "" && r.Chat != "" && (v.Message != nil || r.Deleted)
	}
	return r, false
}
