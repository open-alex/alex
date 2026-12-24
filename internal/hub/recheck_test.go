package hub

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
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

// Several things said at once to a device that has to look again. A look starts
// every executor it has, so there is one, and all of them go by it.
func TestThoseWhoAskAtOnceShareOneLook(t *testing.T) {
	for _, after := range []string{"ready", "needs_auth"} {
		t.Run(after, func(t *testing.T) {
			h := newTestHub(t)
			if _, _, err := h.EnsureDefaults(t.Context()); err != nil { // as when the Hub starts
				t.Fatal(err)
			}
			var looking, most atomic.Int32
			hand := realDevice(t, h, func(c *node.DaemonConfig) {
				ads := c.Adapters
				c.Harnesses = []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "needs_auth"}}
				c.RefreshAdapters = func(context.Context) (map[domain.HarnessKind]protocol.HarnessAdapter, []domain.NodeHarness) {
					if n := looking.Add(1); n > most.Load() {
						most.Store(n)
					}
					defer looking.Add(-1)
					time.Sleep(500 * time.Millisecond)
					return ads, []domain.NodeHarness{{Harness: domain.HarnessFake, Status: after}}
				}
			})
			var sent atomic.Int32
			var all sync.WaitGroup
			for i := range 8 {
				all.Go(func() {
					w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "第几件 " + strconv.Itoa(i), "harness": "fake", "node": "mac"}, nil)
					if w.Code == 200 {
						sent.Add(1)
					} else if !strings.Contains(w.Body.String(), "还没有登录") {
						t.Errorf("%d %s", w.Code, w.Body)
					}
				})
			}
			all.Wait()
			want := int32(0)
			if after == "ready" {
				want = 8
				<-hand.started
			}
			if sent.Load() != want || most.Load() != 1 {
				t.Errorf("%d of 8 were sent, with %d looks at once", sent.Load(), most.Load())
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
