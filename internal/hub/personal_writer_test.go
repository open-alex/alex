package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// Drafts are written by whom the settings name for small work, and the next one of
// that tier when the first has nothing left. Taking it back
// holds between two of them.
func TestPersonalDraftsFollowTheTiers(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	if h.vault == nil {
		h.vault, _ = store.NewVault(h.store, make([]byte, 32))
	}
	asked := make(chan string, 8)
	var spent string
	onSpent := func() {}
	device := func(name string) *stopDevice {
		return newStopDevice(t, h, name, func(d *stopDevice, _ *domain.Node) {
			d.version, d.runs = "test", []domain.HarnessKind{domain.HarnessCC}
			d.answer = func(m protocol.WireMessage) any {
				if m.Method != protocol.MethodAskOnce {
					return nil
				}
				var q protocol.AskOnceParams
				_ = json.Unmarshal(m.Params, &q)
				asked <- name + ":" + q.Model
				if q.Model == spent {
					onSpent()
					return protocol.AskOnceResult{Failed: "429", Class: domain.ErrRateLimit}
				}
				return protocol.AskOnceResult{Text: "draft by " + q.Model}
			}
		})
	}
	a := device("a")
	device("b")
	for tier, list := range map[string][]map[string]any{
		"fast": {{"harness": "cc", "model": "first", "allowed_node_ids": []string{string(a.id)}}, {"harness": "cc", "model": "second"}},
	} {
		if w := webCall(t, h, "PUT", "/api/v1/tiers/"+tier, map[string]any{"candidates": list}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	at := h.now().UnixMilli()
	s := store.PersonalSource{ID: "s", Epoch: "e", Agent: true, Enabled: true, Binding: larkarchive.Binding{Pin: "pin", Account: "me"}, Days: 7, Updated: at}
	said := larkarchive.Record{ID: "m", At: at - 1, Kind: "message", Chat: "room", Sender: "peer", Incoming: true, Text: "sample"}
	if e := h.vault.SavePersonal(ctx, s, []larkarchive.Record{said}, h.now()); e != nil {
		t.Fatal(e)
	}
	draft := func() (string, error) {
		t.Helper()
		list, e := h.vault.PersonalSources(ctx)
		if e != nil {
			t.Fatal(e)
		}
		rows, e := h.vault.PersonalSearch(ctx, list[0], "", h.now())
		if e != nil || len(rows) != 1 {
			t.Fatal(rows, e)
		}
		err := draftPersonal(ctx, h, list[0], rows[0])
		var who []string
		for len(asked) > 0 {
			who = append(who, <-asked)
		}
		return strings.Join(who, " "), err
	}
	if got, err := draft(); err != nil || got != "a:first" {
		t.Fatalf("%q was asked: %v", got, err)
	}
	if w := writerNow(ctx, h); w == nil || w.Node != a.id || w.Model != "first" {
		t.Fatal(w)
	}

	// He takes the archive back from Alex while the first one says that it has nothing left.
	spent, onSpent = "first", func() {
		now, _ := h.vault.PersonalSources(ctx)
		now[0].Agent, now[0].Epoch = false, "taken back"
		if e := h.vault.SavePersonal(ctx, now[0], nil, h.now()); e != nil {
			t.Error(e)
		}
	}
	if got, err := draft(); err == nil || got != "a:first" {
		t.Fatalf("handed on after it was taken back: %q %v", got, err)
	}
}

func TestPersonalDraftGoesToTheNextOfTheTier(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	if h.vault == nil {
		h.vault, _ = store.NewVault(h.store, make([]byte, 32))
	}
	var asked []string
	d := newStopDevice(t, h, "a", func(d *stopDevice, _ *domain.Node) {
		d.version, d.runs = "test", []domain.HarnessKind{domain.HarnessCC}
		d.answer = func(m protocol.WireMessage) any {
			if m.Method != protocol.MethodAskOnce {
				return nil
			}
			var q protocol.AskOnceParams
			_ = json.Unmarshal(m.Params, &q)
			if asked = append(asked, q.Model); q.Model == "first" {
				return protocol.AskOnceResult{Failed: "429", Class: domain.ErrRateLimit}
			}
			return protocol.AskOnceResult{Text: "draft"}
		}
	})
	if w := webCall(t, h, "PUT", "/api/v1/tiers/fast", map[string]any{"candidates": []map[string]any{{"harness": "cc", "model": "first"}, {"harness": "cc", "model": "second"}}}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	at := h.now().UnixMilli()
	s := store.PersonalSource{ID: "s", Epoch: "e", Node: d.id, Agent: true, Enabled: true, Binding: larkarchive.Binding{Pin: "pin", Account: "me"}, Days: 7, Updated: at}
	if e := h.vault.SavePersonal(ctx, s, []larkarchive.Record{{ID: "m", At: at - 1, Kind: "message", Chat: "room", Sender: "peer", Text: "sample"}}, h.now()); e != nil {
		t.Fatal(e)
	}
	view, e := personalAction(ctx, h, archiveRequest{Action: "extract", ID: "s", Key: domain.ComputeHash("s", "message", "m")})
	if e != nil || strings.Join(asked, " ") != "first second" {
		t.Fatal(view, asked, e)
	}
	list, _ := h.vault.PersonalSources(ctx)
	if rows, e := h.vault.PersonalSearch(ctx, list[0], "", h.now()); e != nil || rows[0].Draft != "draft" || rows[0].Task != "draft" {
		t.Fatal(rows, e)
	}
}
