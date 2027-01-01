package checks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A page that fails once and passes alone does not hold up a release. It must not
// vouch for the programs of the other platforms either: without them the devices
// there are left behind on the old version.
func TestShipNeedsTheProgramsOfEveryPlatform(t *testing.T) {
	t.Parallel()
	repo, fake := t.TempDir(), t.TempDir()
	for _, file := range []string{"fast.py", "go-names.py", "evidence.py", "offline-vars.txt"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	for _, file := range []string{"ship.py", "release.py", "ci_result.py"} {
		write(t, filepath.Join(repo, "scripts", file), read(t, "../../scripts", file))
	}
	for _, file := range []string{"docs/design/prototypes/managed.html", "internal/decide/cases.json", "tests/ux/a.spec.js"} {
		write(t, filepath.Join(repo, file), "")
	}
	write(t, filepath.Join(repo, ".gitignore"), ".alex-test/\n")
	write(t, filepath.Join(repo, "go.mod"), "module github.com/open-alex/alex\n\ngo 1.24\n")
	write(t, filepath.Join(repo, "internal/version/version.go"), "package version\n\nvar Commit string\n")
	write(t, filepath.Join(repo, "cmd/alex/main.go"), `package main

import (
	"fmt"

	"github.com/open-alex/alex/internal/version"
)

func main() { fmt.Printf("{\"commit\":%q}\n", version.Commit) }
`)
	write(t, filepath.Join(repo, "tests/ux/build.sh"), `set -e
commit=$(git rev-parse HEAD)
if [[ $2 == --platforms ]]; then
  [[ $PLATFORMS != broken ]] || { echo "does not build on linux"; exit 1; }
  mkdir -p "$1/platform-releases"
  for one in $PLATFORMS; do echo "$one of $commit" >"$1/platform-releases/alex-$one"; done
  exit
fi
go build -ldflags "-X github.com/open-alex/alex/internal/version.Commit=$commit" -o "$1/bin/alex" ./cmd/alex
echo "alex 3.0.1 (protocol=1, commit=$commit)"
cd "$1" && shasum -a 256 bin/alex
`)
	write(t, filepath.Join(fake, "npm"), "#!/bin/bash\nmkdir -p node_modules/.bin && ln -s \"$PAGES\" node_modules/.bin/playwright\n")
	// The page fails in the first run and passes in the second one.
	write(t, filepath.Join(fake, "playwright"), `#!/bin/bash
[[ $1 == install ]] && exit 0
mkdir -p "$UX_RESULTS/report" && touch "$UX_RESULTS/report/index.html"
if [[ -e "$ONCE/failed" ]]; then
  echo '{"scope":"selected","failed":[],"missing":[],"tests":[{"id":"a","file":"a.spec.js","attempts":["passed"]}]}' >"$UX_RESULTS/flows.json"
else
  touch "$ONCE/failed"
  echo '{"scope":"selected","failed":[{"id":"a","file":"a.spec.js"}],"missing":[],"tests":[{"id":"a","file":"a.spec.js","attempts":["failed"]}]}' >"$UX_RESULTS/flows.json"
  exit 1
fi
`)
	live := commitAll(t, repo)
	write(t, filepath.Join(repo, "tests/ux/a.spec.js"), "changed\n")
	commitAll(t, repo)
	const all = "darwin-amd64 darwin-arm64 linux-amd64 linux-arm64"
	for _, one := range []struct {
		name, platforms, said string
		goesOn                bool
	}{
		{"all there", all, "偶发（单独复跑通过）：a.spec.js", true},
		{"does not build", "broken", "其他平台的程序没有编成，复验补不上", false},
		{"one is absent", strings.TrimPrefix(all, "darwin-amd64 "), "缺 alex-darwin-amd64", false},
	} {
		t.Run(one.name, func(t *testing.T) {
			said, code := bash(t, repo, `python3 -B - <<'PYTHON'
import os, sys
from pathlib import Path
sys.path.insert(0, "scripts")
import release, ship
try:
    release.candidate(Path(ship.checked(os.environ["LIVE"])[0]), quick=True)
except release.Stop as error:
    sys.exit(f"STOPPED {error}")
print("SHIP GOES ON")
PYTHON`, "LIVE="+live, "PLATFORMS="+one.platforms, "ONCE="+t.TempDir(), "PAGES="+filepath.Join(fake, "playwright"),
				"PATH="+fake+":"+os.Getenv("PATH"), "GOPROXY=off", "UX_SPECS=", "GITHUB_ACTIONS=", "ALEX_HUB=http://127.0.0.1:0")
			if (code == 0) != one.goesOn || strings.Contains(said, "SHIP GOES ON") != one.goesOn || !strings.Contains(said, one.said) {
				t.Errorf("got %d, expected it to go on: %t, and %q\n%s", code, one.goesOn, one.said, said)
			}
			if !one.goesOn && !strings.Contains(said, "STOPPED") {
				t.Errorf("it ended, but not as a refusal\n%s", said)
			}
		})
	}
}

// Putting pages off leaves only pages out. Which ones is written down, and every
// other check is the same as without it.
func TestFastPutsOffOnlyPages(t *testing.T) {
	t.Parallel()
	repo, fake := t.TempDir(), t.TempDir()
	for _, file := range []string{"fast.py", "go-names.py", "evidence.py", "offline-vars.txt"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	core := []string{"availability", "feishu-day", "mission-review", "owner-https", "queue-status", "table-reader", "task-pane", "task-sync"}
	for _, name := range append([]string{"a", "b", "c"}, core...) {
		write(t, filepath.Join(repo, "tests/ux", name+".spec.js"), "")
	}
	for _, file := range []string{"docs/design/prototypes/managed.html", "internal/decide/cases.json", "plugins/larkagentx/source.py", "plugins/larkagentx/test_source.py"} {
		write(t, filepath.Join(repo, file), "")
	}
	write(t, filepath.Join(repo, ".gitignore"), ".alex-test/\n")
	write(t, filepath.Join(repo, "go.mod"), "module github.com/open-alex/alex\n\ngo 1.23\n")
	write(t, filepath.Join(repo, "internal/node/plain.go"), "package node\n")
	write(t, filepath.Join(repo, "internal/node/plain_test.go"), "package node\n\nimport \"testing\"\n\nfunc TestPlain(t *testing.T) {}\n")
	write(t, filepath.Join(repo, "tests/ux/build.sh"), "mkdir -p \"$1/bin\" && touch \"$1/bin/alex\"\n")
	write(t, filepath.Join(fake, "npm"), "#!/bin/bash\nmkdir -p node_modules/.bin && ln -s \"$PAGES\" node_modules/.bin/playwright\n")
	write(t, filepath.Join(fake, "playwright"), `#!/bin/bash
[[ $1 == install ]] && exit 0
if [[ " $* " == *" --list "* ]]; then
  echo "COUNTED $ALEX_UX_FILES"
  [[ -z $SHORT ]] && exit 0
  mkdir -p "$UX_RESULTS" && echo '{"scope":"selected","tests":[],"failed":[],"missing":["b.spec.js"],"not_started":true}' >"$UX_RESULTS/flows.json"
  exit 0
fi
echo "PAGES RAN"
`)
	since := commitAll(t, repo)
	write(t, filepath.Join(repo, "tests/ux/task-pane.spec.js"), "changed\n")
	little := commitAll(t, repo)
	for _, name := range []string{"a", "b", "c"} {
		write(t, filepath.Join(repo, "tests/ux", name+".spec.js"), "changed\n")
	}
	write(t, filepath.Join(repo, "internal/node/plain.go"), "package node\n\nvar X = 1\n")
	much := commitAll(t, repo)
	type plan struct {
		Specs []string
		Later []string `json:"pages_later"`
		Go    json.RawMessage
	}
	try := func(at, args string, env ...string) (got plan, said string, code int) {
		t.Helper()
		said, code = bash(t, repo, "git checkout -q "+at+" && rm -rf .alex-test && python3 -B tests/ux/fast.py "+args,
			append([]string{"UX_SPECS=", "ALEX_CHECK_ALSO=", "SHORT=", "GOPROXY=off", "GITHUB_ACTIONS=", "PAGES=" + filepath.Join(fake, "playwright"), "PATH=" + fake + ":" + os.Getenv("PATH")}, env...)...)
		if plans, _ := filepath.Glob(filepath.Join(repo, ".alex-test/fast-*/plan.json")); len(plans) == 1 {
			if err := json.Unmarshal([]byte(read(t, plans[0])), &got); err != nil {
				t.Fatal(err)
			}
		}
		return got, said, code
	}
	specs := func(names ...string) []string {
		for i := range names {
			names[i] += ".spec.js"
		}
		slices.Sort(names)
		return names
	}
	whole, said, _ := try(much, "--since "+since)
	if !slices.Equal(whole.Specs, specs("a", "b", "c", "task-pane")) || whole.Later != nil || strings.Contains(said, "COUNTED") {
		t.Fatalf("without putting off: %+v\n%s", whole, said)
	}
	got, said, _ := try(much, "--pages-later --since "+since, "ALEX_CHECK_ALSO=c.spec.js")
	if !slices.Equal(got.Specs, specs(append([]string{"c"}, core...)...)) || !slices.Equal(got.Later, specs("a", "b")) {
		t.Errorf("ran %v, put off %v\n%s", got.Specs, got.Later, said)
	}
	if string(got.Go) != string(whole.Go) || !strings.Contains(string(got.Go), "TestPlain") {
		t.Errorf("the server is checked differently: %s, and without putting off %s", got.Go, whole.Go)
	}
	if !strings.Contains(said, "COUNTED a.spec.js b.spec.js") || !strings.Contains(said, "PAGES RAN") {
		t.Errorf("what is put off was not counted first\n%s", said)
	}
	if _, said, code := try(much, "--pages-later --since "+since, "SHORT=1"); code == 0 || strings.Contains(said, "PAGES RAN") {
		t.Errorf("went on with a file that lost cases, exit %d\n%s", code, said)
	}
	if got, said, _ := try(little, "--pages-later --since "+since); !slices.Equal(got.Specs, specs("task-pane")) || got.Later != nil {
		t.Errorf("nothing to put off, yet %+v\n%s", got, said)
	}
	for args, env := range map[string]string{"--pages-later": "", "--pages-later --since " + since: "UX_SPECS=a"} {
		if got, said, code := try(much, args, env); code != 2 || got.Specs != nil {
			t.Errorf("%s with %q: exit %d\n%s", args, env, code, said)
		}
	}
}

// Only the owner has pages put off, in words of his own. Those stay out of the
// log and away from every program this starts. What is then owed is said as soon
// as the station runs it, also when something after that went wrong.
func TestShipSaysWhichPagesAreOwed(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	write(t, filepath.Join(repo, "scripts/ship.py"), read(t, "../../scripts/ship.py"))
	write(t, filepath.Join(repo, "Makefile"), read(t, "../../Makefile"))
	write(t, filepath.Join(repo, ".gitignore"), ".alex-test/\n__pycache__/\n")
	// The station is a file with the commit it runs.
	write(t, filepath.Join(repo, "scripts/release.py"), `import os, sys
from pathlib import Path
from types import SimpleNamespace
REPO = Path(__file__).resolve().parent.parent
class Stop(Exception): pass
def require(ok, message):
    if not ok: raise Stop(message)
def load_site(path): return SimpleNamespace(program=Path(os.environ["STATION"]))
def commit_of(program): return program.read_text()
if __name__ == "__main__":
    print("RELEASE", *sys.argv[1:])
    if os.environ["SWITCHES"]: Path(os.environ["STATION"]).write_text("new")
    sys.exit(int(os.environ["RELEASE_EXIT"]))
`)
	write(t, filepath.Join(repo, "tests/ux/fast.py"), `import json, os, sys
from pathlib import Path
print("FAST", *sys.argv[1:])
assert not [k for k, v in os.environ.items() if os.environ["SECRET"].split("'")[0] in v and k != "SECRET"], "his words were handed on"
again = "--failed-from" in sys.argv
out = Path(os.environ["EVIDENCE"]) / ("again" if again else "first")
out.mkdir()
(out / "alex").write_text("new")
put_off = "--pages-later" in sys.argv and os.environ["LATER"]
(out / "plan.json").write_text(json.dumps({"specs": [], **({"pages_later": put_off.split()} if put_off else {})}))
print("定向检查结果", out)
sys.exit(int(os.environ["AGAIN_EXIT"] if again else os.environ["FAST_EXIT"]))
`)
	commitAll(t, repo)
	const words = "先上吧'我来看 $HOME"
	const owed = `PAGES_LATER {"commit": "new", "specs": ["a.spec.js", "b.spec.js"]}`
	for name, tc := range map[string]struct {
		make, env  string
		code       int
		want, lack string
	}{
		"asked for":              {`PAGES_LATER="$SECRET"`, "", 0, owed, "$HOME"},
		"passes on the second":   {`PAGES_LATER="$SECRET"`, "FAST_EXIT=1", 0, owed, "$HOME"},
		"another device is late": {`PAGES_LATER="$SECRET"`, "RELEASE_EXIT=1", 2, owed, "$HOME"},
		"never went live":        {`PAGES_LATER="$SECRET"`, "RELEASE_EXIT=1 SWITCHES=", 2, "RELEASE", "PAGES_LATER {"},
		"what ran has failed":    {`PAGES_LATER="$SECRET"`, "FAST_EXIT=1 AGAIN_EXIT=1", 2, "没有上线", "RELEASE"},
		"nothing was put off":    {`PAGES_LATER="$SECRET"`, "LATER=", 0, "RELEASE", "PAGES_LATER {"},
		"no words":               {`PAGES_LATER=`, "", 2, "原话", "FAST"},
		"blank words":            {`PAGES_LATER="  "`, "", 2, "原话", "FAST"},
		"not asked for":          {``, "", 0, "RELEASE", "pages-later"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			station := filepath.Join(t.TempDir(), "station")
			write(t, station, "old")
			env := []string{"SECRET=" + words, "STATION=" + station, "EVIDENCE=" + t.TempDir(), "SWITCHES=1", "RELEASE_EXIT=0", "FAST_EXIT=0", "AGAIN_EXIT=0", "LATER=a.spec.js b.spec.js"}
			// Escaped as the queue has to: make would read a dollar sign as its own.
			said, code := bash(t, repo, `SECRET_ARG=${SECRET//\$/\$\$}; make ship SITE=x `+strings.ReplaceAll(tc.make, "$SECRET", "$SECRET_ARG"), append(env, strings.Fields(tc.env)...)...)
			if code != tc.code || !strings.Contains(said, tc.want) || strings.Contains(said, tc.lack) || strings.Contains(said, "先上吧") {
				t.Errorf("exit %d\n%s", code, said)
			}
			if strings.Contains(tc.make, "$SECRET") != strings.Contains(said, "本人点名先上：") {
				t.Errorf("who asked is not said\n%s", said)
			}
		})
	}
}
