package apart

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/testprog"
)

func TestWhichManagerKeepsIt(t *testing.T) {
	const unit, system = "0::/user.slice/user-1000.slice/user@1000.service/app.slice/alex.service\n", "0::/system.slice/alex.service\n"
	for name, tc := range map[string]struct {
		place
		want string
	}{
		"a unit of the user":                        {place{group: unit}, "--user"},
		"a unit of the system, the user lingers":    {place{group: system, lingers: true}, "--user"},
		"a unit of the system, the user may go":     {place{group: system}, ""},
		"a unit of the system, root":                {place{group: system, root: true}, "--system"},
		"a unit of root, which the system can keep": {place{group: unit, root: true}, "--user --system"},
	} {
		if got := strings.Join(tc.managers(), " "); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// standIn puts a systemd-run first in PATH that says what it was asked, and returns that.
func standIn(t *testing.T, then string) func() string {
	dir := t.TempDir()
	asked := filepath.Join(dir, "asked")
	script := "#!/bin/sh\necho \"$XDG_RUNTIME_DIR $*\" >> '" + asked + "'\n" + then + "\n"
	if err := testprog.WriteFile(filepath.Join(dir, "systemd-run"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return func() string { raw, _ := os.ReadFile(asked); return string(raw) }
}

func TestItStartsOnceWithAScopeAndWithout(t *testing.T) {
	if len(surroundings().managers()) == 0 {
		t.Skip("no service manager would be asked here")
	}
	for name, tc := range map[string]struct {
		then   string
		scoped bool
	}{
		"with one":             {`while [ "$1" != -- ]; do shift; done; shift; exec "$@"`, true},
		"systemd-run fails":    {"echo no bus >&2; exit 1", false},
		"systemd-run is no go": {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			runtimeDir := t.TempDir()
			t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
			asked := standIn(t, tc.then)
			if tc.then == "" {
				t.Setenv("PATH", "/nowhere")
			}
			made := filepath.Join(t.TempDir(), "made")
			unscoped, err := Start(t.Context(), []string{"PATH=" + os.Getenv("PATH")}, "/bin/sh", "-c", "echo \"$XDG_RUNTIME_DIR\" >> '"+made+"'")
			if err != nil || (unscoped == nil) != tc.scoped {
				t.Fatalf("unscoped=%v err=%v", unscoped, err)
			}
			if tc.then != "" && !strings.HasPrefix(asked(), runtimeDir+" --user --scope ") {
				t.Errorf("systemd-run was asked %q", asked())
			}
			if tc.then != "" && !tc.scoped && !strings.Contains(unscoped.Error(), "no bus") {
				t.Errorf("the reason is lost: %v", unscoped)
			}
			if got, _ := os.ReadFile(made); string(got) != runtimeDir+"\n" {
				t.Errorf("it ran with %q, want once with %q", got, runtimeDir)
			}
		})
	}
}

func TestTheRuntimeDirOfTheUnitStays(t *testing.T) {
	env := []string{"XDG_RUNTIME_DIR=/his/own", "A=b"}
	if got := WithRuntimeDir(env); !slices.Equal(got, env) {
		t.Error(got)
	}
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(t.TempDir(), "gone"))
	if got := WithRuntimeDir([]string{"A=b"}); !slices.Equal(got, []string{"A=b"}) {
		t.Error(got)
	}
}
