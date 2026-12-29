package node

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

func TestOwnerOpensAllDirectories(t *testing.T) {
	ctx := t.Context()
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	mine, _ := filepath.EvalSymlinks(t.TempDir())
	elsewhere, _ := filepath.EvalSymlinks(t.TempDir())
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
	if err := os.WriteFile(file, b, 0600); err != nil {
		t.Fatal(err)
	}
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

// Where all is open, the inventory has the repositories he worked in, and does not
// go looking for others.
func TestInventoryOfAnOpenDevice(t *testing.T) {
	ctx := t.Context()
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	conf := t.TempDir()
	if err := os.WriteFile(filepath.Join(conf, "project-roots.json"), []byte(`["/"]`), 0600); err != nil {
		t.Fatal(err)
	}
	used, unused, hidden := filepath.Join(home, "used"), filepath.Join(home, "unused"), filepath.Join(home, ".cache", "made")
	sessions := filepath.Join(home, ".claude", "projects", "unit")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{used, unused, hidden} {
		if out, err := exec.CommandContext(ctx, "git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatal(string(out))
		}
	}
	for id, dir := range map[string]string{"12345678-aaaa-bbbb-cccc-123456789123": used, "12345678-aaaa-bbbb-cccc-123456789124": hidden} {
		b, _ := json.Marshal(map[string]any{"type": "user", "sessionId": id, "cwd": dir, "timestamp": time.Now().UTC().Format(time.RFC3339), "entrypoint": "cli", "message": map[string]string{"role": "user", "content": "fake"}})
		if err := os.WriteFile(filepath.Join(sessions, id+".jsonl"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	look := func() protocol.RepositoryInventory {
		return repositoryMap(ctx, conf, []protocol.SessionDirs{{Days: 90}})
	}
	if got := look(); len(got.Copies) != 0 {
		t.Fatal("a temporary directory is no repository of his", got)
	}
	was := temporary
	temporary = func() []string { return nil }
	defer func() { temporary = was }()
	if got := look(); len(got.Copies) != 1 || got.Copies[0].Path != used || got.Copies[0].Sessions != 1 || got.Copies[0].DiscoveryOnly || got.Skipped != 0 {
		t.Fatalf("%+v", got)
	}
}
