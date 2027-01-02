package hub

import (
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A model whose allowance is used up stands in nobody's way: the next one of the tier
// is asked at once, and the first one again only later. With none left nothing is asked
// and nothing is counted, and the executor itself is no less there for conversations.
func TestAModelWithNothingLeft(t *testing.T) {
	h, _ := ownerDesk(t)
	var later atomic.Int64
	h.SetClock(func() time.Time { return time.Now().Add(time.Duration(later.Load())) })
	var mu sync.Mutex
	asked, empty := map[string]int{}, map[string]bool{"first": true}
	newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) {
		d.version, d.runs = "test", []domain.HarnessKind{domain.HarnessCC}
		d.answer = func(m protocol.WireMessage) any {
			if m.Method != protocol.MethodAskOnce {
				return nil
			}
			var q protocol.AskOnceParams
			_ = json.Unmarshal(m.Params, &q)
			mu.Lock()
			defer mu.Unlock()
			asked[q.Model]++
			if empty[q.Model] {
				return protocol.AskOnceResult{Failed: "429", Class: domain.ErrRateLimit}
			}
			return protocol.AskOnceResult{Text: q.Model}
		}
	})
	on := []string{"nod_mac"}
	if w := webCall(t, h, "PUT", "/api/v1/tiers/fast", map[string]any{"candidates": []map[string]any{
		{"harness": "cc", "model": "first", "allowed_node_ids": on}, {"harness": "cc", "model": "second", "allowed_node_ids": on}}}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	expect := func(when string, first, second int) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if asked["first"] != first || asked["second"] != second {
			t.Fatalf("%s: asked %v, want %d and %d", when, asked, first, second)
		}
	}
	for range 2 {
		if got, err := askWriter(t.Context(), h, "写"); err != nil || got != "second" {
			t.Fatalf("%q %v", got, err)
		}
	}
	expect("the first one has nothing left", 1, 2)
	if h.circuit.IsBlocked("nod_mac", domain.HarnessCC) {
		t.Error("the whole executor rests")
	}

	mu.Lock()
	empty["second"] = true
	mu.Unlock()
	if _, err := askWriter(t.Context(), h, "写"); !errors.Is(err, errNobodyWrites) {
		t.Fatalf("with nobody left: %v", err)
	}
	expect("neither has", 1, 3)
	calls := learningPage(t, h, nil).Calls
	if _, err := askWriter(t.Context(), h, "写"); !errors.Is(err, errNobodyWrites) {
		t.Fatalf("with nobody left: %v", err)
	}
	expect("nobody is asked", 1, 3)
	if n := learningPage(t, h, nil).Calls; n != calls {
		t.Errorf("counted %d calls, had %d", n, calls)
	}

	mu.Lock()
	empty = map[string]bool{}
	mu.Unlock()
	later.Store(int64(shortestRest + time.Second))
	if got, err := askWriter(t.Context(), h, "写"); err != nil || got != "first" {
		t.Fatalf("when it is there again: %q %v", got, err)
	}
}

func TestASpentModelRestsLongerEachTime(t *testing.T) {
	var s spentModels
	now := time.Now()
	out := protocol.AskOnceResult{Class: domain.ErrQuotaExhaust}
	for _, want := range []time.Duration{1, 2, 4, 8, 16, 32, 60, 60} {
		s.hear("a", out, errors.New("429"), now)
		want *= time.Minute
		if !s.rests("a", now.Add(want-time.Second)) || s.rests("a", now.Add(want)) {
			t.Fatalf("does not rest for %s", want)
		}
		now = now.Add(want)
	}
	out.ResetsAt = now.Add(5 * 24 * time.Hour).Unix()
	s.hear("a", out, errors.New("429"), now)
	if !s.rests("a", now.Add(4*24*time.Hour)) || s.rests("b", now) {
		t.Error("does not rest until it is there again")
	}
	s.hear("a", protocol.AskOnceResult{}, errors.New("no answer"), now)
	if s.hear("a", protocol.AskOnceResult{}, nil, now); s.rests("a", now) {
		t.Error("rests after an answer")
	}
}
