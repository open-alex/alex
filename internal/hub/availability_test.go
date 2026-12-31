package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

const availabilityPath = "/api/v1/settings/availability"

func changeAvailability(t *testing.T, h *Hub, a availability) availability {
	t.Helper()
	method := http.MethodPut
	if a.Harnesses == nil && a.Models == nil {
		method = http.MethodGet
	}
	w := webCall(t, h, method, availabilityPath, a, nil)
	var got availability
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("%s: %d %s", method, w.Code, w.Body)
	}
	return got
}

func removedChoice(t *testing.T, h *Hub, more map[string]string, why string) {
	t.Helper()
	body := map[string]string{"prompt": "请核对最新结果"}
	for k, v := range more {
		body[k] = v
	}
	w := webCall(t, h, "POST", "/api/v1/chat/send", body, nil)
	if w.Code < 400 || w.Code >= 500 || !strings.Contains(w.Body.String(), why) {
		t.Fatalf("choice %+v: %d %s, want %q", more, w.Code, w.Body, why)
	}
}

func TestAvailabilityPersistsWithoutRewritingEarlierChoices(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	cfg, err := h.UpdateRuntimeConfig(ctx, domain.RuntimeConfig{DefaultHarness: "cc", DefaultModel: "opus", DefaultEffort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc", Model: "opus"})
	tiers := h.GetModelTiers(ctx)
	all := availability{Harnesses: []string{}, Models: []domain.ModelRef{}}
	if got := changeAvailability(t, h, availability{}); !reflect.DeepEqual(got, all) {
		t.Fatal("old database:", got)
	}
	updates, done := h.bus.Subscribe()
	defer done()
	list := availability{Harnesses: []string{" Claude ", "CC", "Antigravity", "agy"}, Models: []domain.ModelRef{
		{Harness: "cc", Model: "opus"}, {Harness: "claude", Model: " OPUS "}, {Harness: "fake", Model: "opus"},
	}}
	want := availability{Harnesses: []string{"cc", "agy"}, Models: []domain.ModelRef{list.Models[0], list.Models[2]}}
	for range 2 {
		if got := changeAvailability(t, h, list); !reflect.DeepEqual(got, want) {
			t.Fatalf("%+v", got)
		}
	}
	select {
	case update := <-updates:
		if update.Type != "availability.updated" || !reflect.DeepEqual(update.Payload, want) {
			t.Fatalf("published %+v", update)
		}
	default:
		t.Fatal("other pages were not told")
	}
	for _, edit := range []func(*http.Request){
		func(r *http.Request) { r.Header.Set(fromTheCommandLine, "1") },
		func(r *http.Request) { r.RemoteAddr = "192.0.2.10:1234" },
		func(r *http.Request) { r.Header.Del("X-Alex-Web") },
	} {
		if w := webCall(t, h, "PUT", availabilityPath, all, edit); w.Code != http.StatusForbidden {
			t.Fatalf("untrusted restore: %d %s", w.Code, w.Body)
		}
		if w := webCall(t, h, "PATCH", availabilityPath, map[string]any{"harness": "cc", "restore": true}, edit); w.Code != http.StatusForbidden {
			t.Fatalf("untrusted patch: %d %s", w.Code, w.Body)
		}
	}
	for _, bad := range []map[string]any{
		{"harness": "cc"}, {"harness": "cc", "restore": true, "model": nil},
		{"harness": "cc", "restore": true, "model": ""}, {"harness": "", "restore": false},
	} {
		if w := webCall(t, h, "PATCH", availabilityPath, bad, nil); w.Code != http.StatusBadRequest {
			t.Fatalf("accepted patch %+v: %d %s", bad, w.Code, w.Body)
		}
	}
	for _, bad := range []any{
		nil, map[string]any{}, map[string]any{"disabled_harnesses": []string{}},
		availability{Harnesses: []string{" "}, Models: all.Models},
		availability{Harnesses: all.Harnesses, Models: []domain.ModelRef{{Harness: "fake", Model: ""}}},
	} {
		if w := webCall(t, h, "PUT", availabilityPath, bad, nil); w.Code != http.StatusBadRequest {
			t.Fatalf("accepted %+v: %d %s", bad, w.Code, w.Body)
		}
	}
	h = restarted(t, h)
	if got := changeAvailability(t, h, availability{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("after restart: %+v", got)
	}
	mac := newStopDevice(t, h, "mac")
	removedChoice(t, h, nil, "移除")
	removedChoice(t, h, map[string]string{"tier": "workhorse"}, "移除")
	// Two pages edit the same starting list. The response of the later
	// write must already contain both edits, even after repeating them.
	changes := []map[string]any{
		{"harness": " Claude ", "restore": true},
		{"harness": "Codex", "model": "  gpt-5  ", "restore": false},
	}
	both := availability{Harnesses: []string{"agy"}, Models: append(slices.Clone(want.Models), domain.ModelRef{Harness: "codex", Model: "gpt-5"})}
	for range 2 {
		var concurrent sync.WaitGroup
		var replies [2]availability
		start := make(chan struct{})
		for i, body := range changes {
			concurrent.Go(func() {
				<-start
				w := webCall(t, h, "PATCH", availabilityPath, body, nil)
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &replies[i]) != nil {
					t.Errorf("patch %+v: %d %s", body, w.Code, w.Body)
				}
			})
		}
		close(start)
		concurrent.Wait()
		if !reflect.DeepEqual(replies[0], both) && !reflect.DeepEqual(replies[1], both) {
			t.Fatalf("neither write saw both changes: %+v", replies)
		}
		if got := changeAvailability(t, h, availability{}); !reflect.DeepEqual(got, both) {
			t.Fatalf("concurrent updates: %+v", got)
		}
	}
	w := webCall(t, h, "PATCH", availabilityPath, map[string]any{"harness": "codex", "model": "GPT-5", "restore": true}, nil)
	var restored availability
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &restored) != nil || !reflect.DeepEqual(restored, availability{Harnesses: []string{"agy"}, Models: want.Models}) {
		t.Fatalf("restoring one model: %d %s", w.Code, w.Body)
	}
	changeAvailability(t, h, availability{Harnesses: all.Harnesses, Models: want.Models})
	removedChoice(t, h, nil, "opus")
	if h.GetRuntimeConfig(ctx) != cfg || !reflect.DeepEqual(h.GetModelTiers(ctx), tiers) {
		t.Fatal("removing or restoring an executor rewrote a saved choice")
	}
	changeAvailability(t, h, all)
	chat(t, h, "换回平时用的", map[string]string{"harness": ""})
	if got := mac.rest(1); got.Harness != "cc" || got.Model != "opus" {
		t.Fatalf("restored as %s %s", got.Harness, got.Model)
	}
}

func TestAvailabilityExplicitSwitchResumeAndAutomaticChoice(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	top := chat(t, h, "写个提纲", map[string]string{"model": "old"})
	first := mac.dispatched(1)
	list := availability{Harnesses: []string{"cc", "agy"}, Models: []domain.ModelRef{{Harness: "fake", Model: "old"}}}
	changeAvailability(t, h, list)
	// A running turn can still end. No further words go to its executor.
	thread := map[string]string{"thread_id": string(top.ThreadID)}
	removedChoice(t, h, thread, "移除")
	if err := h.nodes.SendSteer(t.Context(), mac.id, protocol.SteerTurnParams{SessionID: first.SessionID, Prompt: "再改一点"}); !errors.As(err, new(feishu.RefusalError)) {
		t.Fatalf("steering: %v", err)
	}
	mac.done(first)
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), top.ThreadID) }, "the first turn to end")
	removedChoice(t, h, thread, "移除")
	removedChoice(t, h, map[string]string{"thread_id": string(top.ThreadID), "harness": "cc"}, "移除")
	removedChoice(t, h, map[string]string{"harness": "fake", "model": " OLD "}, "移除")
	removedChoice(t, h, map[string]string{"harness": "fake", "model": "default"}, "手动选择")
	if mac.count(protocol.MethodSteerTurn) != 0 || mac.count(protocol.MethodDispatchCommand) != 1 {
		t.Fatal("removed executor or model heard more words")
	}
	tell(t, h, top.ThreadID, "换一个型号", map[string]any{"harness": "fake", "model": "new"})
	if next := mac.rest(2); next.Model != "new" || next.Harness != "fake" || next.ResumeRef != "" {
		t.Fatalf("switch: %+v", next)
	}
	chat(t, h, "找一个可用的执行器", map[string]string{"harness": "auto"})
	if next := mac.rest(3); next.Harness != "pi" {
		t.Fatalf("automatic pick: %s", next.Harness)
	}
}

func TestAvailabilityTierDefaultAndFallback(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	mac := newStopDevice(t, h, "mac")
	other := newStopDevice(t, h, "other")
	// The same executor uses a different default on each device.
	for _, d := range []*stopDevice{mac, other} {
		catalog := domain.HarnessCatalog{DefaultModel: "old"}
		if d == other {
			catalog = domain.HarnessCatalog{Models: []domain.ModelOption{{ID: "old"}, {ID: "new", IsDefault: true}}}
		}
		if err := h.nodes.setHarnesses(ctx, d.id, []domain.NodeHarness{
			{Harness: "fake", Status: "ready", Capabilities: map[string]any{"catalog": catalog}},
			{Harness: "cc", Status: "ready"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc"}, domain.ModelCandidate{Harness: "fake", Model: "old"}, domain.ModelCandidate{Harness: "fake"})
	changeAvailability(t, h, availability{Harnesses: []string{"cc"}, Models: []domain.ModelRef{{Harness: "fake", Model: "old"}}})
	removedChoice(t, h, map[string]string{"harness": "fake", "node": "mac"}, "移除")
	removedChoice(t, h, map[string]string{"harness": "fake", "model": "old", "tier": "workhorse"}, "移除")
	removedChoice(t, h, map[string]string{"harness": "cc", "tier": "workhorse"}, "移除")
	res := chat(t, h, "按档位来", map[string]string{"tier": "workhorse", "harness": ""})
	if next := other.rest(1); !res.FallbackUsed || next.Harness != "fake" || next.Model != "new" {
		t.Fatalf("tier chose %s %s, fallback %t", next.Harness, next.Model, res.FallbackUsed)
	}
	chat(t, h, "这次我自己选", map[string]string{"node": "mac", "tier": "workhorse", "model": "new"})
	if next := mac.rest(1); next.Model != "new" || next.Harness != "fake" {
		t.Fatalf("explicit choice: %s %s", next.Harness, next.Model)
	}
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc"}, domain.ModelCandidate{Harness: "fake", Model: "old"})
	if _, _, _, err := h.resolveTierCandidate(ctx, "workhorse", "", "", nil, domain.Session{NodeID: mac.id, Harness: "cc"}, nil); !errors.As(err, new(feishu.RefusalError)) {
		t.Fatal("warm session or last resort bypassed an exclusion", err)
	}
}

func TestAvailabilityAfterQueueAndInBackground(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	oneAtATime(t, h)
	mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) {
		d.version = "test"
		d.rooms = func(protocol.OutsiderParams) protocol.OutsiderResult { return protocol.OutsiderResult{} }
	})
	chat(t, h, "先做这件", nil)
	first := mac.dispatched(1)
	later := chat(t, h, "随后再做", map[string]string{"harness": "cc", "model": "opus"})
	if !later.Queued {
		t.Fatal("second turn did not wait")
	}
	// Both conversations are named as they begin, which is before the change.
	// Whatever is asked from then on would be excluded work.
	waitForCondition(t, 10*time.Second, func() bool { return mac.count(protocol.MethodAskOnce) == 2 }, "both conversations to be named")
	tierHas(t, h, "fast", domain.ModelCandidate{Harness: "cc"}, domain.ModelCandidate{Harness: "fake", Model: "old"})
	changeAvailability(t, h, availability{Harnesses: []string{"cc"}, Models: []domain.ModelRef{{Harness: "fake", Model: "old"}}})
	// The catalog now reports a safe default. It cannot vouch for the
	// model the first process chose for itself before the change.
	if err := h.nodes.setHarnesses(ctx, mac.id, []domain.NodeHarness{
		{Harness: "fake", Status: "ready", Capabilities: map[string]any{"catalog": domain.HarnessCatalog{DefaultModel: "new"}}},
		{Harness: "cc", Status: "ready"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.nodes.SendSteer(ctx, mac.id, protocol.SteerTurnParams{SessionID: first.SessionID, Prompt: "再改一点"}); !errors.As(err, new(feishu.RefusalError)) {
		t.Fatalf("steering an earlier default: %v", err)
	}
	mac.done(first)
	waitForCondition(t, 5*time.Second, func() bool {
		s, err := h.store.GetSession(ctx, later.SessionID)
		return err == nil && s.Status == domain.SessionFailed
	}, "a turn removed while queued to be returned")
	if _, _, ok := titleCandidate(ctx, h); ok {
		t.Fatal("title would be sent to an excluded candidate")
	}
	c := ClassifierCandidate{ModelCandidate: domain.ModelCandidate{Harness: "fake", Model: "old"}}
	if _, err := nodeForQuestion(ctx, h, c); err == nil {
		t.Fatal("classifier found an excluded candidate")
	}
	if _, err := askExecutor(ctx, h, mac.id, c, "title", "整理标题", time.Second); !errors.As(err, new(feishu.RefusalError)) {
		t.Fatalf("late question: %v", err)
	}
	n, err := h.store.GetNode(ctx, mac.id)
	if err != nil || slices.ContainsFunc(readersOn(ctx, h, n), func(c domain.ModelCandidate) bool { return c.Harness == "cc" }) {
		t.Fatalf("meeting readers: %v", err)
	}
	p := domain.Profile{ProfileContent: domain.ProfileContent{Models: []domain.ModelRef{{Harness: "cc", Model: "opus"}}}}
	if candidates, _, err := whoAnswers(ctx, h, p, domain.Session{}); err == nil || len(candidates) > 0 {
		t.Fatal("group profile used a removed executor")
	}
	if _, err := inOutsideRoom(ctx, h, mac.id, protocol.OutsiderParams{Turn: protocol.DispatchCommandParams{Harness: "cc"}}); !errors.As(err, new(feishu.RefusalError)) {
		t.Fatalf("late group reply: %v", err)
	}
	if mac.count(protocol.MethodSteerTurn) != 0 || mac.count(protocol.MethodAskOnce) != 2 || mac.count(protocol.MethodAnswerOutsider) != 0 || mac.count(protocol.MethodDispatchCommand) != 1 {
		t.Fatal("the device received excluded work")
	}
}

// With the first turn under way, the owner rules out one whole executor
// and one model of the next. A quota handoff must still use the right one.
func TestAvailabilityQuotaHandoff(t *testing.T) {
	r := newRelay(t, map[string]any{"harness": "agy"}, map[string]any{"harness": "cc", "model": "old"}, map[string]any{"harness": "cc", "model": "new"})
	r.begin(nil)
	changeAvailability(t, r.h, availability{Harnesses: []string{"agy"}, Models: []domain.ModelRef{{Harness: "cc", Model: "old"}}})
	r.limit()
	got := r.mac.dispatched(2)
	if got.Harness != domain.HarnessCC || got.Model != "new" || got.UserPrompt != r.cmd.UserPrompt {
		t.Fatalf("handoff to %s %s for %q", got.Harness, got.Model, got.UserPrompt)
	}
	r.mac.done(got)
}

func TestAvailabilityCatalogRefreshDoesNotRestoreAnything(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) { d.stateNow = "ready" })
	a := availability{Harnesses: []string{"cc"}, Models: []domain.ModelRef{{Harness: "fake", Model: "old"}}}
	changeAvailability(t, h, a)
	if w := webCall(t, h, "POST", "/api/v1/nodes/"+string(mac.id)+"/refresh-catalog", nil, nil); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if got := changeAvailability(t, h, availability{}); !reflect.DeepEqual(got, a) {
		t.Fatalf("after refresh: %+v", got)
	}
	removedChoice(t, h, map[string]string{"harness": "cc"}, "移除")
	removedChoice(t, h, map[string]string{"harness": "fake", "model": "old"}, "移除")
	if err := h.store.SetSystemState(t.Context(), availabilityKey, "{"); err != nil {
		t.Fatal(err)
	}
	removedChoice(t, h, map[string]string{"harness": "cc"}, "读不到移除清单")
	if err := h.nodes.SendDispatch(t.Context(), mac.id, protocol.DispatchCommandParams{Harness: "cc"}); err == nil {
		t.Fatal("sent with unreadable exclusions")
	}
	if mac.count(protocol.MethodDispatchCommand) != 0 {
		t.Fatal("a removed choice reached the device")
	}
	changeAvailability(t, h, availability{Harnesses: []string{}, Models: []domain.ModelRef{}})
	chat(t, h, "现在再试试", map[string]string{"harness": "cc"})
	if mac.rest(1).Harness != "cc" {
		t.Fatal("restore did not take effect")
	}
}

func TestAvailabilityPinsTheOutsiderModel(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) {
		d.version = "test"
		d.rooms = func(protocol.OutsiderParams) protocol.OutsiderResult { return protocol.OutsiderResult{Text: "ok"} }
	})
	ctx := t.Context()
	changeAvailability(t, h, availability{Harnesses: []string{}, Models: []domain.ModelRef{{Harness: "cc", Model: "haiku"}}})
	q := protocol.OutsiderParams{Turn: protocol.DispatchCommandParams{Harness: domain.HarnessCC, Model: "haiku"}}
	if _, err := inOutsideRoom(ctx, h, mac.id, q); !errors.As(err, new(feishu.RefusalError)) {
		t.Fatalf("removed group model: %v", err)
	}
	catalog := domain.HarnessCatalog{DefaultModel: "sonnet"}
	if err := h.nodes.setHarnesses(ctx, mac.id, []domain.NodeHarness{{Harness: "cc", Status: "ready", Capabilities: map[string]any{"catalog": catalog}}}); err != nil {
		t.Fatal(err)
	}
	q.Turn.Model = "default"
	if _, err := inOutsideRoom(ctx, h, mac.id, q); err != nil {
		t.Fatal(err)
	}
	var sent protocol.OutsiderParams
	mac.wait(protocol.MethodAnswerOutsider, 1, &sent)
	if sent.Turn.Model != "sonnet" || mac.count(protocol.MethodAnswerOutsider) != 1 {
		t.Fatalf("owner removed haiku, device got %q", sent.Turn.Model)
	}
}
