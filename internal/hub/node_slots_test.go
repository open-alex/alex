package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestDeviceCapacityAffectsDispatch(t *testing.T) {
	h := newMeasuredHub(t)
	small := newStopDevice(t, h, "a-small", func(d *stopDevice, _ *domain.Node) {
		d.resources = domain.NodeResources{CPUMillis: 2000, MemoryBytes: 8 << 30}
	})
	big := newStopDevice(t, h, "b-large", func(d *stopDevice, _ *domain.Node) {
		d.resources = domain.NodeResources{CPUMillis: 16000, MemoryBytes: 12 << 30}
	})
	for i, want := range []domain.NodeID{small.id, big.id, big.id, big.id} {
		res := chat(t, h, fmt.Sprintf("整理资料 %d", i), nil)
		if res.Queued || res.NodeID != want {
			t.Fatalf("%d: got %s queued=%t, want %s", i, res.NodeID, res.Queued, want)
		}
	}
	small.dispatched(1)
	big.dispatched(3)
	if r := chat(t, h, "继续检查另一批资料", map[string]string{"node": "a-small"}); !r.Queued || r.NodeID != small.id {
		t.Fatalf("full small device: %+v", r)
	}
	url := "/api/v1/nodes/" + string(small.id)
	set := func(body map[string]any, want, automatic int, source string) {
		t.Helper()
		w := webCall(t, h, "PATCH", url, body, nil)
		var n domain.Node
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &n) != nil || n.SlotCap != want || n.SlotSource != source || n.AutoSlotCap != automatic {
			t.Fatalf("update: %d %s", w.Code, w.Body.String())
		}
	}
	set(map[string]any{"turns": 2}, 2, 1, "manual")
	small.dispatched(2)
	set(map[string]any{"auto_turns": true}, 1, 1, "hardware")
	if n := h.slots.Status(small.id); n.Active != 2 || n.SlotCap != 1 {
		t.Fatalf("shrink preempted work %+v", n)
	}
	if r := chat(t, h, "再一批", map[string]string{"node": "a-small"}); !r.Queued || small.count(protocol.MethodDispatchCommand) != 2 {
		t.Fatal("admitted extra work after shrinking")
	}
	if w := webCall(t, h, "PATCH", url, map[string]any{"auto_turns": true, "turns": 2}, nil); w.Code != http.StatusBadRequest {
		t.Fatal("conflicting override accepted")
	}
}

func TestDeviceCapacityFollowsRegistrationAndRestart(t *testing.T) {
	h := newMeasuredHub(t)
	d := newStopDevice(t, h, "laptop")
	check := func(h *Hub, want, automatic int, source string) {
		t.Helper()
		n := domain.Node{ID: d.id}
		h.slots.describe(&n)
		if n.SlotCap != want || n.AutoSlotCap != automatic || n.SlotSource != source || n.Resources != d.resources {
			t.Fatalf("device %+v", n)
		}
	}
	check(h, 4, 4, "default")
	d.drop()
	d.resources = domain.NodeResources{CPUMillis: 10000, MemoryBytes: 32 << 30}
	d.connect()
	check(h, 5, 5, "hardware")
	if err := setDeviceTurns(t.Context(), h, d.id, 7); err != nil {
		t.Fatal(err)
	}
	d.drop()
	d.resources = domain.NodeResources{CPUMillis: 4000, MemoryBytes: 32 << 30, CPULimited: true}
	d.connect()
	check(h, 7, 2, "manual")
	d.drop()
	again := New(h.store, h.vault, Config{})
	if _, err := again.prepareDeliveries(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(again, 7, 2, "manual")
	if err := setDeviceTurns(t.Context(), again, d.id, 0); err != nil {
		t.Fatal(err)
	}
	check(again, 2, 2, "hardware")
	restored := New(h.store, h.vault, Config{})
	if _, err := restored.prepareDeliveries(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(restored, 2, 2, "hardware")
	d.resources = domain.NodeResources{}
	d.serve(restored)
	d.connect()
	check(restored, 4, 4, "default")
}

func TestDeviceCapacityReservesForeground(t *testing.T) {
	m := NewSlotManager(0)
	r := domain.NodeResources{CPUMillis: 4000}
	m.setResources("node", r)
	if ok, _ := m.TryAcquire(turnOn("node", "first", "background")); !ok {
		t.Fatal("blocked first background job")
	}
	if ok, _ := m.TryAcquire(turnOn("node", "second", "background")); ok {
		t.Fatal("lost reserved slot")
	}
	if ok, _ := m.TryAcquire(turnOn("node", "question")); !ok {
		t.Fatal("question waited")
	}
	fixed := NewSlotManager(1)
	fixed.setResources("node", r)
	if got := fixed.Status("node"); got.SlotCap != 1 {
		t.Fatalf("explicit Hub cap lost: %+v", got)
	}
}
