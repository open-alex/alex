package hub

import (
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// The terminal would write in the same directory as the turn that runs.
func TestTakeOverOnlyOnceTheTurnStopped(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "核对账单", nil)
	cmd := mac.dispatched(1)
	path := "/api/v1/threads/" + string(res.ThreadID) + "/detach"
	if w := webCall(t, h, http.MethodPost, path, map[string]any{}, nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "先停下它") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	if w := webCall(t, h, http.MethodPost, path, map[string]any{}, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
