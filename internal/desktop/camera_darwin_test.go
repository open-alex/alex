package desktop

import "testing"

func TestHowAMacStands(t *testing.T) {
	for _, c := range []struct {
		desktop  bool
		displays int
		allowed  bool
		want     string
	}{
		{false, 0, false, NoScreen},
		{true, 0, false, NoDisplay}, // before the consent, which nobody could give without one
		{true, 0, true, NoDisplay},
		{true, 1, false, NotAllowed},
		{true, 1, true, Ready},
	} {
		if got := stateOf(c.desktop, c.displays, c.allowed); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}
