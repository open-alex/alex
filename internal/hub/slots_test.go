package hub

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func turnOn(node domain.NodeID, sid domain.SessionID, more ...string) QueuedTurn {
	turn := QueuedTurn{NodeID: node, SessionID: sid}
	for _, m := range more {
		if m == "background" {
			turn.Background = true
		} else {
			turn.ExclusiveKey = m
		}
	}
	return turn
}

func TestSlotManagerWaitingApprovalReleasesSlot(t *testing.T) {
	m := NewSlotManager(1)
	if ok, pos := m.TryAcquire(turnOn("mac", "one")); !ok || pos != 0 {
		t.Fatal("the first turn did not start")
	}
	if ok, pos := m.TryAcquire(turnOn("mac", "two")); ok || pos != 1 {
		t.Fatalf("started %v at %d", ok, pos)
	}
	if next := m.ReleaseForApproval("mac", "one"); len(next) != 1 || next[0].SessionID != "two" {
		t.Fatalf("started %+v", next)
	}
	if s := m.Status("mac"); s.Active != 1 || s.WaitingApproval != 1 || s.Queued != 0 {
		t.Fatalf("%+v", s)
	}
}

// Whoever waits for the directory goes on once it is free, and so does whoever
// waits for the slot.
func TestCompletionWakesSlotAndDirectory(t *testing.T) {
	m := NewSlotManager(2)
	for i, turn := range []QueuedTurn{turnOn("mac", "holds", "/repo"), turnOn("mac", "same", "/repo"), turnOn("mac", "other", "/other"), turnOn("mac", "last")} {
		if ok, _ := m.TryAcquire(turn); ok != (i == 0 || i == 2) {
			t.Fatalf("%s started: %v", turn.SessionID, ok)
		}
	}
	if n, held := m.place("mac", "same"); n != 1 || held {
		t.Errorf("place %d, held %v", n, held)
	}
	if got := m.Complete("mac", "other"); len(got) != 1 || got[0].SessionID != "last" {
		t.Fatalf("started %+v", got)
	}
	if got := m.Complete("mac", "last"); len(got) != 0 {
		t.Fatalf("two at once in one directory: %+v", got)
	}
	if n, held := m.place("mac", "same"); n != 1 || !held {
		t.Errorf("place %d, held %v", n, held)
	}
	if got := m.Complete("mac", "holds"); len(got) != 1 || got[0].SessionID != "same" {
		t.Fatalf("started %+v", got)
	}
}

func TestEachDeviceHasSlotsOfItsOwn(t *testing.T) {
	m := NewSlotManager(0)
	for i := range 6 {
		ok, _ := m.TryAcquire(turnOn("mac", domain.SessionID(fmt.Sprint("job", i)), "background"))
		if want := i < turnsPerDevice-1; ok != want {
			t.Fatalf("background turn %d started: %v", i, ok)
		}
	}
	if ok, _ := m.TryAcquire(turnOn("mac", "question")); !ok {
		t.Error("a question waits behind background work")
	}
	if ok, _ := m.TryAcquire(turnOn("mbp", "elsewhere", "background")); !ok {
		t.Error("a busy device holds up another one")
	}
	if m.spare("mac") || !m.spare("mbp") {
		t.Error("the busy one looks free")
	}
	m.SetCaps(map[domain.NodeID]int{"mac": 7})
	if got := m.Next("mac"); len(got) != 2 {
		t.Errorf("with room for two more %d started", len(got))
	}
	if s := m.Status("mbp"); s.SlotCap != turnsPerDevice {
		t.Errorf("the other device changed too: %+v", s)
	}
}

func TestLongJobsSpreadOverTheDevices(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		h := newTestHub(t)
		mac, mbp := newStopDevice(t, h, "mac"), newStopDevice(t, h, "mbp")
		if pinned {
			if _, err := h.UpdateRuntimeConfig(t.Context(), domain.RuntimeConfig{DefaultNode: "mac"}); err != nil {
				t.Fatal(err)
			}
		}
		got := map[domain.NodeID]int{}
		for i := range 5 {
			res := chat(t, h, fmt.Sprintf("整理第 %d 份资料", i+1), nil)
			if res.Queued {
				t.Errorf("default device %v: number %d waits while there is room", pinned, i+1)
			}
			got[res.NodeID]++
		}
		if got[mac.id] != 3 || got[mbp.id] != 2 {
			t.Errorf("default device %v: %v", pinned, got)
		}
		if tied := chat(t, h, "改一下这个目录", map[string]string{"cwd": "/work/only-here"}); pinned && tied.NodeID != mac.id {
			t.Errorf("work in a directory of the default device went to %s", tied.NodeName)
		}
	}
}

func TestProgressTellsWaitingFromRunning(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	oneAtATime(t, h)
	first := chat(t, h, "跑一遍测试", nil)
	mac.dispatched(1)
	second := chat(t, h, "再写份说明", nil)
	doing := func() (out []string) {
		t.Helper()
		p, err := h.progress(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range p.Doing {
			out = append(out, string(item.Thread)+" "+item.Phase+" "+item.Detail)
		}
		return out
	}
	if got, want := doing(), []string{string(first.ThreadID) + " running 正在执行", string(second.ThreadID) + " queued 排队中，第 1 个"}; !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	mac.drop()
	if got := doing(); len(got) != 2 || !strings.Contains(strings.Join(got, "\n"), "不在线，还不知道做到哪了") || !strings.Contains(strings.Join(got, "\n"), "不在线，回来后再开始") {
		t.Errorf("with the device away: %q", got)
	}
}

func TestOwnerSetsHowMuchADeviceDoesAtOnce(t *testing.T) {
	h := newTestHub(t)
	oneAtATime(t, h)
	mac := newStopDevice(t, h, "mac")
	chat(t, h, "跑一遍测试", nil)
	mac.dispatched(1)
	if res := chat(t, h, "再写份说明", nil); !res.Queued {
		t.Fatal("not queued")
	}
	for _, bad := range []int{0, 21, -1} {
		if w := webCall(t, h, "PATCH", "/api/v1/nodes/"+string(mac.id), map[string]any{"turns": bad}, nil); w.Code != http.StatusBadRequest {
			t.Errorf("%d turns: %d", bad, w.Code)
		}
	}
	w := webCall(t, h, "PATCH", "/api/v1/nodes/"+string(mac.id), map[string]any{"turns": 2}, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"SlotCap":2`) || !strings.Contains(w.Body.String(), `"Name":"mac"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac.dispatched(2)
	again := New(h.store, h.vault, Config{})
	if _, err := again.prepareDeliveries(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := again.slots.Status(mac.id); s.SlotCap != 2 {
		t.Errorf("after a restart %+v", s)
	}
}
