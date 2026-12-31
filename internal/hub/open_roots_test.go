package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// A directory the owner has opened on a limited device is worked in as on any
// other device: nothing sets up a home for the turn, which the device would hold.
func TestTurnsInOpenDirectoriesGetNoHomeOfTheirOwn(t *testing.T) {
	k := newTalk(t)
	device := k.h.nodes.conns["nod_test"]
	device.registered, device.managedCodex, device.managedVersion = true, true, 2
	node, err := k.h.store.GetNode(t.Context(), "nod_test")
	if err != nil {
		t.Fatal(err)
	}
	for i := range node.Harnesses {
		if node.Harnesses[i].Harness == domain.HarnessCodex {
			node.Harnesses[i].Capabilities = map[string]any{"full_access": true, "open_roots": []any{"/work"}}
		}
	}
	if err := k.h.store.UpsertNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		mode domain.PermissionMode
		by   string
		dirs []string
		held bool
	}{
		{"words passed on", domain.PermPlan, "", []string{"/work/app"}, false},
		{"his own", domain.PermAuto, "owner", []string{"/work/app", "/work"}, false},
		{"elsewhere", domain.PermPlan, "", []string{"/other"}, true},
		{"a name that only begins alike", domain.PermPlan, "", []string{"/workshop"}, true},
		{"one scope outside", domain.PermAuto, "owner", []string{"/work/app", "/other"}, true},
		{"a way out", domain.PermAuto, "owner", []string{"/work/../other"}, true},
		{"its own directory", domain.PermAuto, "owner", []string{"."}, true},
		{"nothing said", domain.PermAuto, "owner", nil, true},
		{"somebody else", domain.PermPlan, "outsider", []string{"/work/app"}, true},
	} {
		c, err := k.h.selectSkills(t.Context(), "nod_test", domain.HarnessCodex, tc.mode, tc.by, true, tc.dirs...)
		if err != nil {
			t.Fatal(err)
		}
		if held := c.digest != ""; held != tc.held {
			t.Errorf("%s: held %v", tc.name, held)
		}
	}
}
