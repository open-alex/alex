package hub

import "testing"

// steerHeld verifies the default before the owner chooses to interrupt.
func steerHeld(t *testing.T, h *Hub, res SendResult) error {
	t.Helper()
	if !res.Held || res.Steered {
		t.Fatalf("not queued: %+v", res)
	}
	list, err := h.store.Followups(t.Context(), res.ThreadID)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected one waiting message in %s, got %d (%v)", res.ThreadID, len(list), err)
	}
	return sayNow(t.Context(), h, list[0].ID, webOwner)
}

func mustSteer(t *testing.T, h *Hub, res SendResult) {
	t.Helper()
	if err := steerHeld(t, h, res); err != nil {
		t.Fatal(err)
	}
}
