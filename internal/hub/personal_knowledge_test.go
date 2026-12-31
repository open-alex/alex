package hub

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestPersonalKnowledgePrivateReadAndWithdrawal(t *testing.T) {
	d := reviewableMission(t)
	ctx, h := t.Context(), d.h
	if h.vault == nil {
		var err error
		h.vault, err = store.NewVault(h.store, make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
	}
	s := store.PersonalSource{ID: "test", Binding: larkarchive.Binding{Pin: "p", Name: "work"}, Days: 7, Agent: true, Enabled: true}
	m := larkarchive.Record{Kind: "message", ID: "m", Chat: "room", Text: "only-source-evidence", At: h.now().UnixMilli()}
	if e := h.vault.SavePersonal(ctx, s, []larkarchive.Record{m}, h.now()); e != nil {
		t.Fatal(e)
	}
	s.Version++
	read := func() store.PersonalRecord {
		rows, e := h.vault.PersonalSearch(ctx, s, "", false, h.now())
		if e != nil || len(rows) != 1 {
			t.Fatal(e, rows)
		}
		return rows[0]
	}
	r := read()
	r.Draft = "已核对的个人结论"
	if e := h.vault.PersonalTask(ctx, s, r, "", "draft"); e != nil {
		t.Fatal(e)
	}
	r = read()
	const path = "/api/v1/channels/feishu/personal"
	q := archiveRequest{Action: "keep-note", ID: s.ID, Key: r.Key, Review: r.Review}
	if w := webCall(t, h, "POST", path, q, noOwner); w.Code == 200 {
		t.Fatal("outsider approved")
	}
	if w := webCall(t, h, "POST", path, q, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	id := read().NoteID
	if id == "" {
		t.Fatal("no note")
	}
	n := 1
	check := func(owner, want bool) {
		t.Helper()
		via := noOwner
		if owner {
			via = viaDomain
		}
		speak(t, h, "/api/v1/chat/send", map[string]string{"harness": "cc", "prompt": "核对私有笔记"}, via)
		n++
		cmd := d.mac.dispatched(n)
		d.mac.works(cmd, "notes-"+cmd.CommandID)
		found, _ := calls(t, h, cmd, "alex_kb_search", map[string]any{"query": "个人结论"})
		encoded, _ := json.Marshal(found)
		if strings.Contains(string(encoded), id) != want {
			t.Fatalf("search %t: %s", owner, encoded)
		}
		limited, _ := calls(t, h, cmd, "alex_kb_search", map[string]any{"query": "个人结论", "max_visibility_rank": 0})
		encoded, _ = json.Marshal(limited)
		if strings.Contains(string(encoded), id) {
			t.Fatal("public visibility")
		}
		note, _ := calls(t, h, cmd, "alex_kb_read", map[string]any{"doc_id": id})
		encoded, _ = json.Marshal(note)
		if strings.Contains(string(encoded), m.Text) != want {
			t.Fatalf("read %t: %s", owner, encoded)
		}
		d.mac.answers(cmd, "已核对")
		settled(t, h, cmd.ThreadID)
	}
	check(true, true)
	check(false, false)
	if e := commitPersonalPage(ctx, h, &s, larkarchive.Page{Next: "left", WithdrawnChats: []string{"room"}}, true); e != nil {
		t.Fatal(e)
	}
	check(true, false)
	if rows, e := h.vault.PersonalSearch(ctx, s, "", false, h.now()); e != nil || len(rows) != 0 {
		t.Fatal("former chat", e, rows)
	}
}

func TestPersonalLookupNoFallback(t *testing.T) {
	ctx, h := t.Context(), newTestHub(t)
	if h.vault == nil {
		h.vault, _ = store.NewVault(h.store, make([]byte, 32))
	}
	var count atomic.Int32
	b := larkarchive.Binding{Name: "work", Pin: "pin", Provider: "openlark", HistoryDays: 2, Chats: []string{"11"}}
	d := newStopDevice(t, h, "reader", func(d *stopDevice, _ *domain.Node) {
		d.version = "test"
		d.answer = func(w protocol.WireMessage) any {
			if w.Method != larkarchive.LookupMethod {
				return nil
			}
			count.Add(1)
			var q larkarchive.Lookup
			if json.Unmarshal(w.Params, &q) != nil || q.Chat != "11" || q.Pin != b.Pin {
				t.Error("wrong filter")
			}
			return larkarchive.LookupResult{Binding: b, Records: []larkarchive.Record{{Kind: "message", Chat: "11", ID: "example", Text: "online", At: time.Now().Add(-time.Minute).UnixMilli()}}}
		}
	})
	s := store.PersonalSource{ID: "archive", Node: d.id, Days: 2, Enabled: true, Agent: true, Binding: b}
	if e := h.vault.SavePersonal(ctx, s, nil, h.now()); e != nil {
		t.Fatal(e)
	}
	s.Version++
	if _, e := onlineMessages(ctx, h, s, "test", "11", 3, true); e == nil {
		t.Fatal("implicit agent grant")
	}
	if _, e := onlineMessages(ctx, h, s, "test", "22", 3, false); e == nil {
		t.Fatal("outside scope")
	}
	if count.Load() != 0 {
		t.Fatal("unauthorized RPC")
	}
	got, e := onlineMessages(ctx, h, s, "test", "11", 3, false)
	if e != nil || len(got.Records) != 1 || count.Load() != 1 {
		t.Fatal(e, got)
	}
	rows, e := h.vault.PersonalSearch(ctx, s, "online", false, h.now())
	if e != nil || len(rows) != 0 {
		t.Fatal("online results archived", e)
	}
	d.drop()
	if _, e = onlineMessages(ctx, h, s, "test", "11", 3, false); e == nil {
		t.Fatal("offline reported success")
	}
}
