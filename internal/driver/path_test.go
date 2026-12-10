package driver_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/driver"
)

func TestResolveBinaryAndDiscoverUnderMinimalPath(t *testing.T) {
	binDir := t.TempDir()
	fakeBin := filepath.Join(binDir, "fake-claude")
	script := "#!/bin/sh\necho 'fake-claude 1.2.3'\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	// Simulate non-login SSH where PATH only contains /usr/bin:/bin.
	t.Setenv("PATH", "/usr/bin:/bin")

	resolved, err := driver.ResolveBinary("fake-claude", []string{binDir})
	if err != nil {
		t.Fatalf("ResolveBinary: %v", err)
	}
	if resolved != fakeBin {
		t.Fatalf("expected %q, got %q", fakeBin, resolved)
	}

	drivers := driver.DiscoverAvailableDrivers(context.Background(), []driver.InstanceProfile{
		{ID: "fake-claude", Kind: "claude-code", Binary: "fake-claude"},
		{ID: "missing-cli", Kind: "codex", Binary: "definitely-not-installed-xyz"},
		{ID: "mock", Kind: "mock"},
	}, []string{binDir}, nil)

	if _, ok := drivers["fake-claude"]; !ok {
		t.Fatalf("expected fake-claude to be discovered via extraPaths")
	}
	if _, ok := drivers["missing-cli"]; ok {
		t.Fatalf("did not expect missing-cli to be discovered")
	}
	if _, ok := drivers["mock"]; !ok {
		t.Fatalf("expected mock driver to always be available")
	}
}
