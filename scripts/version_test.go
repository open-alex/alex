package scripts

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/version"
)

func TestEveryCommitBuildsItsOwnVersion(t *testing.T) {
	outer := t.TempDir()
	repo := filepath.Join(outer, "alex")
	script, err := os.ReadFile("ldflags.sh")
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "protocol.file.allow=always"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// built is what a program made from the repository says about itself.
	built := func() (v version.Info) {
		t.Helper()
		cmd := exec.Command("sh", filepath.Join(repo, "scripts", "ldflags.sh"))
		cmd.Dir = t.TempDir()
		flags, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		program := filepath.Join(t.TempDir(), "alex")
		if out, err := exec.Command("go", "build", "-ldflags", string(flags), "-o", program, "../cmd/alex").CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		out, _ := exec.Command(program, "version", "--json").Output()
		if err = json.Unmarshal(out, &v); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return v
	}
	is := func(got version.Info, patch int, commit string) {
		t.Helper()
		if want := fmt.Sprintf("%d.%d.%d", version.Current().Major, version.Current().Minor, patch); got.Version != want || got.Patch != patch || got.Commit != commit {
			t.Errorf("built %s (patch %d) of %s, want %s of %s", got.Version, got.Patch, got.Commit, want, commit)
		}
	}

	write("scripts/ldflags.sh", string(script))
	source, err := os.ReadFile("../internal/version/version.go")
	if err != nil {
		t.Fatal(err)
	}
	write("internal/version/version.go", string(source))
	write("internal/webui/dist/index.html", "1")
	is(built(), 0, "dev")
	// The source without its history may be unpacked inside some other repository.
	git("init", "-q", outer)
	git("commit", "-q", "--allow-empty", "-m", "not ours")
	is(built(), 0, "dev")
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("commit", "-q", "-m", "one")
	is(built(), 1, git("rev-parse", "HEAD"))

	git("switch", "-q", "-c", "side")
	git("commit", "-q", "--allow-empty", "-m", "two")
	git("switch", "-q", "main")
	git("commit", "-q", "--allow-empty", "-m", "three")
	git("merge", "-q", "--no-edit", "side")
	head := git("rev-parse", "HEAD")
	write("internal/webui/dist/index.html", "2")
	is(built(), 4, head)
	write("new.go", "package x")
	is(built(), 4, head+"-dirty")

	// A clone without its history would count from one again.
	shallow := filepath.Join(t.TempDir(), "shallow")
	git("clone", "-q", "--depth", "1", "file://"+repo, shallow)
	out, err := exec.Command("sh", filepath.Join(shallow, "scripts", "ldflags.sh")).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "git fetch --unshallow") {
		t.Errorf("counted a shallow clone: %v %s", err, out)
	}
}
