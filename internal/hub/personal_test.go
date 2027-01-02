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

func TestPersonalSourceThroughNode(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	if h.vault == nil {
		var err error
		h.vault, err = store.NewVault(h.store, make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
	}
	binding := larkarchive.Binding{Name: "work", Tenant: "tenant", Account: "me", Provider: "openlark", Pin: "bound"}
	var drafts atomic.Int32
	var now atomic.Int64
	now.Store(time.Now().UnixMilli())
	h.nowFn = func() time.Time { return time.UnixMilli(now.Load()) }
	d := newStopDevice(t, h, "collect", func(d *stopDevice, _ *domain.Node) {
		d.version = "test"
		d.answer = func(m protocol.WireMessage) any {
			switch m.Method {
			case larkarchive.Method:
				var q larkarchive.Request
				if json.Unmarshal(m.Params, &q) != nil {
					t.Error("request")
				}
				if q.List {
					return []string{"work"}
				}
				p := larkarchive.Page{Binding: binding}
				if q.Pin == "" {
					return p
				}
				p.Next = "first"
				entry := larkarchive.Record{ID: "prior", Kind: "message", Chat: "room", Sender: "peer", Incoming: true, At: now.Load() - 1, Text: "earlier data"}
				if q.Cursor != "" {
					entry.ID, entry.Live, entry.Text = "question", true, "new data"
					p.Next = "last"
				}
				if q.Cursor != "last" {
					p.Records = []larkarchive.Record{entry}
				}
				return p
			case protocol.MethodAskOnce:
				drafts.Add(1)
				if !strings.Contains(string(m.Params), "new data") || strings.Contains(string(m.Params), "earlier data") {
					t.Error("wrong context")
				}
				return protocol.AskOnceResult{Text: "for owner only"}
			}
			return nil
		}
	})
	action := func(q archiveRequest) archiveView {
		t.Helper()
		w := webCall(t, h, "POST", "/api/v1/channels/feishu/personal", q, viaLocal)
		var view archiveView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return view
	}
	q := archiveRequest{Node: d.id, Name: "work", Action: "preview"}
	if names := action(archiveRequest{Node: d.id, Action: "sources"}).Names; len(names) != 1 || names[0] != "work" {
		t.Fatal(names)
	}
	got := action(q)
	if got.Preview == nil || got.Preview.Pin == "" || got.Preview.Pin == "bound" || drafts.Load() != 0 {
		t.Fatal(got)
	}
	q.Action, q.Days, q.Pin = "bind", 30, domain.ComputeHash("personal-preview-v1", "different-device", "bound")
	if _, err := personalAction(ctx, h, q); err == nil {
		t.Fatal("preview for another device was accepted")
	}
	q.Pin = got.Preview.Pin
	s := action(q).Sources[0]
	if s.Agent || drafts.Load() != 0 {
		t.Fatal("implicit delegation")
	}
	q.ID, q.Action = s.ID, "allow"
	action(q)
	q.Action = "preview-rule"
	q.Key, q.Scope, q.Hours = domain.ComputeHash(s.ID, "message", "prior"), "chat", 24
	q.Rule = store.PersonalRule{Instruction: "答复草稿", Hourly: 5}
	trial := action(q).Trial
	if trial == nil || trial.Sample != 1 || trial.Matches != 1 || drafts.Load() != 0 {
		t.Fatal(trial)
	}
	q.Action, q.PreviewAt, q.Pin = "rule", trial.At, trial.Pin
	action(q)
	now.Add(5000)
	for range 2 {
		sources, e := h.vault.PersonalSources(ctx)
		if e != nil || len(sources) != 1 {
			t.Fatal(e)
		}
		syncPersonal(ctx, h, sources[0])
		if sources, e = h.vault.PersonalSources(ctx); e != nil {
			t.Fatal(e)
		}
		processPersonalDraft(ctx, h, sources[0])
	}
	if drafts.Load() != 1 {
		t.Fatalf("got %d drafts", drafts.Load())
	}
	d.drop()
	q.Action = "search"
	records := action(q).Records
	if len(records) != 2 || records[0].Draft != "for owner only" || records[1].Text != "earlier data" {
		t.Fatal(records)
	}
}
