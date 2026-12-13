package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestHubCostLimitsAreOptIn(t *testing.T) {
	t.Parallel()
	var home string
	flags := newHubCmd(&home).Flags()
	for _, name := range []string{"max-run-cost", "max-matter-cost", "max-daily-cost"} {
		if got, err := flags.GetFloat64(name); err != nil || got != 0 {
			t.Errorf("--%s default = %v, err = %v, want 0", name, got, err)
		}
	}
}

func TestHubFileConfigAndBackupArchive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() {
		if cErr := hubRoot.Close(); cErr != nil {
			t.Errorf("close hubRoot: %v", cErr)
		}
	}()

	tomlCfg := `
listen = "127.0.0.1:9999"
secure_cookie = true
metrics_token = "secret-metrics"
max_run_cost_usd = 7.5
`
	if err := hubRoot.WriteAtomic("config.toml", []byte(tomlCfg), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}
	if err := hubRoot.WriteAtomic(filepath.Join("brain", "spaces", "personal", "notes", "a.md"), []byte("# Hello\n"), 0o600); err != nil {
		t.Fatalf("write brain doc: %v", err)
	}
	if err := hubRoot.WriteAtomic(filepath.Join("vault", "secrets.json"), []byte("{}"), 0o600); err != nil {
		t.Fatalf("write vault: %v", err)
	}
	if err := hubRoot.WriteAtomic(filepath.Join("blobs", "published", "p1", "index.html"), []byte("<h1>hi</h1>"), 0o600); err != nil {
		t.Fatalf("write published html: %v", err)
	}
	if err := hubRoot.WriteAtomic(filepath.Join("logs", "hub.log"), []byte("should be excluded"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}

	cfg, loaded, err := loadHubFileConfig(hubRoot)
	if err != nil || !loaded {
		t.Fatalf("loadHubFileConfig: loaded=%v err=%v", loaded, err)
	}
	if cfg.Listen != "127.0.0.1:9999" || cfg.SecureCookie == nil || !*cfg.SecureCookie || cfg.MetricsToken != "secret-metrics" || cfg.MaxRunCostUSD == nil || *cfg.MaxRunCostUSD != 7.5 {
		t.Fatalf("unexpected parsed HubFileConfig: %+v", cfg)
	}

	st, err := sqlite.Open(ctx, hubRoot.DBPath(), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() {
		if cErr := st.Close(); cErr != nil {
			t.Errorf("close store: %v", cErr)
		}
	}()

	archivePath := filepath.Join(t.TempDir(), "hub-backup.tar.gz")
	if err := createHubBackupArchive(ctx, hubRoot, st, archivePath, false); err != nil {
		t.Fatalf("createHubBackupArchive: %v", err)
	}

	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer func() {
		if cErr := f.Close(); cErr != nil {
			t.Errorf("close archive: %v", cErr)
		}
	}()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer func() {
		if cErr := gz.Close(); cErr != nil {
			t.Errorf("close gzip: %v", cErr)
		}
	}()

	entries := make(map[string]bool)
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		entries[hdr.Name] = true
	}

	for _, want := range []string{
		"db/alex.db",
		"config.toml",
		"brain/spaces/personal/notes/a.md",
		"vault/secrets.json",
		"blobs/published/p1/index.html",
	} {
		if !entries[want] {
			t.Fatalf("backup archive missing %q (entries=%v)", want, entries)
		}
	}
	if entries["logs/hub.log"] {
		t.Fatalf("backup archive must exclude logs/hub.log")
	}
}
