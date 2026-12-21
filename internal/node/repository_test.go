package node

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRepositoryScanScope(t *testing.T) {
	ctx := t.Context()
	node := t.TempDir()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	outside := t.TempDir()
	if _, err := scanRepositories(ctx, node, ""); err == nil {
		t.Fatal("missing grant")
	}
	b, _ := json.Marshal([]string{root})
	if err := os.WriteFile(filepath.Join(node, "project-roots.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{outside, filepath.Join(root, ".hidden"), filepath.Join(root, "src", "repo"), filepath.Join(root, "vendor", "third")} {
		if err := exec.CommandContext(ctx, "git", "init", "-q", path).Run(); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{outside, filepath.Join(root, "alias"), "/", "."} {
		if _, e := scanRepositories(ctx, node, path); e == nil {
			t.Fatal("invalid path accepted")
		}
	}
	result, e := scanRepositories(ctx, node, "")
	if e != nil || len(result.Paths) != 1 || result.Paths[0] != filepath.Join(root, "src", "repo") {
		t.Fatal(result, e)
	}
}
