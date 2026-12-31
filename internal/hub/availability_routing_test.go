package hub

import (
	"errors"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestAvailabilityQueuedMissionUsesRequestedModel(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	mac := newStopDevice(t, h, "mac")
	mid := newGoal(t, h, "整理交接说明", viaLocal)
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc", Model: "old"})
	changeAvailability(t, h, availability{Harnesses: []string{}, Models: []domain.ModelRef{{Harness: "cc", Model: "old"}}})
	item, _, err := h.store.EnqueueMissionMailbox(ctx, mid, store.MissionMailboxItem{
		Instruction: "核对值班时间", AuthorID: "owner", OwnerEntry: "web", NodeName: "mac", Tier: "workhorse", Harness: "cc", Model: "new",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := canTake(ctx, h, item); err != nil {
		t.Fatalf("the allowed replacement was skipped: %v", err)
	}
	h.drainPendingMissions(ctx)
	if got := mac.rest(1); got.Harness != "cc" || got.Model != "new" || got.CommandID != item.ID || !strings.Contains(got.UserPrompt, item.Instruction) {
		t.Fatalf("sent %s %s, command %q, prompt %q", got.Harness, got.Model, got.CommandID, got.UserPrompt)
	}
}

func TestAvailabilityNamedExecutorSkipsRemovedModel(t *testing.T) {
	h, mac := ownerDesk(t)
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "pi", Model: "everyday"})
	tierHas(t, h, "frontier", domain.ModelCandidate{Harness: "pi", Model: "old", Effort: "low"},
		domain.ModelCandidate{Harness: "cc"}, domain.ModelCandidate{Harness: "pi", Model: "new", Effort: "high"})
	changeAvailability(t, h, availability{Harnesses: []string{}, Models: []domain.ModelRef{{Harness: "pi", Model: "old"}}})
	d := sorted(t, h)
	const text = "让 Pi 起草交接说明"
	d.says(decide.New, "", 1)
	d.names(text, 1)
	atHome(t, h, text, map[string]string{"tier": "frontier"})
	if got := mac.rest(1); got.Harness != "pi" || got.Model != "new" || got.Effort != "high" {
		t.Fatalf("named executor got %s %s %s", got.Harness, got.Model, got.Effort)
	}
}

func TestAvailabilityPiDefaultIsNotAModelID(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	mac := newStopDevice(t, h, "mac", runs(domain.HarnessPi))
	setCatalog := func(cat domain.HarnessCatalog) {
		t.Helper()
		if err := h.nodes.setHarnesses(ctx, mac.id, []domain.NodeHarness{
			{Harness: domain.HarnessPi, Status: "ready", Capabilities: adapter.CatalogToCapabilities(cat)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	setCatalog(adapter.ProbePiCatalog())
	changeAvailability(t, h, availability{Harnesses: []string{}, Models: []domain.ModelRef{{Harness: "pi", Model: "old"}}})
	// Pi omits --model for this token. Its fallback catalog does not tell
	// whether the actual default is the model the owner removed.
	for _, model := range []string{"", "default", "pi-default", " PI-DEFAULT "} {
		removedChoice(t, h, map[string]string{"harness": "pi", "model": model}, "手动选择")
	}
	if err := h.nodes.SendDispatch(ctx, mac.id, protocol.DispatchCommandParams{Harness: "pi", Model: "pi-default"}); !errors.As(err, new(feishu.RefusalError)) {
		t.Fatalf("late dispatch with an unresolved Pi default: %v", err)
	}
	tierHas(t, h, "fast", domain.ModelCandidate{Harness: "pi", Model: "pi-default"})
	if _, _, _, err := h.resolveTierCandidate(ctx, "fast", "", "", nil, domain.Session{}, nil); !errors.As(err, new(feishu.RefusalError)) {
		t.Fatalf("unresolved Pi default remained eligible: %v", err)
	}
	setCatalog(domain.HarnessCatalog{DefaultModel: "old"})
	removedChoice(t, h, map[string]string{"harness": "pi", "model": "pi-default"}, "移除")
	chat(t, h, "指定其他模型", map[string]string{"harness": "pi", "model": "new"})
	if got := mac.rest(1); got.Model != "new" {
		t.Fatalf("explicit model %q", got.Model)
	}
	setCatalog(domain.HarnessCatalog{DefaultModel: "safe"})
	chat(t, h, "用设备的默认型号", map[string]string{"harness": "pi", "model": "pi-default"})
	if got := mac.rest(2); got.Model != "safe" {
		t.Fatalf("sent %q instead of pinning the known Pi default", got.Model)
	}
	changeAvailability(t, h, availability{Harnesses: []string{}, Models: []domain.ModelRef{{Harness: "pi", Model: "pi-default"}}})
	removedChoice(t, h, map[string]string{"harness": "pi"}, "移除")
	removedChoice(t, h, map[string]string{"harness": "pi", "model": "pi-default"}, "移除")
	changeAvailability(t, h, availability{Harnesses: []string{}, Models: []domain.ModelRef{}})
	setCatalog(adapter.ProbePiCatalog())
	chat(t, h, "沿用 Pi 的原始配置", map[string]string{"harness": "pi", "model": "pi-default"})
	if got := mac.rest(3); got.Model != "pi-default" {
		t.Fatalf("changed unrestricted Pi selection to %q", got.Model)
	}
}
