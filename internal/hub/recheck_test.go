package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// What the device last said about an executor may be long out of date: it was
// slow to list its models, or the owner signed in since. A turn tries it.
func TestAnExecutorIsTriedBeforeItIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		was, now string
		tier     string
		asks     int
		sent     bool
	}{
		"no list of models":           {"degraded", "degraded", "", 0, true},
		"signed in since":             {"needs_auth", "ready", "", 1, true},
		"signed in since, as a model": {"needs_auth", "ready", "workhorse", 1, true},
		"starts again":                {"stuck", "ready", "", 1, true},
		"still signed out":            {"needs_auth", "needs_auth", "", 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) {
				d.runs, d.state, d.stateNow = []domain.HarnessKind{domain.HarnessAgy}, tc.was, tc.now
			})
			req := map[string]any{"prompt": "一句话说说为什么天是蓝的", "harness": "agy"}
			if tc.tier != "" {
				if _, err := h.UpdateModelTier(t.Context(), tc.tier, domain.ModelTier{Candidates: []domain.ModelCandidate{{Harness: domain.HarnessAgy}}}); err != nil {
					t.Fatal(err)
				}
				req = map[string]any{"prompt": req["prompt"], "tier": tc.tier}
			}
			w := webCall(t, h, "POST", "/api/v1/chat/send", req, nil)
			if tc.sent {
				if w.Code != 200 {
					t.Fatalf("refused: %s", w.Body)
				}
				mac.dispatched(1)
			} else if w.Code == 200 || !strings.Contains(w.Body.String(), "还没有登录") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if n := mac.count(protocol.MethodNodeRefreshCatalog); n != tc.asks {
				t.Fatalf("asked the device %d times", n)
			}
		})
	}
}

// Given the choice, work goes where the models are known.
func TestADeviceThatListsItsModelsComesFirst(t *testing.T) {
	busy := domain.Node{ID: "a", Name: "a", ActiveSlots: 2, Harnesses: []domain.NodeHarness{{Harness: domain.HarnessAgy, Status: "ready"}}}
	idle := domain.Node{ID: "b", Name: "b", Harnesses: []domain.NodeHarness{{Harness: domain.HarnessAgy, Status: "degraded"}}}
	if n, err := SelectNodeForTask([]domain.Node{idle, busy}, nil, SelectionRequest{Harness: domain.HarnessAgy}); err != nil || n.ID != "a" {
		t.Fatalf("%v %v", n.ID, err)
	}
	if n, err := SelectNodeForTask([]domain.Node{idle}, nil, SelectionRequest{Harness: domain.HarnessAgy}); err != nil || n.ID != "b" {
		t.Fatalf("%v %v", n.ID, err)
	}
}

func (d *stopDevice) catalog(state string) json.RawMessage {
	var hs []domain.NodeHarness
	for _, kind := range d.runs {
		hs = append(hs, domain.NodeHarness{Harness: kind, Status: state})
	}
	raw, _ := json.Marshal(protocol.RefreshCatalogResult{Harnesses: hs})
	return raw
}
