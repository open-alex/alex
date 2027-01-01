package checks

import (
	"os"
	"path/filepath"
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
    release.candidate(Path(ship.checked(os.environ["LIVE"])), quick=True)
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
