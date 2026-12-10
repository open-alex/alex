package node_test

import (
	"testing"

	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/store/fsroot"
)

func TestNodeFileConfigRoundTrip(t *testing.T) {
	t.Parallel()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	nodeRoot, err := home.OpenNode("devbox-1", true)
	if err != nil {
		t.Fatalf("OpenNode: %v", err)
	}
	defer func() { _ = nodeRoot.Close() }()

	// Missing file returns ok=false with nil error.
	if _, ok, err := node.LoadFileConfig(nodeRoot); err != nil || ok {
		t.Fatalf("expected missing node.toml to return (false, nil), got ok=%v err=%v", ok, err)
	}

	want := node.FileConfig{
		NodeID:        "devbox-1",
		Name:          "Linux Devbox 1",
		CapacitySlots: 6,
		MinDiskFreeGB: 10,
		ExtraPath:     []string{"/opt/homebrew/bin", "~/.local/bin"},
		Labels:        map[string]string{"env": "corp", "net": "corp"},
		Hubs: []node.HubTargetConfig{
			{HubRef: "default", HubURL: "https://hub.example.com"},
		},
		Harnesses: []driver.InstanceProfile{
			{ID: "claude-native", Kind: "claude-code", Binary: "claude", PermissionMode: driver.PermissionAuto},
		},
	}
	if err := node.SaveFileConfig(nodeRoot, want); err != nil {
		t.Fatalf("SaveFileConfig: %v", err)
	}

	got, ok, err := node.LoadFileConfig(nodeRoot)
	if err != nil || !ok {
		t.Fatalf("LoadFileConfig: ok=%v err=%v", ok, err)
	}
	if got.Name != want.Name || got.CapacitySlots != 6 || got.FindHubURL("default") != "https://hub.example.com" {
		t.Fatalf("unexpected loaded config: %+v", got)
	}
	if len(got.Harnesses) != 1 || got.Harnesses[0].ID != "claude-native" {
		t.Fatalf("unexpected loaded harnesses: %+v", got.Harnesses)
	}
}
