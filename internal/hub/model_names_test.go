package hub

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// The pages group models by the same rule, see web/scripts/model-names.test.mjs.
func TestModelNames(t *testing.T) {
	raw, err := os.ReadFile("testdata/model_names.json")
	if err != nil {
		t.Fatal(err)
	}
	var on struct {
		Same, Other [][2]string
		Listed      []struct {
			IDs               []string
			Usual, Pick, Name string
		}
	}
	if err := json.Unmarshal(raw, &on); err != nil {
		t.Fatal(err)
	}
	for _, p := range on.Same {
		if !sameModel(p[0], p[1]) {
			t.Errorf("%q and %q are one model", p[0], p[1])
		}
	}
	for _, p := range on.Other {
		if sameModel(p[0], p[1]) {
			t.Errorf("%q and %q are two models", p[0], p[1])
		}
	}
	for _, c := range on.Listed {
		got := ""
		if i := nameAmong(c.IDs, c.Usual, c.Pick); i >= 0 {
			got = c.IDs[i]
		}
		if got != c.Name {
			t.Errorf("%q among %q, usually %q: %q, want %q", c.Pick, c.IDs, c.Usual, got, c.Name)
		}
	}
}

// One choice does for all devices, whatever a gateway there calls the model. The
// settings keep what he picked. A model that no device lists goes out as he typed it.
func TestAModelGoesByItsNameOnEachDevice(t *testing.T) {
	h, mac := ownerDesk(t)
	ctx := t.Context()
	box := newStopDevice(t, h, "box")
	reportModels(t, h, mac, "opus-5-6", "sonnet-5-6")
	reportModels(t, h, box, "px/anthropic/opus-5-6", "px/opus-5-6")
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc", Model: "px/anthropic/opus-5-6", Listed: true})
	kept, _ := h.store.GetSystemState(ctx, modelTiersKey)
	for _, c := range []struct {
		device, model, want string
		d                   *stopDevice
	}{
		{"mac", "", "opus-5-6", mac},
		{"box", "", "px/anthropic/opus-5-6", box},
		{"box", "opus-5-6", "px/opus-5-6", box}, // picked in the message box
		{"mac", "own/opus-4", "own/opus-4", mac},
	} {
		n := c.d.count(protocol.MethodDispatchCommand)
		more := map[string]any{"node": c.device, "harness": "cc"}
		if c.model != "" {
			more["model"] = c.model
		} else {
			more = map[string]any{"node": c.device, "tier": "workhorse"}
		}
		r := tell(t, h, "", "核对值班表 "+c.device+c.model, more)
		if cmd := c.d.rest(n + 1); cmd.Model != c.want {
			t.Errorf("%s on %s was sent %q, want %q", c.model, c.device, cmd.Model, c.want)
		}
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(ctx, r.ThreadID) }, "the turn to finish")
	}
	if now, _ := h.store.GetSystemState(ctx, modelTiersKey); now != kept {
		t.Errorf("changed his settings: %s", now)
	}

	// What he took out stays out, by the name he took out and by the one it has there.
	changeAvailability(t, h, availability{Harnesses: []string{}, Models: []domain.ModelRef{{Harness: "cc", Model: "opus-5-6"}}})
	if n, c, _, err := h.resolveTierCandidate(ctx, "workhorse", "mac", "", nil, domain.Session{}, nil); err == nil {
		t.Errorf("%s runs %s, which he took out", n.Name, c.Model)
	}
	if n, c, _, err := h.resolveTierCandidate(ctx, "workhorse", "", "", nil, domain.Session{}, nil); err != nil || n.ID != box.id {
		t.Errorf("%v %v %v", n.ID, c, err)
	}
}

// A device that turned a model down under the name it has there is passed over, though the
// settings call it something else.
func TestARefusedModelIsRefusedByAnyName(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	one, two := newStopDevice(t, h, "one"), newStopDevice(t, h, "two")
	for _, d := range []*stopDevice{one, two} {
		reportModels(t, h, d, "px/opus-5-6")
	}
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc", Model: "opus-5-6", Listed: true})
	for refused, other := range map[*stopDevice]*stopDevice{one: two, two: one} {
		for id, list := range map[domain.NodeID]string{refused.id: `["px/opus-5-6"]`, other.id: "[]"} {
			if err := h.store.SetSystemState(ctx, refusedKey(id, "cc"), list); err != nil {
				t.Fatal(err)
			}
		}
		if n, c, _, err := h.resolveTierCandidate(ctx, "workhorse", "", "", nil, domain.Session{}, nil); err != nil || n.ID != other.id {
			t.Errorf("went to %s as %s, %v", n.Name, c.Model, err)
		}
	}
}
