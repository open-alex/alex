package store

import (
	"fmt"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// What a device told of its models is long and seldom changes. It is parsed once, and
// what it told last counts from the very next read, whoever wrote it.
func TestCapabilitiesAreParsedOnceAndNeverOld(t *testing.T) {
	s, _ := openTestStore(t)
	node := func(first string) domain.Node {
		var models []domain.ModelOption
		for i := range 200 {
			models = append(models, domain.ModelOption{ID: fmt.Sprintf("model-%d", i), Label: "A model", SupportedEfforts: []string{"low", "high"}})
		}
		models[0].ID = first
		return domain.Node{ID: "nod_mac", Name: "mac", AuthTokenHash: "x", Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCodex, Capabilities: map[string]any{"catalog": domain.HarnessCatalog{Models: models}, "asks": true}}}}
	}
	read := func() domain.NodeHarness {
		t.Helper()
		n, err := s.GetNode(t.Context(), "nod_mac")
		if err != nil || len(n.Harnesses) != 1 {
			t.Fatal(n, err)
		}
		return n.Harnesses[0]
	}
	if err := s.UpsertNode(t.Context(), node("old")); err != nil {
		t.Fatal(err)
	}
	read().Capabilities["asks"] = false // what one reader does with it is not for the next
	if on := read(); on.Capabilities["asks"] != true || on.Catalog.Models[0].ID != "old" || len(on.Catalog.Models[1].SupportedEfforts) != 2 {
		t.Fatalf("%v %+v", on.Capabilities["asks"], on.Catalog.Models[:2])
	}
	if n := testing.AllocsPerRun(20, func() { read() }); n > 300 {
		t.Fatalf("reading the same device again takes %.0f allocations, so the models were parsed again", n)
	}
	if err := s.UpdateNode(t.Context(), node("new")); err != nil {
		t.Fatal(err)
	}
	if on := read(); on.Catalog.Models[0].ID != "new" || on.Capabilities["catalog"].(map[string]any)["models"].([]any)[0].(map[string]any)["id"] != "new" {
		t.Fatalf("still what it told before: %+v", on.Catalog.Models[0])
	}
}
