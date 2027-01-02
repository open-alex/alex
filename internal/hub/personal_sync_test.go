package hub

import (
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// Start with a committed page, then disconnect after a live event but
// before history replies. Re-open the source from the vault between calls.
// This exercises the actual device RPC, commit fence and private search.
func TestPersonalRecoveryKeepsLiveAndHistorySeparate(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	if h.vault == nil {
		var err error
		h.vault, err = store.NewVault(h.store, make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
	}
	b := larkarchive.Binding{Name: "work", Provider: "openlark", Tenant: "org", Account: "me", Pin: "pin", HistoryDays: 3}
	at := h.now().Add(-time.Second).UnixMilli()
	record := func(id string) larkarchive.Record {
		return larkarchive.Record{Kind: "message", Chat: "chat", ID: id, Text: "record-" + id, Sender: "peer", Live: true, Incoming: true, At: at}
	}
	var live, history, models atomic.Int32
	node := newStopDevice(t, h, "collector", func(d *stopDevice, _ *domain.Node) {
		d.version = "test"
		d.answer = func(m protocol.WireMessage) any {
			if m.Method == protocol.MethodAskOnce {
				models.Add(1)
				return protocol.AskOnceResult{Text: "unwanted draft"}
			}
			if m.Method != larkarchive.Method {
				return nil
			}
			var q larkarchive.Request
			if json.Unmarshal(m.Params, &q) != nil {
				t.Error("bad request")
			}
			p := larkarchive.Page{Binding: b, Part: q.Part}
			p.Coverage.LastCheck = h.now().UnixMilli()
			switch q.Part {
			case larkarchive.Changes:
				switch live.Add(1) {
				case 1:
					if q.Cursor != "base" {
						t.Error(q.Cursor)
					}
					p.Next = "live-1"
					p.Records = []larkarchive.Record{record("one")}
					p.Coverage.HistoryPending = true
				case 2:
					if q.Cursor != "live-1" {
						t.Error("lost live progress", q.Cursor)
					}
					return &protocol.WireError{Code: -32002, Message: "synthetic disconnect"}
				case 3:
					if !q.Recover || q.Cursor != "live-1" {
						t.Error("wrong reconnect", q)
					}
					p.Next = "live-2"
					p.More = true
					recalled := record("one")
					recalled.Deleted = true
					p.Records = []larkarchive.Record{recalled, record("replayed")}
					p.Coverage.HistoryPending = true
				case 4:
					if !q.Recover || q.Cursor != "live-2" {
						t.Error("replay fence did not survive pagination", q)
					}
					p.Next = "live-3"
					p.Records = []larkarchive.Record{record("replayed-next")}
					p.Coverage.HistoryPending = true
				case 5:
					if q.Cursor != "history-1" {
						t.Error("missing durable history cursor", q)
					}
					p.Next = "gap"
					p.Gap = true
					p.Coverage.GapCount = 1
					p.Coverage.GapFrom = 81
					p.Coverage.GapTo = 84
					p.Records = []larkarchive.Record{record("unverified")}
				default:
					t.Error("extra request")
				}
			case larkarchive.History:
				if history.Add(1) == 1 {
					return &protocol.WireError{Code: -32002, Message: "synthetic history failure"}
				}
				if q.Cursor != "live-3" {
					t.Error("read stale cursor", q)
				}
				p.Next = "history-1"
				p.Records = []larkarchive.Record{record("one"), record("historical")}
			default:
				t.Error("unrequested operation", q.Part)
			}
			return p
		}
	})
	s := store.PersonalSource{Node: node.id, ID: "s", Enabled: true, Agent: true, Binding: b, Days: 7, Cursor: "base", Updated: at, Rule: store.PersonalRule{Since: at - 1, Chat: "chat", Sender: "peer", Executor: node.id}}
	if err := h.vault.SavePersonal(ctx, s, nil, h.now()); err != nil {
		t.Fatal(err)
	}
	load := func() store.PersonalSource {
		t.Helper()
		l, e := h.vault.PersonalSources(ctx)
		if e != nil || len(l) != 1 {
			t.Fatal(e)
		}
		return l[0]
	}
	step := func() store.PersonalSource {
		t.Helper()
		syncPersonal(ctx, h, load())
		processPersonalDraft(ctx, h, load())
		return load()
	}
	first := step()
	if first.Cursor != "live-1" || first.Problem != "" || first.Partial == "" {
		t.Fatal(first)
	}
	interrupted := step()
	if interrupted.Problem == "" || interrupted.Cursor != "live-1" {
		t.Fatal(interrupted)
	}
	after := step()
	if after.Partial != "" || after.Problem != "" || after.Cursor != "history-1" {
		t.Fatal(after)
	}
	records, e := h.vault.PersonalSearch(ctx, after, "", false, h.now())
	if e != nil || len(records) != 3 {
		t.Fatal(records, e)
	}
	for _, r := range records {
		if r.ID == "one" || r.Task != "" {
			t.Fatal("recall undone or replay dispatched", r)
		}
	}
	gap := step()
	if !gap.Gap || gap.Coverage.GapCount != 1 || models.Load() != 0 {
		t.Fatal(gap, models.Load())
	}
	if e = h.vault.SavePersonal(ctx, first, nil, h.now()); !errors.Is(e, store.ErrPersonalChanged) {
		t.Fatal("stale commit", e)
	}
}
