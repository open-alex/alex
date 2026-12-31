package scripts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/testprog"
)

// The kept database stays as it was whatever happens to the one in use, and it
// is complete also where the disk cannot clone.
func TestTheKeptDatabaseIsWholeAndItsOwn(t *testing.T) {
	const keep = `import sys; from pathlib import Path; import release
source, target = map(Path, sys.argv[1:])
release.place(source, target, clone=True)`
	body := strings.Repeat("0123456789abcdef", 1<<16)
	for name, cp := range map[string]string{"clones": "", "cannot": "#!/bin/sh\nfor last; do :; done\necho half >\"$last\"\nexit 1\n"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			source, target := filepath.Join(dir, "alex.db"), filepath.Join(dir, "kept.db")
			if err := os.WriteFile(source, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("python3", "-c", keep, source, target)
			cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
			if cp != "" {
				if err := testprog.WriteFile(filepath.Join(dir, "cp"), []byte(cp), 0o700); err != nil {
					t.Fatal(err)
				}
				cmd.Env = append(cmd.Env, "PATH="+dir+":"+os.Getenv("PATH"))
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			inUse, err := os.OpenFile(source, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := inUse.WriteAt([]byte("written later"), 0); err != nil {
				t.Fatal(err)
			}
			_ = inUse.Close()
			if kept, err := os.ReadFile(target); err != nil || string(kept) != body {
				t.Errorf("%d of %d bytes kept: %v", len(kept), len(body), err)
			}
			if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("others can read it: %v %v", info, err)
			}
		})
	}
}

func TestSnapshotsThatCanGoAreOnlyListed(t *testing.T) {
	home := t.TempDir()
	records := filepath.Join(home, "records")
	put := func(name, text string) {
		t.Helper()
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	release := func(day, n int, phase string) string {
		name := fmt.Sprintf("202601%02d-%06d-abc", day, n)
		put("records/"+name+"/record.json", `{"phase":"`+phase+`"}`)
		if phase != "checked" {
			put("records/"+name+"/before.zip", "data")
		}
		return name
	}
	gone := []string{release(1, 1, "done"), release(1, 2, "done")}
	release(1, 3, "failed")
	marked := release(1, 4, "done")
	release(1, 5, "done") // the last of its day
	release(1, 6, "checked")
	gone = append(gone, release(2, 1, "done"))
	for n := range 20 {
		release(2, 2+n, "done")
	}
	put(".last-release-snapshot", filepath.Join(records, marked, "before.zip"))
	put("site.json", fmt.Sprintf(`{"program":"%[1]s/alex","home":"%[1]s","url":"http://127.0.0.1:1","records":"%[1]s/records","launch_agents":"%[1]s","services":[],"devices":[],"wait_seconds":1}`, home))
	count := func() int {
		all, err := os.ReadDir(records)
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	before := count()
	cmd := exec.Command("python3", "snapshots.py", "--site", filepath.Join(home, "site.json"))
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	var listed []string
	for line := range strings.Lines(string(raw)) {
		if _, name, ok := strings.Cut(strings.TrimSpace(line), "records/"); ok {
			listed = append(listed, name)
		}
	}
	if !slices.Equal(listed, gone) || !strings.Contains(string(raw), "可以清理 3 份") || count() != before {
		t.Errorf("want %v and nothing removed, got %v\n%s", gone, listed, raw)
	}
}
