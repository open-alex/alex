package hub

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A model the account cannot use is a wrong choice. The executor stays in use,
// and the list of models says which one it was.
func TestAWrongModelIsNoFaultOfTheExecutor(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	rest := func(tid domain.ThreadID) {
		t.Helper()
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), tid) }, "the turn to be wound up")
	}
	state := func(h *Hub) (health domain.HarnessHealth, refused []string) {
		t.Helper()
		var out struct{ Nodes []domain.Node }
		if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/nodes", nil, nil).Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		for _, x := range out.Nodes[0].Harnesses {
			if x.Harness == domain.HarnessCC {
				list, _ := x.Capabilities["refused_models"].([]any)
				for _, m := range list {
					refused = append(refused, m.(string))
				}
				return *x.Health, refused
			}
		}
		t.Fatal("no Claude")
		return
	}
	res := chat(t, h, "1 斤等于多少克", map[string]string{"harness": "cc", "model": "claude-nope"})
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrModel, "message": "There's an issue with the selected model (claude-nope)."}))
	rest(res.ThreadID)
	if health, refused := state(h); health.State != "healthy" || !slices.Equal(refused, []string{"claude-nope"}) {
		t.Fatalf("%+v %v", health, refused)
	}
	// A conversation of a tier goes past that model from now on.
	if _, err := h.UpdateModelTier(t.Context(), "workhorse", domain.ModelTier{Candidates: []domain.ModelCandidate{{Harness: domain.HarnessCC, Model: "claude-nope"}, {Harness: domain.HarnessAgy}}}); err != nil {
		t.Fatal(err)
	}
	other := chat(t, h, "公司附近哪里能买到台历", map[string]string{"tier": "workhorse", "harness": ""})
	if d := mac.dispatched(2); d.Harness != domain.HarnessAgy {
		t.Fatalf("went to %s %s", d.Harness, d.Model)
	}
	mac.done(mac.dispatched(2))
	rest(other.ThreadID)
	// The Hub remembers it over a restart, until the model does work.
	if _, refused := state(New(h.store, h.vault, Config{})); len(refused) != 1 {
		t.Fatal("forgotten", refused)
	}
	res = chat(t, h, "1 公里是几里", map[string]string{"thread_id": string(res.ThreadID), "harness": "cc", "model": "claude-nope"})
	mac.done(mac.dispatched(3))
	rest(res.ThreadID)
	if _, refused := state(h); len(refused) != 0 {
		t.Fatal(refused)
	}
}
