package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
)

// Ultra goes out as such only where the device lists the model with it, also for
// the model that Codex uses by itself. Elsewhere the turn runs at the next one.
func TestUltraGoesOnlyWhereTheModelHasIt(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac", runs(domain.HarnessCodex, domain.HarnessCC))
	all := []string{"low", "high", "max", "ultra"}
	catalog := domain.HarnessCatalog{DefaultModel: "big", SupportedEfforts: all, Models: []domain.ModelOption{
		{ID: "big", SupportedEfforts: all}, {ID: "small", SupportedEfforts: []string{"low", "high", "max"}},
	}}
	if err := h.nodes.setHarnesses(t.Context(), mac.id, []domain.NodeHarness{
		{Harness: domain.HarnessCodex, Status: "ready", Capabilities: adapter.CatalogToCapabilities(catalog)},
		{Harness: domain.HarnessCC, Status: "ready", Capabilities: adapter.CatalogToCapabilities(catalog)},
	}); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		by           domain.HarnessKind
		model, asked string
		want         string
	}{
		{domain.HarnessCodex, "", "ultra", "ultra"},
		{domain.HarnessCodex, "big", "ultra", "ultra"},
		{domain.HarnessCodex, "small", "ultra", "max"},
		{domain.HarnessCodex, "unlisted", "ultra", "max"},
		{domain.HarnessCodex, "big", "max", "max"},
		{domain.HarnessCC, "big", "ultra", "max"},
	} {
		tierHas(t, h, "frontier", domain.ModelCandidate{Harness: c.by, Model: c.model, Effort: c.asked})
		chat(t, h, "核对值班表", map[string]string{"harness": "", "tier": "frontier"})
		if got := mac.rest(i + 1); got.Harness != c.by || got.Model != c.model || got.Effort != c.want {
			t.Errorf("%s %q at %s was sent as %s %q at %s", c.by, c.model, c.asked, got.Harness, got.Model, got.Effort)
		}
	}
}

// The page repeats the settings of a conversation. Ultra that runs as max there
// is no change, and so the conversation goes on in its session.
func TestUltraSaidAgainIsNoChange(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac", runs(domain.HarnessCC))
	more := map[string]string{"harness": "cc", "model": "big", "effort": "ultra"}
	first := chat(t, h, "核对值班表", more)
	mac.rest(1)
	last, err := h.store.GetSession(t.Context(), first.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	req := asBefore(t.Context(), h, SendRequest{Harness: "cc", Model: "big", Effort: "ultra"}, last)
	if last.Effort != "max" || req.Effort != "" || req.Harness != "" {
		t.Fatalf("a session at %q took ultra for a change: %+v", last.Effort, req)
	}
}
