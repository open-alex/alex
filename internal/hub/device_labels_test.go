package hub

import (
	"maps"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

// What a device finds out about itself follows the device, until the owner says otherwise.
func TestLabelsADeviceFindsGiveWayToTheOwners(t *testing.T) {
	h, mac := ownerDesk(t)
	type labels = map[string]string
	starts := 0
	registers := func(given, found labels) labels {
		t.Helper()
		starts++
		up := time.Now().Add(time.Duration(starts) * time.Hour).Truncate(time.Second)
		mac.send(protocol.WireMessage{ID: "again", Method: protocol.MethodNodeRegister}, protocol.NodeRegisterParams{
			ProtocolVersion: version.ProtocolVersion, NodeName: "mac", StartedAt: up, Labels: given, Detected: found})
		waitForCondition(t, 3*time.Second, func() bool {
			s, err := h.store.GetNodeSince(t.Context(), mac.id)
			return err == nil && s.Program.Equal(up)
		}, "the device to register")
		return must(h.store.GetNode(t.Context(), mac.id)).Labels
	}
	owner := func(set labels) {
		t.Helper()
		if w := webCall(t, h, "PATCH", "/api/v1/nodes/"+string(mac.id), map[string]any{"labels": set}, viaLocal); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	is := func(step string, got, want labels) {
		t.Helper()
		if !maps.Equal(got, want) {
			t.Fatalf("%s: %v, want %v", step, got, want)
		}
	}

	owner(labels{"gpu": "rtx"})
	is("his own stays", registers(labels{"os": "linux"}, labels{"display": "gui", "browser": "yes", "gpu": "nvidia"}),
		labels{"os": "linux", "display": "gui", "browser": "yes", "gpu": "rtx"})
	is("it follows the device", registers(nil, labels{"display": "headless", "gpu": "nvidia"}),
		labels{"os": "linux", "display": "headless", "gpu": "rtx"})
	is("an older program does not look", registers(nil, nil),
		labels{"os": "linux", "display": "headless", "gpu": "rtx"})
	owner(labels{"os": "linux", "browser": "no"}) // display and gpu are taken away, browser is written by hand
	for range 2 {
		is("what he removed stays away", registers(nil, labels{"display": "gui", "browser": "yes", "gpu": "nvidia"}),
			labels{"os": "linux", "browser": "no"})
	}
	is("named when it was started", registers(labels{"display": "wall"}, labels{"browser": "yes"}),
		labels{"os": "linux", "browser": "no", "display": "wall"})
	owner(labels{"os": "linux", "browser": "no"})
	is("it repeats what he took away", registers(labels{"display": "wall"}, labels{"browser": "yes"}),
		labels{"os": "linux", "browser": "no"})
	is("started with another", registers(labels{"display": "desk"}, labels{"browser": "yes"}),
		labels{"os": "linux", "browser": "no", "display": "desk"})

	if err := h.store.DeleteNode(t.Context(), mac.id); err != nil {
		t.Fatal(err)
	}
	if left := must(h.store.GetNodeDetected(t.Context(), mac.id)); left != nil {
		t.Fatalf("a device that was removed left %v", left)
	}
}
