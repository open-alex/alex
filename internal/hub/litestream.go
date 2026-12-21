package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const litestreamConfigKey = "litestream_config"

// LitestreamConfig configures incremental WAL replication for Hub's alex.db (excluding cache/sag2.db).
type LitestreamConfig struct {
	Enabled      bool   `json:"enabled"`
	ReplicaURL   string `json:"replica_url"`
	SyncInterval string `json:"sync_interval,omitempty"`
	Retention    string `json:"retention,omitempty"`
	ConfigPath   string `json:"config_path,omitempty"`
}

// LitestreamStatus reports binary availability and generated config state without breaking Hub startup.
type LitestreamStatus struct {
	BinaryAvailable bool     `json:"binary_available"`
	BinaryPath      string   `json:"binary_path,omitempty"`
	Status          string   `json:"status"` // "unavailable" | "available" | "configured"
	DBPath          string   `json:"db_path"`
	ExcludedPaths   []string `json:"excluded_paths"`
	ConfigPath      string   `json:"config_path"`
	ConfigExists    bool     `json:"config_exists"`
	ReplicaURL      string   `json:"replica_url,omitempty"`
	Message         string   `json:"message,omitempty"`
}

func (h *Hub) defaultLitestreamConfigPath() string {
	if h.cfg.HomeDir != "" {
		return filepath.Join(h.cfg.HomeDir, "hub", "litestream.yml")
	}
	return filepath.Join(filepath.Dir(h.store.Path()), "litestream.yml")
}

// GetLitestreamConfig returns persisted Litestream config.
func (h *Hub) GetLitestreamConfig(ctx context.Context) LitestreamConfig {
	cfg := LitestreamConfig{
		SyncInterval: "1s",
		Retention:    "24h",
		ConfigPath:   h.defaultLitestreamConfigPath(),
	}
	if raw, err := h.store.GetSystemState(ctx, litestreamConfigKey); err == nil && strings.TrimSpace(raw) != "" {
		var saved LitestreamConfig
		if json.Unmarshal([]byte(raw), &saved) == nil {
			cfg.Enabled = saved.Enabled
			cfg.ReplicaURL = saved.ReplicaURL
			if saved.SyncInterval != "" {
				cfg.SyncInterval = saved.SyncInterval
			}
			if saved.Retention != "" {
				cfg.Retention = saved.Retention
			}
			if saved.ConfigPath != "" {
				cfg.ConfigPath = saved.ConfigPath
			}
		}
	}
	return cfg
}

// RenderLitestreamYAML builds litestream.yml strictly for alex.db (never cache/sag2.db).
func RenderLitestreamYAML(dbPath string, cfg LitestreamConfig) (string, error) {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return "", fmt.Errorf("db path required")
	}
	if strings.Contains(filepath.ToSlash(dbPath), "sag2.db") {
		return "", fmt.Errorf("refusing to replicate derived index %q via litestream", dbPath)
	}
	replicaURL := strings.TrimSpace(cfg.ReplicaURL)
	if replicaURL == "" {
		return "", fmt.Errorf("replica_url required")
	}
	syncInterval := strings.TrimSpace(cfg.SyncInterval)
	if syncInterval == "" {
		syncInterval = "1s"
	}
	retention := strings.TrimSpace(cfg.Retention)
	if retention == "" {
		retention = "24h"
	}
	return fmt.Sprintf(`# Managed by Alex Hub
# Replicates primary Hub SQLite WAL database only.
# Derived index cache/sag2.db is intentionally EXCLUDED (rebuildable from Markdown).
dbs:
  - path: %q
    replicas:
      - url: %q
        sync-interval: %s
        retention: %s
`, dbPath, replicaURL, syncInterval, retention), nil
}

// SaveLitestreamConfig persists Litestream config and writes litestream.yml safely.
func (h *Hub) SaveLitestreamConfig(ctx context.Context, cfg LitestreamConfig) (LitestreamStatus, error) {
	defPath := h.defaultLitestreamConfigPath()
	if strings.TrimSpace(cfg.ConfigPath) == "" {
		cfg.ConfigPath = defPath
	} else {
		baseDir := filepath.Clean(filepath.Dir(defPath))
		cleanTarget := filepath.Clean(cfg.ConfigPath)
		rel, rErr := filepath.Rel(baseDir, cleanTarget)
		if rErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return LitestreamStatus{}, fmt.Errorf("config_path must stay inside %q", baseDir)
		}
		cfg.ConfigPath = cleanTarget
	}
	if cfg.SyncInterval == "" {
		cfg.SyncInterval = "1s"
	}
	if cfg.Retention == "" {
		cfg.Retention = "24h"
	}
	yamlBody, err := RenderLitestreamYAML(h.store.Path(), cfg)
	if err != nil {
		return LitestreamStatus{}, err
	}
	if err := os.MkdirAll(filepath.Dir(cfg.ConfigPath), 0o700); err != nil {
		return LitestreamStatus{}, err
	}
	if err := os.WriteFile(cfg.ConfigPath, []byte(yamlBody), 0o600); err != nil {
		return LitestreamStatus{}, err
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return LitestreamStatus{}, err
	}
	if err := h.store.SetSystemState(ctx, litestreamConfigKey, string(b)); err != nil {
		return LitestreamStatus{}, err
	}
	return h.LitestreamStatus(ctx), nil
}

// LitestreamStatus probes the local `litestream` binary gracefully (never fails Hub startup).
func (h *Hub) LitestreamStatus(ctx context.Context) LitestreamStatus {
	cfg := h.GetLitestreamConfig(ctx)
	dbPath := h.store.Path()
	excluded := []string{
		filepath.Join(filepath.Dir(filepath.Dir(dbPath)), "cache", "sag2.db"),
	}
	if h.cfg.HomeDir != "" {
		excluded = []string{filepath.Join(h.cfg.HomeDir, "hub", "cache", "sag2.db")}
	}
	st := LitestreamStatus{
		Status:        "unavailable",
		DBPath:        dbPath,
		ExcludedPaths: excluded,
		ConfigPath:    cfg.ConfigPath,
		ReplicaURL:    cfg.ReplicaURL,
	}
	if _, err := os.Stat(cfg.ConfigPath); err == nil {
		st.ConfigExists = true
	}
	if bin, err := exec.LookPath("litestream"); err == nil {
		st.BinaryAvailable = true
		st.BinaryPath = bin
		if st.ConfigExists && cfg.ReplicaURL != "" {
			st.Status = "configured"
			st.Message = "litestream binary found and config generated (sag2.db excluded)"
		} else {
			st.Status = "available"
			st.Message = "litestream binary available; configure replica_url to generate litestream.yml"
		}
	} else {
		st.Message = "litestream binary not found on PATH (optional; Hub runs normally without it)"
	}
	return st
}
