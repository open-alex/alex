package hub

import (
	"encoding/json"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A model the account cannot use is a wrong choice. The executor stays in use,
// and the list of models says which one it was.
func TestAWrongModelIsNoFaultOfTheExecutor(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) {
		d.runs, d.stateNow = []domain.HarnessKind{domain.HarnessFake, domain.HarnessCC, domain.HarnessAgy}, "ready"
	})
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
	// Or until the owner has the lists read again, because the account changed.
	res = chat(t, h, "1 亩是几平方米", map[string]string{"thread_id": string(res.ThreadID), "harness": "cc", "model": "claude-nope"})
	mac.refuses(mac.dispatched(4))
	took := mac.dispatched(5) // he named Claude, and gets his answer all the same
	if took.Harness != domain.HarnessAgy {
		t.Fatalf("%s went on", took.Harness)
	}
	mac.done(took)
	rest(res.ThreadID)
	if _, refused := state(h); len(refused) != 1 {
		t.Fatal(refused)
	}
	if w := webCall(t, h, "POST", "/api/v1/nodes/"+string(mac.id)+"/refresh-catalog", nil, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if _, refused := state(h); len(refused) != 0 {
		t.Fatal("still", refused)
	}
}

func tierHas(t *testing.T, h *Hub, id string, list ...domain.ModelCandidate) {
	t.Helper()
	if _, err := h.UpdateModelTier(t.Context(), id, domain.ModelTier{IsDefault: id == "workhorse", Candidates: list}); err != nil {
		t.Fatal(err)
	}
}

// refuses is how an executor ends a turn whose model the account cannot use.
func (d *stopDevice) refuses(cmd protocol.DispatchCommandParams) {
	d.works(cmd, "cli-"+string(cmd.SessionID))
	d.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrModel, "message": "no access to this model"}))
}

// The one whose turn it is by the owner's list has no model that works. All the
// work goes to the next one then, in a new conversation and in the same one.
func TestNoWorkGoesToARefusedModelAgain(t *testing.T) {
	for _, model := range []string{"", "opus-x"} {
		first := domain.ModelCandidate{Harness: domain.HarnessCC, Model: model}
		went := func(t *testing.T, h *Hub, mac *stopDevice, say func(i int) domain.ThreadID) {
			t.Helper()
			var got []domain.HarnessKind
			for i := range 3 {
				tid := say(i)
				cmd := mac.dispatched(i + 1)
				if got = append(got, cmd.Harness); cmd.Harness == domain.HarnessCC {
					mac.refuses(cmd)
				} else {
					mac.done(cmd)
				}
				waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), tid) }, "the turn to be over")
			}
			if want := []domain.HarnessKind{domain.HarnessCC, domain.HarnessPi, domain.HarnessPi}; !slices.Equal(got, want) {
				t.Fatalf("went to %v, want %v", got, want)
			}
		}
		t.Run("one matter after the other "+model, func(t *testing.T) {
			h, mac := ownerDesk(t)
			tierHas(t, h, "workhorse", first, domain.ModelCandidate{Harness: domain.HarnessPi})
			went(t, h, mac, func(i int) domain.ThreadID { return atHome(t, h, "第几件事 "+strconv.Itoa(i), nil).ThreadID })
		})
		t.Run("in the same private chat "+model, func(t *testing.T) {
			h, mac := ownerDesk(t)
			tierHas(t, h, "workhorse", first, domain.ModelCandidate{Harness: domain.HarnessPi})
			went(t, h, mac, func(i int) domain.ThreadID { return tellFeishu(t, h, "om_"+strconv.Itoa(i), "继续").ThreadID })
		})
		t.Run("begun on the page, gone on with in the private chat "+model, func(t *testing.T) {
			h, mac := ownerDesk(t)
			tierHas(t, h, "workhorse", first, domain.ModelCandidate{Harness: domain.HarnessPi})
			went(t, h, mac, func(i int) domain.ThreadID {
				if i == 0 {
					return inPage(t, h, "", "列一份采购单", map[string]any{"model": model, "effort": ""}).ThreadID
				}
				list, err := h.store.ListThreads(t.Context(), 1)
				if err != nil {
					t.Fatal(err)
				}
				return mustSend(t, h, map[string]any{"thread_id": list[0].ID, "prompt": "继续"}).ThreadID
			})
		})
	}
}

// Nobody can pick an executor in the private chat, so one that is gone from the device
// leaves the conversation to the next of its tier.
func TestPrivateChatGoesOnWithoutAnExecutorThatIsGone(t *testing.T) {
	h, mac := ownerDesk(t)
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: domain.HarnessCC}, domain.ModelCandidate{Harness: domain.HarnessPi})
	first := tellFeishu(t, h, "om_1", "列一份采购单")
	if cmd := mac.rest(1); cmd.Harness != domain.HarnessCC {
		t.Fatal(cmd.Harness)
	}
	settled(t, h, first.ThreadID)
	mac.drop()
	mac.runs = []domain.HarnessKind{domain.HarnessPi}
	mac.connect()
	tellFeishu(t, h, "om_2", "继续")
	if cmd := mac.dispatched(2); cmd.Harness != domain.HarnessPi || cmd.ThreadID != first.ThreadID {
		t.Fatalf("%s in %s", cmd.Harness, cmd.ThreadID)
	}
}

// unlists has an executor there answer, but not say which models it has.
func (d *stopDevice) unlists(runs domain.HarnessKind) {
	d.t.Helper()
	n, err := d.h.store.GetNode(d.t.Context(), d.id)
	if err != nil {
		d.t.Fatal(err)
	}
	n.Harnesses[slices.IndexFunc(n.Harnesses, func(x domain.NodeHarness) bool { return x.Harness == runs })].Status = domain.HealthDegraded
	if err := d.h.store.UpsertNode(d.t.Context(), n); err != nil {
		d.t.Fatal(err)
	}
}

// An executor that did not list its models may be slow or may be broken. Whoever
// works comes first, and it is still used when there is nobody else.
func TestWorkGoesToWhoeverIsKnownToWork(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac", func(d *stopDevice, n *domain.Node) {
		d.runs = []domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC}
	})
	mac.unlists(domain.HarnessCodex)
	var later atomic.Int64
	h.circuit.nowFn = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	send := func(i int, want domain.HarnessKind) {
		t.Helper()
		res := chat(t, h, "第几件事 "+strconv.Itoa(i), map[string]string{"tier": "workhorse", "harness": ""})
		cmd := mac.dispatched(i)
		if cmd.Harness != want {
			t.Fatalf("sentence %d went to %s", i, cmd.Harness)
		}
		mac.done(cmd)
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to be over")
		later.Add(int64(31 * time.Second))
	}
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: domain.HarnessCodex}, domain.ModelCandidate{Harness: domain.HarnessCC})
	send(1, domain.HarnessCC)
	send(2, domain.HarnessCC)
	h.circuit.RecordFailure(mac.id, domain.HarnessCC, domain.ErrRateLimit, "429") // rests for a minute
	send(3, domain.HarnessCodex)
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: domain.HarnessCodex})
	send(4, domain.HarnessCodex)
}

// In a private chat the turn stays with whoever knows what was said, slow or not.
// Once that one fails there, somebody else goes on.
func TestAConversationLeavesAnExecutorThatBrokeDown(t *testing.T) {
	h, mac := ownerDesk(t)
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: domain.HarnessCC}, domain.ModelCandidate{Harness: domain.HarnessPi})
	for i, want := range []domain.HarnessKind{domain.HarnessCC, domain.HarnessCC, domain.HarnessPi} {
		res := tellFeishu(t, h, "om_"+strconv.Itoa(i), "继续")
		cmd := mac.dispatched(i + 1)
		if cmd.Harness != want {
			t.Fatalf("sentence %d went to %s, want %s", i+1, cmd.Harness, want)
		}
		if i == 1 {
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "exit status 1"}))
		} else {
			mac.done(cmd)
		}
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to be over")
		if i == 0 {
			mac.unlists(domain.HarnessCC)
		}
	}
}
