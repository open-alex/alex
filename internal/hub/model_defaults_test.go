package hub

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestDefaultModelLegacyReferences(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	const legacy = `[{"id":"workhorse","is_default":true,"candidates":[{"harness":"cc","model":"first"},{"harness":"pi","model":"spare","allowed_node_ids":["lab"]}]},{"id":"frontier","candidates":[{"harness":"cc","model":"first","effort":"high"}]},{"id":"review","candidates":[{"harness":"pi","allowed_node_ids":["other"]}]}]`
	if err := h.store.SetSystemState(ctx, modelTiersKey, legacy); err != nil {
		t.Fatal(err)
	}
	before := h.GetModelTiers(ctx)
	if !reflect.DeepEqual(before, h.GetModelTiers(ctx)) || before[3].Candidates[0].Model != "first" {
		t.Fatal(before)
	}
	if raw, _ := h.store.GetSystemState(ctx, modelTiersKey); raw != legacy {
		t.Fatal("read rewrote old settings")
	}
	primary := primaryTier(before)
	primary.Candidates[0].Model = "second"
	if _, err := h.UpdateModelTier(ctx, primary.ID, primary); err != nil {
		t.Fatal(err)
	}
	raw, _ := h.store.GetSystemState(ctx, modelTiersKey)
	var old []struct {
		Candidates []struct{ Harness, Model string }
	}
	if json.Unmarshal([]byte(raw), &old) != nil || len(old) != 4 || old[1].Candidates[0].Model != "second" || old[3].Candidates[0].Harness == "" || strings.Count(raw, "second") != 1 {
		t.Fatal(raw)
	}
	after := New(h.store, h.vault, Config{}).GetModelTiers(ctx)
	if after[3].Candidates[0].Model != "second" || after[0].Candidates[0].Model != "first" || !reflect.DeepEqual(after[2], before[2]) || !reflect.DeepEqual(after[1].Candidates[1], before[1].Candidates[1]) {
		t.Fatal(after)
	}
	for _, choice := range []domain.ModelCandidate{{Harness: "cc", Model: "second"}, {Harness: "pi", AllowedNodeIDs: []domain.NodeID{"lab"}}} {
		tierHas(t, h, "fast", choice)
		tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc", Model: "third"})
		if got := h.GetModelTiers(ctx)[3].Candidates[0]; !reflect.DeepEqual(got, choice) {
			t.Fatal(got)
		}
	}
}

func reportModels(t *testing.T, h *Hub, d *stopDevice, models ...string) {
	t.Helper()
	var cat domain.HarnessCatalog
	for _, m := range models {
		cat.Models = append(cat.Models, domain.ModelOption{ID: m, Label: m, SupportedEfforts: []string{"low", "medium"}})
	}
	if err := h.nodes.setHarnesses(t.Context(), d.id, []domain.NodeHarness{{Harness: "cc", Status: "ready", Capabilities: adapter.CatalogToCapabilities(cat)}}); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultModelFleet(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		h := newTestHub(t)
		ctx := t.Context()
		a := newStopDevice(t, h, "one")
		reportModels(t, h, a, "one-only")
		main := domain.ModelCandidate{Harness: "cc", Model: "two-only", Listed: true}
		tierHas(t, h, "workhorse", main)
		raw, _ := h.store.GetSystemState(ctx, modelTiersKey)
		b := newStopDevice(t, h, "two")
		if reverse {
			reportModels(t, h, b, "two-only")
			reportModels(t, h, a, "one-only")
		} else {
			reportModels(t, h, a, "one-only")
			reportModels(t, h, b, "two-only")
		}
		check := func(device string, want domain.NodeID) {
			t.Helper()
			n, c, _, err := h.resolveTierCandidate(ctx, "default", device, "", nil, domain.Session{}, nil)
			if want == "" && err == nil || want != "" && (err != nil || n.ID != want || c.Model != main.Model) {
				t.Fatalf("%s: %v %v %v", device, n.ID, c, err)
			}
		}
		check("one", "")
		check("", b.id)
		if got := previewModels(ctx, h, h.GetModelTiers(ctx))["workhorse"].(map[string]any)["node"]; got != b.id {
			t.Fatal(got)
		}
		for i := 3; i <= 10; i++ {
			d := newStopDevice(t, h, fmt.Sprintf("host%d", i))
			reportModels(t, h, d, "two-only")
			check(deviceName(d.id), d.id)
		}
		b.drop()
		waitForCondition(t, 3*time.Second, func() bool { return !h.nodes.IsOnline(b.id) }, "device offline")
		check("two", "")
		if kept, _ := h.store.GetSystemState(ctx, modelTiersKey); kept != raw || strings.Count(kept, "two-only") != 1 {
			t.Fatal(kept)
		}
		main.AllowedNodeIDs = []domain.NodeID{a.id}
		tierHas(t, h, "workhorse", main)
		check("", "")
		if got := previewModels(ctx, h, h.GetModelTiers(ctx))["workhorse"].(map[string]any)["node"]; got != nil {
			t.Fatal(got)
		}
	}
}

func TestDefaultModelEntrances(t *testing.T) {
	h, mac := ownerDesk(t)
	ctx := t.Context()
	main := domain.ModelCandidate{Harness: "cc", Model: "shared-test"}
	tierHas(t, h, "workhorse", main)
	for i, send := range []func() SendResult{
		func() SendResult { return tell(t, h, "", "网页", map[string]any{"tier": "workhorse"}) },
		func() SendResult { return tell(t, h, "", "命令", map[string]any{"channel": "cli"}) },
		func() SendResult { return tellFeishu(t, h, "om_one", "查一查天气") },
		func() SendResult { return tell(t, h, "", "轻量任务", map[string]any{"tier": "fast"}) },
	} {
		r := send()
		cmd := mac.dispatched(i + 1)
		if cmd.Model != main.Model {
			t.Fatalf("entry %d: %q", i, cmd.Model)
		}
		mac.done(cmd)
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(ctx, r.ThreadID) }, "turn finished")
	}
	if c, _, ok := titleCandidate(ctx, h); !ok || c.Model != main.Model {
		t.Fatal(c)
	}
	r := newDeskRig(t, "cc", "codex")
	tierHas(t, r.h, "workhorse", main)
	r.says("查看明天的日程", nil)
	cmd := r.turn(1)
	if cmd.Model != main.Model {
		t.Fatal(cmd.Model)
	}
	r.mac.done(cmd)
}

func TestDefaultModelChangesDuringTurn(t *testing.T) {
	h, mac := ownerDesk(t)
	ctx := t.Context()
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc", Model: "model-a"})
	old := tell(t, h, "", "保留这句交接内容", map[string]any{"tier": "workhorse"})
	first := mac.dispatched(1)
	mac.works(first, "cli-test")
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc", Model: "model-b"})
	if mac.count(protocol.MethodInterruptTurn) != 0 || !followsDefault(ctx, h, first.SessionID) {
		t.Fatal("interrupted or lost the choice")
	}
	mac.answers(first, "交接已记录")
	settle := func(id domain.ThreadID) {
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(ctx, id) }, "turn finished")
	}
	settle(old.ThreadID)
	tell(t, h, old.ThreadID, "继续", nil)
	same := mac.dispatched(2)
	if same.SessionID != first.SessionID || same.Model != "model-a" {
		t.Fatal(same.Model, same.SessionID)
	}
	mac.done(same)
	settle(old.ThreadID)
	next := tell(t, h, "", "开个新的", map[string]any{"tier": "workhorse"})
	if got := mac.rest(3); got.Model != "model-b" {
		t.Fatal(got.Model)
	}
	settle(next.ThreadID)
	pinned := tell(t, h, "", "固定", map[string]any{"tier": "workhorse", "model": "model-a", "harness": "cc"})
	if got := mac.rest(4); got.Model != "model-a" || followsDefault(ctx, h, got.SessionID) {
		t.Fatal(got.Model)
	}
	settle(pinned.ThreadID)
	changed := tell(t, h, old.ThreadID, "接着做", map[string]any{"model": "model-b", "node": "mac", "harness": "cc", "use_default": true})
	turn := mac.rest(5)
	if turn.SessionID == first.SessionID || turn.Model != "model-b" || changed.Notice == "" || !strings.Contains(turn.LedgerBlock, "交接") {
		t.Fatalf("%s %q %q", turn.Model, changed.Notice, turn.LedgerBlock)
	}
}

func TestDefaultModelQuickEdits(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	a := domain.ModelCandidate{Harness: "cc", Model: "first", AllowedNodeIDs: []domain.NodeID{"mac"}}
	b := domain.ModelCandidate{Harness: "cc", Model: "next"}
	tierHas(t, h, "workhorse", a)
	edit := modelEdit{Purpose: "daily", Tier: "workhorse", Before: a, Choice: b}
	spare := domain.ModelCandidate{Harness: "pi", Model: "backup"}
	tierHas(t, h, "workhorse", a, spare)
	got, err := editModels(ctx, h, edit)
	if err != nil {
		t.Fatal(err)
	}
	want := b
	want.AllowedNodeIDs = a.AllowedNodeIDs
	if !reflect.DeepEqual(primaryTier(got).Candidates, []domain.ModelCandidate{want, spare}) || !reflect.DeepEqual(got[3].Candidates[0].InheritedNodeIDs, a.AllowedNodeIDs) {
		t.Fatal(got)
	}
	if _, err = editModels(ctx, h, edit); err == nil {
		t.Fatal("stale edit replaced newer choice")
	}
	if _, err = editModels(ctx, h, modelEdit{Purpose: "exceptions", Tier: "workhorse", Desk: "frontier", Executors: map[domain.HarnessKind]string{"cc": "alternate"}}); err != nil {
		t.Fatal(err)
	}
	tierHas(t, h, "fast", domain.ModelCandidate{Harness: "cc", Follow: "executor"})
	if h.GetModelTiers(ctx)[3].Candidates[0].Model != "alternate" {
		t.Fatal("lost executor reference")
	}
	for _, id := range []string{"review", "fast"} {
		if _, err = h.UpdateModelTier(ctx, id, domain.ModelTier{IsDefault: true, Candidates: []domain.ModelCandidate{a, spare}}); err != nil {
			t.Fatal(err)
		}
		edit.Tier = id
		if _, err = editModels(ctx, h, edit); err != nil {
			t.Fatal(err)
		}
		tiers := h.GetModelTiers(ctx)
		if primaryTier(tiers).Candidates[0].Model != "next" || sharedModels(tiers).DeskTier != "frontier" {
			t.Fatal(tiers)
		}
		for _, tier := range tiers {
			if tier.ID == id && !reflect.DeepEqual(tier.Candidates, []domain.ModelCandidate{a, spare}) {
				t.Fatal("changed a fixed purpose", tier)
			}
		}
	}
}

func TestDefaultModelKeepsExceptionsAndChecksScope(t *testing.T) {
	ctx := t.Context()
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	other := newStopDevice(t, h, "other")
	reportModels(t, h, mac, "first")
	reportModels(t, h, other, "next")
	if h.GetFeishuConfig(ctx).DefaultTier != "default" {
		t.Fatal("new private chat has a fixed tier")
	}
	cfg := domain.RuntimeConfig{DefaultHarness: "cc", DefaultModel: "first"}
	if _, err := h.UpdateRuntimeConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	const classifier = `{"on":false,"candidates":[{"harness":"cc","model":"independent"}]}`
	if err := h.store.SetSystemState(ctx, classifierKey, classifier); err != nil {
		t.Fatal(err)
	}
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: "cc", Model: "first"})
	old := tell(t, h, "", "第一条", map[string]any{"tier": "workhorse"})
	mac.done(mac.dispatched(1))
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(ctx, old.ThreadID) }, "first turn")
	main := domain.ModelCandidate{Harness: "cc", Model: "next", Listed: true}
	tierHas(t, h, "workhorse", main)
	if raw, _ := h.store.GetSystemState(ctx, classifierKey); raw != classifier {
		t.Fatal("classifier overwritten")
	}
	if _, _, _, err := h.resolveTierModel(ctx, "default", "", "cc", modelPick{effort: "high"}, nil, domain.Session{}, nil); err == nil {
		t.Fatal("unavailable effort accepted")
	}
	w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": old.ThreadID, "prompt": "切换", "node": "mac", "harness": "cc", "model": "next", "use_default": true}, viaLocal)
	if w.Code == 200 || other.count(protocol.MethodDispatchCommand) != 0 || mac.count(protocol.MethodDispatchCommand) != 1 {
		t.Fatal("moved or dispatched without choosing a capable device")
	}
	tell(t, h, "", "命令行例外", map[string]any{"channel": "cli", "node": "mac"})
	if got := mac.rest(2); got.Model != "first" {
		t.Fatal(got.Model)
	}
	noteModel(ctx, h, domain.Session{NodeID: other.id, Harness: "cc", Model: "next"}, true)
	tierHas(t, h, "workhorse", main, domain.ModelCandidate{Harness: "cc", Model: "first"})
	res := tell(t, h, "", "临时备用", map[string]any{"tier": "workhorse"})
	if got := mac.rest(3); got.Model != "first" || !res.FallbackUsed || !strings.Contains(res.Notice, "备用") || primaryTier(h.GetModelTiers(ctx)).Candidates[0].Model != "next" {
		t.Fatal(got.Model, res.Notice)
	}
}
