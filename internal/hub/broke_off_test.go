package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// A conversation whose device went away in the middle of a turn can be put away
// like one that failed. The next time it breaks off it is there again.
func TestWhatBrokeOffCanBePutAway(t *testing.T) {
	h, mac := ownerDesk(t)
	res := chat(t, h, "核对账单", map[string]string{"harness": "cc"})
	broken := func(n int) string {
		t.Helper()
		if err := h.store.UpdateSessionStatus(t.Context(), mac.dispatched(n).SessionID, domain.SessionOutcomeUnknown, "", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := h.store.UpdateThreadState(t.Context(), mac.dispatched(n).SessionID, domain.SlotReleased, "outcome_unknown"); err != nil {
			t.Fatal(err)
		}
		p := board(t, h)
		if len(p.Interrupted) != 1 || p.Interrupted[0].Thread != res.ThreadID || p.Interrupted[0].Message == "" {
			t.Fatalf("%+v", p.Interrupted)
		}
		return p.Interrupted[0].Message
	}
	first := broken(1)
	if w := webCall(t, h, "POST", "/api/v1/progress/seen", map[string]string{"message_id": first}, viaDomain); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if p := board(t, h); len(p.Interrupted) != 0 {
		t.Fatalf("still there: %+v", p.Interrupted)
	}
	if got := openThread(t, h, res.ThreadID); got.Thread.Status != "outcome_unknown" {
		t.Fatalf("putting it away has changed the conversation: %s", got.Thread.Status)
	}
	sayOnWeb(viaDomain)(t, h, res.ThreadID, "继续")
	if again := broken(2); again == first {
		t.Fatal("the second time goes by the number of the first")
	}
}
