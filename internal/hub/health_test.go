package hub

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

func TestHealthOwnerAndTiming(t *testing.T) {
	h := newTestHub(t)
	h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	ctx := t.Context()
	now := time.Now()
	h.health.past = map[int64]healthPoint{}
	body := map[string]any{"push": []int{1, 2, 3, 10}, "click": []int{100, 110, 120, 150}, "idle": 1000}
	for _, via := range []func(*http.Request){viaLocal, viaDomain} {
		if w := webCall(t, h, "POST", "/api/v1/health/timing", body, via); w.Code != 200 {
			t.Fatalf("timing %d: %s", w.Code, w.Body)
		}
		collectHealth(ctx, h, now)
		var r healthReport
		w := webCall(t, h, "GET", "/api/v1/health", nil, via)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil || !r.DB || len(r.History) != 1 {
			t.Fatalf("snapshot %d %s", w.Code, w.Body)
		}
		v := r.History[0].Latency
		if v[pushTime] == nil || *v[pushTime] != 10 || v[clickTime] == nil || *v[clickTime] != 120 || v[requestTime] != nil {
			t.Fatalf("percentiles or self-observation: %+v", v)
		}
	}
	for _, path := range []string{"/api/v1/health", "/api/v1/health/timing"} {
		method := "GET"
		if path != "/api/v1/health" {
			method = "POST"
		}
		if w := webCall(t, h, method, path, body, func(r *http.Request) { viaDomain(r); r.Header.Del("Cookie") }); w.Code == 200 {
			t.Fatal("missing owner cookie", path)
		}
	}
}

func TestHealthSampling(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	h.health.past = map[int64]healthPoint{}
	start := time.Now().Truncate(time.Minute)
	const id domain.NodeID = "desk"
	waits := 0
	h.store.ObserveWriteWait(func(d time.Duration) { waits++ })
	if e := h.store.UpsertNode(ctx, domain.Node{ID: id, Name: "Desk"}); e != nil || waits == 0 {
		t.Fatal(e, waits)
	}
	nc := &nodeConn{nodeID: id, registered: true}
	h.nodes.conns[id] = nc
	collectHealth(ctx, h, start)
	if d := h.health.latest.Devices[0]; !d.Online || d.Resources != nil {
		t.Fatal("older device", d)
	}
	load := 1.6
	nc.sample = &protocol.ResourceSample{Load: &load}
	nc.sampled = start.Add(time.Minute)
	collectHealth(ctx, h, nc.sampled)
	if h.health.latest.History[1].Load[id] != load {
		t.Fatal("missing heartbeat")
	}
	collectHealth(ctx, h, start.Add(3*time.Minute))
	if h.health.latest.Devices[0].Resources != nil {
		t.Fatal("expired reading reused")
	}
	delete(h.nodes.conns, id)
	h.health.disconnected(id, start.Add(4*time.Minute))
	collectHealth(ctx, h, start.Add(4*time.Minute))
	collectHealth(ctx, h, start.Add(4*time.Minute+time.Second))
	r := h.health.latest
	if len(r.History) != 4 || len(r.History[3].Load) != 0 || r.Devices[0].Drops != 1 || r.Devices[0].Online || r.Devices[0].Resources != nil {
		t.Fatalf("gap or stale device: %+v", r)
	}
	kept, e := h.store.SystemStates(ctx, minutePrefix)
	if e != nil || len(kept) != 4 {
		t.Fatal("minute history", len(kept), e)
	}
	collectHealth(ctx, h, start.Add(25*time.Hour))
	if r = h.health.latest; len(r.History) != 1 || r.Devices[0].Drops != 0 {
		t.Fatal("retention")
	}
}

// Whether work is spread well shows only if a session counts for the device that
// was chosen for it, and not again when it begins anew where it was.
func TestHealthCountsWhatEachDeviceWasGiven(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	h.health.past = map[int64]healthPoint{}
	now := time.Now().Truncate(time.Minute).Add(30 * time.Second)
	for _, id := range []domain.NodeID{"desk", "box", "away"} {
		if err := h.store.UpsertNode(ctx, domain.Node{ID: id, Name: string(id)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []struct {
		thread domain.ThreadID
		node   domain.NodeID
		ago    time.Duration
	}{
		{"old", "desk", 25 * time.Hour}, // before the day that is shown
		{"old", "desk", 3 * time.Minute},
		{"new", "desk", 2 * time.Minute},
		{"new", "desk", time.Minute}, // begun anew in place
		{"new", "box", 0},            // moved
		{"other", "box", 0},
	} {
		if _, err := h.store.CreateSession(ctx, domain.Session{ThreadID: s.thread, NodeID: s.node, Harness: domain.HarnessFake, CreatedAt: now.Add(-s.ago)}); err != nil {
			t.Fatal(err)
		}
	}
	h.nodes.conns["desk"] = &nodeConn{nodeID: "desk", registered: true}
	h.nodes.conns["box"] = &nodeConn{nodeID: "box", registered: true}
	h.slots.SetCaps(map[domain.NodeID]int{"desk": 1})
	h.slots.TryAcquire(QueuedTurn{NodeID: "desk", SessionID: "a"})
	h.slots.TryAcquire(QueuedTurn{NodeID: "desk", SessionID: "b"})
	collectHealth(ctx, h, now)
	r, minute := h.health.latest, now.Unix()/60
	if want := map[domain.NodeID]map[int64]int{"desk": {minute - 2: 1}, "box": {minute: 2}}; !reflect.DeepEqual(r.Assigned, want) {
		t.Fatalf("assigned %v, want %v", r.Assigned, want)
	}
	// One that is away has no reading. One with nothing to do reads zero.
	if got, want := r.History[0].Turns, map[domain.NodeID]int{"desk": 2, "box": 0}; !reflect.DeepEqual(got, want) {
		t.Fatalf("running or queued %v, want %v", got, want)
	}
}

func TestHealthOutcomesAndBackup(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	now := time.Now().Truncate(time.Minute)
	for _, s := range []string{"pending", "sent", "failed", "needs_review", "canceled"} {
		if _, err := h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: s, Status: s, CreatedAt: now.Add(-time.Hour), UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.CreateTrigger(ctx, domain.Trigger{AgentID: ag.ID, Kind: "interval", State: domain.TriggerState{Fault: &domain.TriggerFault{Kind: "stopped", Times: 3, At: now}}}); err != nil {
		t.Fatal(err)
	}
	r := &healthReport{}
	sampleServices(ctx, h, now, r)
	if r.Backup != nil || r.Messages == nil || r.Messages.Sent != 1 || r.Messages.Failed != 1 || r.Messages.Pending != 1 || r.Messages.Review != 1 || r.Messages.Canceled != 1 || r.Messages.ByMinute[now.Unix()/60] != 2 || len(r.Messages.FailedAt) != 1 || len(r.Schedules) != 1 || r.Schedules[0].Failures != 3 {
		t.Fatalf("service state: %+v %+v", r, r.Messages)
	}
	dir := filepath.Dir(h.store.Path())
	snapshot := filepath.Join(dir, "before.zip")
	if err = os.WriteFile(snapshot, []byte("contents"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, ".last-release-snapshot"), []byte(snapshot), 0600); err != nil {
		t.Fatal(err)
	}
	sampleServices(ctx, h, now, r)
	if r.Backup == nil {
		t.Fatal("missing snapshot")
	}
	if _, err = h.store.Writer().Exec("CREATE TRIGGER broken BEFORE INSERT ON system_state BEGIN SELECT RAISE(ABORT,'write failed'); END"); err != nil {
		t.Fatal(err)
	}
	if persistPoint(ctx, h.store, healthPoint{Minute: 1}) {
		t.Fatal("reported success on write error")
	}
}

func TestHealthRegistrationAndHeartbeat(t *testing.T) {
	h := newTestHub(t)
	node := newStopDevice(t, h, "desk")
	ctx := t.Context()
	started := time.Now().UTC().Truncate(time.Second)
	initial, five := 0.35, 1.65
	node.send(protocol.WireMessage{ID: "again", Method: protocol.MethodNodeRegister}, protocol.NodeRegisterParams{
		ProtocolVersion: version.ProtocolVersion, NodeName: "desk", Version: "3.0.1",
		UpdatePlatform: "linux/arm64", UpdateInterrupts: true, Restarts: true, Service: "systemd", StartedAt: started,
		Forks: true, Desk: true, MakesDirs: true, BuildDate: started.Format(time.RFC3339),
		Sample: &protocol.ResourceSample{Load: &initial},
	})
	waitForCondition(t, 3*time.Second, func() bool {
		h.nodes.mu.RLock()
		defer h.nodes.mu.RUnlock()
		c := h.nodes.conns[node.id]
		return c != nil && c.sample != nil && c.sample.Load != nil && *c.sample.Load == initial &&
			c.updatePlatform == "linux/arm64" && c.interrupts && c.restarts && c.service == "systemd" &&
			c.started.Equal(started) && c.forks && c.desk && c.makesDirs && c.built == started.Format(time.RFC3339)
	}, "resources alongside update and work capabilities")
	beat := func(one float64, sample *protocol.ResourceSample) healthPoint {
		node.sendContext(ctx, protocol.WireMessage{Method: protocol.MethodNodeHeartbeat}, protocol.NodeHeartbeatParams{Load: one, Resources: sample})
		waitForCondition(t, 3*time.Second, func() bool {
			nodes, err := h.nodes.byLoad(ctx)
			return err == nil && len(nodes) == 1 && nodes[0].Load == one
		}, "scheduler's one-minute load")
		var point healthPoint
		sampleDevices(ctx, h, h.now(), &healthReport{}, &point)
		return point
	}
	if p := beat(0.2, &protocol.ResourceSample{Load: &five}); p.Load[node.id] != five {
		t.Fatal("five-minute load changed", p.Load)
	}
	if p := beat(0.4, nil); len(p.Load) != 0 {
		t.Fatal("a missing reading reused scheduler or older load", p.Load)
	}
}

func TestHealthMainBotConnection(t *testing.T) {
	p := newProfilePage(t, nil)
	read := func() *channelHealth {
		r := &healthReport{}
		sampleServices(t.Context(), p.h, time.Now(), r)
		return r.Feishu
	}
	waitForCondition(t, 4*time.Second, func() bool {
		f := read()
		return f != nil && f.Connected != nil && *f.Connected && p.town.connected("cli_test")
	}, "main bot WebSocket ready")
	p.h.StopFeishu(t.Context())
	if f := read(); f == nil || f.Connected == nil || *f.Connected || f.Since == 0 {
		t.Fatalf("stopped main bot: %+v", f)
	}
	if _, err := p.h.SaveFeishuConfigWithSecret(t.Context(), domain.FeishuConfig{
		Enabled: true, Mode: "http", BaseURL: p.mock.srv.URL,
	}, "", true); err != nil {
		t.Fatal(err)
	}
	if f := read(); f == nil || f.Connected != nil || f.Checked || f.Since != 0 {
		t.Fatalf("listener without connection evidence: %+v", f)
	}
}
