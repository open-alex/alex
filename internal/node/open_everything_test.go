package node

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

func TestOwnerOpensAllDirectories(t *testing.T) {
	ctx := t.Context()
	home := realTemp(t)
	t.Setenv("HOME", home)
	mine := realTemp(t)
	elsewhere := realTemp(t)
	conf := t.TempDir()
	file := filepath.Join(conf, "project-roots.json")
	listed := func() (roots []string) {
		t.Helper()
		b, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(b, &roots)
		}
		if err != nil {
			t.Fatal(err)
		}
		return roots
	}
	b, _ := json.Marshal([]string{mine})
	writeBytes(t, file, b)
	yes, no := true, false
	ask := func(d *Daemon, open *bool) error {
		_, err := d.projectDir(ctx, protocol.ProjectDirRequest{Path: elsewhere, InspectOnly: true, Everything: open})
		return err
	}
	// A device that is held to its directories stays so, whatever the Hub says.
	held := &Daemon{cfg: DaemonConfig{NodeDir: conf}, grant: &protocol.WorkspaceGrant{}}
	if err := ask(held, &yes); err == nil || len(listed()) != 1 {
		t.Fatal("a limited device was opened", err)
	}
	for _, d := range []*Daemon{
		{cfg: DaemonConfig{NodeDir: conf}},
		{cfg: DaemonConfig{NodeDir: conf}, grant: &protocol.WorkspaceGrant{FullAccess: true}},
	} {
		if err := ask(d, nil); !errors.Is(err, errNotOpened) {
			t.Fatal("not opened yet", err)
		}
		for range 2 {
			if err := ask(d, &yes); err != nil {
				t.Fatal(err)
			}
		}
		if got := listed(); len(got) != 2 || got[0] != mine || got[1] != everything {
			t.Fatal(got)
		}
		if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0600 {
			t.Fatal(st, err)
		}
		if err := ask(d, &no); !errors.Is(err, errNotOpened) {
			t.Fatal("still open", err)
		}
		if got := listed(); len(got) != 1 || got[0] != mine {
			t.Fatal(got)
		}
	}
	// Nothing was ever set up there.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{cfg: DaemonConfig{NodeDir: conf}}
	if err := ask(d, nil); !errors.Is(err, errNoRoots) {
		t.Fatal(err)
	}
	if err := ask(d, &yes); err != nil {
		t.Fatal(err)
	}
	// A scan starts at home then, and the whole disk still is not scanned.
	if got, err := scanRepositories(ctx, conf, ""); err != nil || got.Root != home {
		t.Fatal(got, err)
	}
	if _, err := scanRepositories(ctx, conf, everything); err == nil {
		t.Fatal("scanned the whole disk")
	}
}

// Where all is open, the inventory has every repository at home, however deep and
// also within another one, but nothing that programs made for themselves.
func TestInventoryOfAnOpenDevice(t *testing.T) {
	ctx := t.Context()
	home := realTemp(t)
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	conf := t.TempDir()
	writeBytes(t, filepath.Join(conf, "project-roots.json"), []byte(`["/"]`))
	used, unused, hidden := filepath.Join(home, "used"), filepath.Join(home, "a/b/c/d/e/f/g/unused"), filepath.Join(home, ".cache", "made")
	nested, built := filepath.Join(used, "repos", "inner"), filepath.Join(used, "node_modules", "dep")
	sessions := filepath.Join(home, ".claude", "projects", "unit")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{used, unused, hidden, nested, built} {
		if out, err := exec.CommandContext(ctx, "git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	for id, dir := range map[string]string{"12345678-aaaa-bbbb-cccc-123456789123": used, "12345678-aaaa-bbbb-cccc-123456789124": hidden} {
		b, _ := json.Marshal(map[string]any{"type": "user", "sessionId": id, "cwd": dir, "timestamp": time.Now().UTC().Format(time.RFC3339), "entrypoint": "cli", "message": map[string]string{"role": "user", "content": "fake"}})
		writeBytes(t, filepath.Join(sessions, id+".jsonl"), b)
	}
	look := func() protocol.RepositoryInventory {
		return repositoryMap(ctx, conf, []protocol.SessionDirs{{Days: 90}})
	}
	was := temporary
	temporary = func() []string { return nil }
	defer func() { temporary = was }()
	got := look()
	var paths []string
	for _, c := range got.Copies {
		paths = append(paths, c.Path)
	}
	if want := []string{unused, used, nested}; !slices.Equal(paths, want) || got.Limited || got.Skipped != 0 {
		t.Fatalf("%v, want %v: %+v", paths, want, got)
	}
	if got.Copies[1].Sessions != 1 || got.Copies[2].Sessions != 0 || got.Copies[1].DiscoveryOnly {
		t.Fatalf("%+v", got)
	}
}

// A disk has many more directories than repositories, and one that does not open,
// because macOS still waits for his word, is named and does not hold up the others.
func TestScanOfAFullDisk(t *testing.T) {
	root, conf := realTemp(t), t.TempDir()
	b, _ := json.Marshal([]string{root})
	writeBytes(t, filepath.Join(conf, "project-roots.json"), b)
	for i := range 6000 {
		if err := os.MkdirAll(filepath.Join(root, "notes", strconv.Itoa(i/100), strconv.Itoa(i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	const many = 300 // the old limit was 250
	for i := range many {
		dot := filepath.Join(root, "zz", strconv.Itoa(i), ".git")
		for _, dir := range []string{"objects", "refs"} {
			if err := os.MkdirAll(filepath.Join(dot, dir), 0700); err != nil {
				t.Fatal(err)
			}
		}
		writeBytes(t, filepath.Join(dot, "HEAD"), []byte("ref: refs/heads/main\n"))
	}
	closed := filepath.Join(root, "closed")
	if err := os.Mkdir(closed, 0); err != nil {
		t.Fatal(err)
	}
	got, err := scanRepositories(t.Context(), conf, root)
	if err != nil || len(got.Paths) != many || got.Limited {
		t.Fatal(len(got.Paths), got.Limited, err)
	}
	if os.Getuid() != 0 && !slices.Equal(got.Unread, []string{closed}) {
		t.Fatal(got.Unread)
	}
}
