package node

import (
	"errors"
	"fmt"
	"os"

	"github.com/pelletier/go-toml/v2"

	"github.com/open-alex/alex/internal/driver"
	"github.com/open-alex/alex/internal/store/fsroot"
)

const nodeConfigFileName = "node.toml"

// HubTargetConfig describes a Hub registration declared inside node.toml.
type HubTargetConfig struct {
	HubRef string `toml:"hub_ref"`
	HubURL string `toml:"hub_url"`
}

// FileConfig is the static node configuration persisted at $ALEX_HOME/nodes/<node_id>/node.toml.
type FileConfig struct {
	NodeID                string                   `toml:"node_id,omitempty"`
	Name                  string                   `toml:"name,omitempty"`
	CapacitySlots         int                      `toml:"capacity_slots,omitempty"`
	MinDiskFreeGB         int64                    `toml:"min_disk_free_gb,omitempty"`
	NoSandbox             bool                     `toml:"no_sandbox,omitempty"`
	ExtraPath             []string                 `toml:"extra_path,omitempty"`
	SandboxWritablePaths  []string                 `toml:"sandbox_writable_paths,omitempty"`
	AllowedWriteRoots     []string                 `toml:"allowed_write_roots,omitempty"`
	MaxRunToolSteps       int                      `toml:"max_run_tool_steps,omitempty"`
	MaxRunDurationMinutes int                      `toml:"max_run_duration_minutes,omitempty"`
	Labels                map[string]string        `toml:"labels,omitempty"`
	Hubs                  []HubTargetConfig        `toml:"hubs,omitempty"`
	Harnesses             []driver.InstanceProfile `toml:"harnesses,omitempty"`
}

// LoadFileConfig reads node.toml inside the Node's os.Root boundary.
// Returns (zero, false, nil) when node.toml does not exist yet.
func LoadFileConfig(nodeRoot *fsroot.NodeRoot) (FileConfig, bool, error) {
	if nodeRoot == nil || nodeRoot.Root == nil {
		return FileConfig{}, false, nil
	}
	raw, err := nodeRoot.Root.ReadFile(nodeConfigFileName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FileConfig{}, false, nil
		}
		return FileConfig{}, false, fmt.Errorf("node.load_config: %w", err)
	}
	var cfg FileConfig
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return FileConfig{}, false, fmt.Errorf("node.parse_config(%s): %w", nodeConfigFileName, err)
	}
	return cfg, true, nil
}

// SaveFileConfig atomically persists node.toml inside the Node's os.Root boundary (mode 0600).
func SaveFileConfig(nodeRoot *fsroot.NodeRoot, cfg FileConfig) error {
	raw, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("node.marshal_config: %w", err)
	}
	if err := nodeRoot.WriteAtomic(nodeConfigFileName, raw, 0o600); err != nil {
		return fmt.Errorf("node.save_config: %w", err)
	}
	return nil
}

// FindHubURL returns the configured URL for hubRef inside FileConfig, if any.
func (c FileConfig) FindHubURL(hubRef string) string {
	for _, h := range c.Hubs {
		if h.HubRef == hubRef && h.HubURL != "" {
			return h.HubURL
		}
	}
	if len(c.Hubs) == 1 && hubRef == fsroot.DefaultHubID {
		return c.Hubs[0].HubURL
	}
	return ""
}
