package node

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestMakesAProjectDirectory(t *testing.T) {
	top := realPath(t.TempDir())
	root := filepath.Join(top, "open")
	outside := filepath.Join(top, "closed")
	for _, dir := range []string{root, outside, filepath.Join(top, "node")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal([]string{root})
	if err := os.WriteFile(filepath.Join(top, "node", "project-roots.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	d := &Daemon{cfg: DaemonConfig{NodeDir: filepath.Join(top, "node")}}
	ask := func(q protocol.ProjectDirRequest) (protocol.ProjectDirResult, error) {
		return d.projectDir(t.Context(), q)
	}

	if in := d.newProjectsIn([]string{root}); in != filepath.Join(root, "Alex") {
		t.Errorf("new projects go to %s", in)
	}
	path := filepath.Join(root, "Alex", "个人学习")
	got, err := ask(protocol.ProjectDirRequest{Path: "~/Alex/个人学习", Make: true})
	if err != nil || !got.Made || got.Path != path || got.VCS != "none" || !isDir(path) {
		t.Fatalf("%+v %v", got, err)
	}
	// Empty, it does as it is. It was there before, so taking back leaves it.
	if got, err = ask(protocol.ProjectDirRequest{Path: path, Make: true}); err != nil || got.Made {
		t.Fatalf("once more: %+v %v", got, err)
	}
	file := filepath.Join(path, "笔记.md")
	if err = os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = ask(protocol.ProjectDirRequest{Path: path, Make: true, Git: true}); !errors.Is(err, errOccupied) {
		t.Fatalf("with something in it: %v", err)
	}
	if got, err = ask(protocol.ProjectDirRequest{Path: path, Make: true, Reuse: true, Git: true}); err != nil || got.Made || got.VCS != "none" {
		t.Fatalf("he wants it all the same: %+v %v", got, err)
	}
	if _, err = ask(protocol.ProjectDirRequest{Path: path, Undo: true}); err == nil || !isDir(path) {
		t.Fatal("took a file along")
	}

	repo := filepath.Join(root, "app")
	if got, err = ask(protocol.ProjectDirRequest{Path: repo, Make: true, Git: true}); err != nil || got.VCS != "git" || got.GitRoot != repo {
		t.Fatalf("git: %+v %v", got, err)
	}
	if _, err = ask(protocol.ProjectDirRequest{Path: repo, Undo: true}); err != nil || isDir(repo) {
		t.Fatalf("not taken back: %v", err)
	}
	kept := filepath.Join(root, "kept")
	if err = os.Mkdir(kept, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err = ask(protocol.ProjectDirRequest{Path: kept, Undo: true}); err != nil || !isDir(kept) {
		t.Fatalf("took away what it had not made: %v", err)
	}

	if err = os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(outside, "a"), filepath.Join(root, "link", "a"), filepath.Join(root, "..", "closed", "a")} {
		if _, err = ask(protocol.ProjectDirRequest{Path: path, Make: true}); !errors.Is(err, errNotOpened) {
			t.Errorf("%s: %v", path, err)
		}
	}
	if list, _ := os.ReadDir(outside); len(list) > 0 {
		t.Error("made something where it was not opened")
	}
	for _, path := range []string{"relative", file, filepath.Join(file, "below")} {
		if _, err = ask(protocol.ProjectDirRequest{Path: path, Make: true}); err == nil {
			t.Errorf("accepted %s", path)
		}
	}
}
