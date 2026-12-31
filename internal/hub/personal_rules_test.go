package hub

import (
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/store"
	"testing"
	"time"
)

func TestPersonalRulePreviewScopeAndVersion(t *testing.T) {
	ctx, h := t.Context(), newTestHub(t)
	if h.vault == nil {
		h.vault, _ = store.NewVault(h.store, make([]byte, 32))
	}
	d := newStopDevice(t, h, "review")
	at := h.now().UnixMilli()
	s := store.PersonalSource{ID: "archive", Epoch: "e", Agent: true, Enabled: true, Binding: larkarchive.Binding{Pin: "pin", Account: "me"}, Days: 7, Updated: at}
	example := larkarchive.Record{ID: "approved", At: at - 1, Kind: "message", Chat: "real", Sender: "peer", Incoming: true, Thread: "incident", Text: "sample"}
	reply := example
	reply.ID, reply.Parent = "response", "approved"
	if e := h.vault.SavePersonal(ctx, s, []larkarchive.Record{example, reply}, h.now()); e != nil {
		t.Fatal(e)
	}
	q := archiveRequest{Action: "preview-rule", ID: s.ID, Executor: d.id, Harness: domain.HarnessCC, Key: domain.ComputeHash(s.ID, "message", example.ID), Scope: "reply", Hours: 2, Rule: store.PersonalRule{Sender: "forged", Chat: "outside", Instruction: "prepare reply", Hourly: 2, Label: "work"}}
	preview, e := personalAction(ctx, h, q)
	if e != nil || preview.Trial == nil || preview.Trial.Matches != 1 || preview.Trial.Rule.Sender != "peer" || preview.Trial.Rule.Chat != "real" || preview.Trial.Rule.Anchor != "approved" {
		t.Fatal(preview, e)
	}
	if list, e := h.vault.PersonalSources(ctx); e != nil || len(list[0].Rules) != 0 {
		t.Fatal("preview wrote rules", e)
	}
	q.PreviewAt, q.Action, q.Pin = preview.Trial.At, "rule", preview.Trial.Pin
	changed := q
	changed.Rule.Instruction = "different"
	if _, e = personalAction(ctx, h, changed); e == nil {
		t.Fatal("approved a different rule")
	}
	changed = q
	changed.PreviewAt -= int64(11 * time.Minute / time.Millisecond)
	if _, e = personalAction(ctx, h, changed); e == nil {
		t.Fatal("expired preview")
	}
	enabled, e := personalAction(ctx, h, q)
	if e != nil || len(enabled.Sources[0].Rules) != 1 {
		t.Fatal(e, enabled)
	}
	id := enabled.Sources[0].Rules[0].ID
	changed = q
	changed.Action, changed.Scope = "preview-rule", "chat"
	if _, e = personalAction(ctx, h, changed); e == nil {
		t.Fatal("overlap")
	}
	if _, e = personalAction(ctx, h, archiveRequest{ID: s.ID, Action: "stop", RuleID: id}); e != nil {
		t.Fatal(e)
	}
	if _, e = personalAction(ctx, h, q); e == nil {
		t.Fatal("stale preview re-enabled a stopped rule")
	}
	q.Action = "preview-rule"
	again, e := personalAction(ctx, h, q)
	if e != nil {
		t.Fatal(e)
	}
	q.Pin, q.PreviewAt, q.Action = again.Trial.Pin, again.Trial.At, "rule"
	if _, e = personalAction(ctx, h, q); e != nil {
		t.Fatal(e)
	}
	list, e := h.vault.PersonalSources(ctx)
	if e != nil {
		t.Fatal(e)
	}
	example.Deleted = true
	if e = commitPersonalPage(ctx, h, &list[0], larkarchive.Page{Next: "recall", Records: []larkarchive.Record{example}}, true); e != nil {
		t.Fatal(e)
	}
	list, e = h.vault.PersonalSources(ctx)
	if e != nil || len(list[0].Rules) != 0 {
		t.Fatal("recalled anchor kept its grant", e)
	}
}
