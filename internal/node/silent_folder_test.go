package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// macOS does not answer for a directory until the owner has. On his office computer that
// was the one his work is in, and the whole device had no inventory.
func TestInventoryWithoutTheFolderThatGivesNoAnswer(t *testing.T) {
	home, conf := realTemp(t), t.TempDir()
	t.Setenv("HOME", home)
	old := temporary
	temporary = func() []string { return nil }
	documents := filepath.Join(home, "Documents")
	work := filepath.Join(documents, "Work")
	here := filepath.Join(home, "code", "here")
	for _, repo := range []string{work, here} {
		for _, dir := range []string{"objects", "refs"} {
			if err := os.MkdirAll(filepath.Join(repo, ".git", dir), 0700); err != nil {
				t.Fatal(err)
			}
		}
		writeBytes(t, filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"))
	}
	talks := filepath.Join(home, ".claude", "projects", "work")
	if err := os.MkdirAll(talks, 0700); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{work, filepath.Join(documents, "Other"), here} {
		row, _ := json.Marshal(map[string]any{"type": "user", "cwd": in, "sessionId": filepath.Base(in), "timestamp": time.Now().UTC(), "message": map[string]any{"role": "user", "content": "hello"}})
		writeBytes(t, filepath.Join(talks, filepath.Base(in)+".jsonl"), append(row, '\n'))
	}
	roots, _ := json.Marshal([]string{work, everything})
	writeBytes(t, filepath.Join(conf, "project-roots.json"), roots)

	asked := make(chan struct{})
	var held atomic.Int32 // also tells the race detector that those left waiting have read what is put back below
	waits := func(path string) {
		if path == documents || strings.HasPrefix(path, documents+"/") {
			held.Add(1)
			<-asked
		}
	}
	patience := folderPatience
	folderPatience = 300 * time.Millisecond
	openFolder = func(p string) (*os.File, error) { waits(p); return os.Open(p) }
	openRoot = func(p string) (*os.Root, error) { waits(p); return os.OpenRoot(p) }
	t.Cleanup(func() {
		if held.Load() == 0 {
			t.Error("nothing was held up")
		}
		close(asked)
		folderPatience, openFolder, openRoot, temporary = patience, os.Open, os.OpenRoot, old
	})

	begun := time.Now()
	got := repositoryMap(t.Context(), conf, []protocol.SessionDirs{{Days: 90}})
	if took := time.Since(begun); took > 5*time.Second {
		t.Fatal("waited for it", took)
	}
	if got.Problem != "" || len(got.Copies) != 1 || got.Copies[0].Path != here || got.Copies[0].Sessions != 1 {
		t.Fatalf("%+v", got)
	}
	if !got.Limited || !slices.Contains(got.Unread, work) || !slices.Contains(got.Unread, documents) {
		t.Fatalf("does not name it: %+v", got)
	}
	d := &Daemon{cfg: DaemonConfig{NodeDir: conf}}
	if _, err := d.projectDir(t.Context(), protocol.ProjectDirRequest{Path: work}); err == nil || !strings.Contains(err.Error(), "macOS") {
		t.Fatal(err)
	}
}
