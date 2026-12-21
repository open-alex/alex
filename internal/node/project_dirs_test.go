package node

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestProjectDirectoryPolicy(t *testing.T) {
	nodeDir := t.TempDir()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	ctx := t.Context()
	browse := func(path string) (protocol.ProjectDirResult, error) {
		return browseProjectDir(ctx, nodeDir, protocol.ProjectDirRequest{Path: path})
	}
	if _, err := browse(""); err == nil {
		t.Fatal("no policy should deny")
	}
	raw, _ := json.Marshal([]string{root})
	if err := os.WriteFile(filepath.Join(nodeDir, "project-roots.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"前端 空格", ".hidden", "svn/.svn", "app/sub"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec.CommandContext(ctx, "git", "init", "-q", filepath.Join(root, "app")).Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("not browsable"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	got, err := browse("")
	if err != nil || got.Path != root || got.Parent != "" || got.Total != 3 {
		t.Fatalf("unexpected top: %+v %v", got, err)
	}
	for _, path := range []string{"~/outside", "~/../", "~/.missing", "~/note.txt", "relative"} {
		if _, err := browse(path); err == nil {
			t.Errorf("accepted %s", path)
		}
	}
	got, err = browse("~/app/sub")
	if err != nil || got.VCS != "git" || got.GitRoot != filepath.Join(root, "app") {
		t.Fatalf("git %v %v", got, err)
	}
	got, err = browse("~/svn")
	if err != nil || got.VCS != "svn" {
		t.Fatalf("svn %v %v", got, err)
	}
	got, err = browseProjectDir(ctx, nodeDir, protocol.ProjectDirRequest{Hidden: true, Filter: "HIDDEN"})
	if err != nil || got.Total != 1 || got.Entries[0].Name != ".hidden" {
		t.Fatalf("filter %v %v", got, err)
	}
	got, err = browse("~/前端 空格")
	if err != nil || !strings.HasSuffix(got.Path, "/前端 空格") || got.Parent != root {
		t.Fatalf("non-ascii %v %v", got, err)
	}
}
