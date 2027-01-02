package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

type whereView struct {
	Where struct {
		State string `json:"state"`
		Text  string `json:"text"`
	} `json:"where"`
}

func whereOnPage(t *testing.T, h *Hub, tid domain.ThreadID) (state, text string) {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(tid), nil, nil)
	var v whereView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("read conversation: %d %s", w.Code, w.Body)
	}
	return v.Where.State, v.Where.Text
}

// A computer that lost its power, its network or was closed says nothing more,
// and its connection stays open for minutes or for good.
func TestSilentDeviceIsAway(t *testing.T) {
	h := newTestHub(t)
	h.nodes.silence = 2 * time.Second // a busy computer may take a second to start the work
	inTouch := func(d *stopDevice, active ...domain.SessionID) {
		for t.Context().Err() == nil {
			d.heartbeat(active...)
			time.Sleep(50 * time.Millisecond)
		}
	}
	quiet, steady := newStopDevice(t, h, "quiet"), newStopDevice(t, h, "steady")
	go inTouch(steady)
	job := chat(t, h, "生成压测报表", map[string]string{"node": "quiet"})
	cmd := quiet.dispatched(1)
	began := time.Now()
	for h.nodes.IsOnline(quiet.id) && time.Since(began) < 10*time.Second {
		time.Sleep(50 * time.Millisecond)
	}
	if h.nodes.IsOnline(quiet.id) {
		t.Fatal("nothing heard from the device, yet it is still shown online")
	}
	time.Sleep(600 * time.Millisecond)
	if !h.nodes.IsOnline(steady.id) {
		t.Fatal("a device that keeps in touch was dropped")
	}

	if state, text := whereOnPage(t, h, job.ThreadID); state != "offline" || !strings.Contains(text, "不在线，还不知道做到哪了") {
		t.Fatalf("the conversation says %q %q", state, text)
	}
	other := chat(t, h, "整理会议纪要", nil)
	if got := steady.dispatched(1); got.SessionID != other.SessionID {
		t.Fatalf("new work went to %s, want %s", got.SessionID, other.SessionID)
	}
	if v := openThread(t, h, job.ThreadID); v.Session.Status != domain.SessionRunning {
		t.Fatalf("given up as %s, though it may still run there", v.Session.Status)
	}

	quiet.connect(cmd.SessionID)
	go inTouch(quiet, cmd.SessionID)
	quiet.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "报表做好了"}))
	quiet.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	v := openThread(t, h, job.ThreadID)
	if v.Session.Status != domain.SessionCompleted || strings.Count(v.said(), "报表做好了") != 1 {
		t.Fatalf("after its return: %s\n%s", v.Session.Status, v.said())
	}
	if state, _ := whereOnPage(t, h, job.ThreadID); state != "" {
		t.Fatalf("a finished turn is still somewhere: %s", state)
	}
}

func lastSeen(t *testing.T, h *Hub, id domain.NodeID, at time.Time) {
	t.Helper()
	// The socket leaves the live set before ServeWS records the disconnect.
	// Move the clock only after its write to last_seen_at, or that write can
	// overwrite the simulated outage just as the reconciliation starts.
	waitForCondition(t, 3*time.Second, func() bool {
		n, err := h.store.GetNode(t.Context(), id)
		return err == nil && n.Status == domain.NodeOffline && !h.nodes.IsOnline(id)
	}, "device disconnect persisted")
	if _, err := h.store.Writer().ExecContext(t.Context(), "UPDATE nodes SET last_seen_at=? WHERE id=?", at.UTC().Format(time.RFC3339Nano), id); err != nil {
		t.Fatal(err)
	}
}

func TestTurnIsGivenUpOnceItsDeviceIsAwayForADay(t *testing.T) {
	h := newTestHub(t)
	oneAtATime(t, h)
	now := time.Now()
	h.SetClock(func() time.Time { return now })
	mac := newStopDevice(t, h, "mac")
	ran := chat(t, h, "生成压测报表", nil)
	cmd := mac.dispatched(1)
	waits := chat(t, h, "整理会议纪要", nil)
	mac.drop()

	var hub awake
	pass := func(d time.Duration) {
		for end := now.Add(d); now.Before(end); now = now.Add(time.Minute) {
			hub.settle(t.Context(), h)
		}
	}
	lastSeen(t, h, mac.id, now)
	pass(23 * time.Hour)
	if v := openThread(t, h, ran.ThreadID); v.Session.Status != domain.SessionRunning {
		t.Fatalf("given up within the day: %s", v.Session.Status)
	}
	pass(2 * time.Hour)
	v := openThread(t, h, ran.ThreadID)
	if v.Session.Status != domain.SessionOutcomeUnknown || !strings.Contains(v.said(), "一天没有回来") {
		t.Fatalf("after more than a day: %s\n%s", v.Session.Status, v.said())
	}
	if left, err := h.store.OpenDeliveries(t.Context()); err != nil || len(left) != 1 || left[0].Item.SessionID != waits.SessionID {
		t.Fatalf("what never left the Hub has to wait on, and only that: %+v %v", left, err)
	}

	// It did finish after all.
	mac.connect()
	if next := mac.dispatched(2); next.SessionID != waits.SessionID {
		t.Fatalf("back with room for one, yet %s was started", next.SessionID)
	}
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "报表做好了"}))
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	if v = openThread(t, h, ran.ThreadID); v.Session.Status != domain.SessionCompleted || strings.Count(v.said(), "报表做好了") != 1 {
		t.Fatalf("the late answer: %s\n%s", v.Session.Status, v.said())
	}
}

// While the Hub's own computer sleeps, no device can reach it. The time that
// passed meanwhile says nothing about them.
func TestSleepOfTheHubIsNotAnAwayDevice(t *testing.T) {
	h := newTestHub(t)
	now := time.Now()
	h.SetClock(func() time.Time { return now })
	mac := newStopDevice(t, h, "mac")
	ran := chat(t, h, "生成压测报表", nil)
	mac.dispatched(1)
	mac.drop()
	lastSeen(t, h, mac.id, now)
	status := func() domain.SessionStatus { return openThread(t, h, ran.ThreadID).Session.Status }

	var hub awake
	hub.settle(t.Context(), h)
	for range 20 {
		now = now.Add(time.Minute)
		hub.settle(t.Context(), h)
	}
	now = now.Add(48 * time.Hour)
	for range 5 {
		hub.settle(t.Context(), h)
		now = now.Add(time.Minute)
	}
	if status() != domain.SessionRunning {
		t.Fatal("given up right after waking up")
	}
	now = now.Add(-72 * time.Hour) // the clock was wrong and is set right
	hub.settle(t.Context(), h)
	now = now.Add(72 * time.Hour)
	hub.settle(t.Context(), h)
	if status() != domain.SessionRunning {
		t.Fatal("given up because the clock was moved")
	}
	for range 15 {
		now = now.Add(time.Minute)
		hub.settle(t.Context(), h)
	}
	if status() != domain.SessionOutcomeUnknown {
		t.Fatal("still waiting for a device that had its time to come back")
	}
}

func TestMissionStepIsLeftToTheOwnerOnceItsDeviceIsGone(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	now := time.Now()
	h.SetClock(func() time.Time { return now })
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: "对账", AgentID: ag.ID}, "对账", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	w := webCall(t, h, "POST", "/api/v1/missions/"+string(m.ID)+"/instruct", map[string]string{"instruction": "核对账单口径", "harness": "fake"}, nil)
	if w.Code >= 300 {
		t.Fatalf("instruct: %d %s", w.Code, w.Body)
	}
	cmd := mac.dispatched(1)
	mac.drop()
	lastSeen(t, h, mac.id, now.Add(-25*time.Hour))
	if n, err := h.ReconcileOfflineOrphans(t.Context(), deviceGone); err != nil || n != 1 {
		t.Fatalf("settled %d: %v", n, err)
	}
	items, err := h.store.ListMissionMailbox(t.Context(), m.ID)
	if err != nil || len(items) != 1 || items[0].CommandID != cmd.CommandID || items[0].Status != "needs_review" {
		t.Fatalf("the step: %+v %v", items, err)
	}
	if err := h.reviewRun(t.Context(), m.ID, items[0].ID); err != nil {
		t.Fatalf("the owner has looked and wants to go on: %v", err)
	}
	var state string
	if err := h.store.Reader().QueryRowContext(t.Context(), "SELECT delivery FROM instructions WHERE id=?", cmd.CommandID).Scan(&state); err != nil || state != "needs_review" {
		t.Fatalf("delivery is %q: %v", state, err)
	}
}
