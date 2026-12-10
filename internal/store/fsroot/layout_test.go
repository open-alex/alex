package fsroot_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/store/fsroot"
)

func TestHubAndNodeLayoutIsolationAndLocks(t *testing.T) {
	t.Parallel()
	homeDir := t.TempDir()
	home, err := fsroot.ResolveHome(homeDir)
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}

	// Open two independent Hubs on the same machine under one $ALEX_HOME.
	hubProd, err := home.OpenHub("prod", true)
	if err != nil {
		t.Fatalf("OpenHub prod: %v", err)
	}
	defer func() { _ = hubProd.Close() }()

	hubDev, err := home.OpenHub("dev", true)
	if err != nil {
		t.Fatalf("OpenHub dev: %v", err)
	}
	defer func() { _ = hubDev.Close() }()

	// Second process attempting to lock the same Hub must fail with ErrInstanceLocked.
	if _, err := home.OpenHub("prod", true); !errors.Is(err, fsroot.ErrInstanceLocked) {
		t.Fatalf("expected ErrInstanceLocked for duplicate hub lock, got %v", err)
	}

	// Atomic write inside os.Root succeeds.
	if err := hubProd.WriteAtomic("brain/spaces/work/knowledge/note.md", []byte("hello"), 0o600); err != nil {
		t.Fatalf("WriteAtomic: %v", err)
	}
	got, err := hubProd.Root.ReadFile("brain/spaces/work/knowledge/note.md")
	if err != nil || string(got) != "hello" {
		t.Fatalf("ReadFile got %q err %v", string(got), err)
	}

	// Path traversal and symlink escape must be blocked.
	if err := hubProd.WriteAtomic("../escape.txt", []byte("bad"), 0o600); err == nil {
		t.Fatal("expected traversal write to fail")
	}
	outsideFile := filepath.Join(homeDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("topsecret"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	symlinkPath := filepath.Join(hubProd.BasePath, "brain", "link.txt")
	if err := os.Symlink(outsideFile, symlinkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := hubProd.Root.ReadFile("brain/link.txt"); err == nil {
		t.Fatal("expected os.Root to reject symlink escaping hub root")
	}

	// Node with two isolated Hub scopes under one $ALEX_HOME.
	nodeRoot, err := home.OpenNode("devbox-1", true)
	if err != nil {
		t.Fatalf("OpenNode: %v", err)
	}
	defer func() { _ = nodeRoot.Close() }()

	scopeA, err := nodeRoot.EnsureHubScope("hub-a")
	if err != nil {
		t.Fatalf("EnsureHubScope hub-a: %v", err)
	}
	scopeB, err := nodeRoot.EnsureHubScope("hub-b")
	if err != nil {
		t.Fatalf("EnsureHubScope hub-b: %v", err)
	}
	if scopeA.JournalDBPath == scopeB.JournalDBPath || scopeA.CredsPath == scopeB.CredsPath {
		t.Fatal("expected distinct journal and credential paths per hub_ref")
	}
}
