package checks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The focused check deals internal/hub out over processes and still accounts for
// every test. Two of these tests wait for each other: one after the other, they never end.
func TestFastDealsTheHubOut(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	for _, file := range []string{"fast.py", "go-names.py", "gates.py", "hub-costs.json"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	write(t, filepath.Join(repo, "go.mod"), "module github.com/open-alex/alex\n\ngo 1.24\n")
	write(t, filepath.Join(repo, "internal/hub/a_test.go"), `package hub

import (
	"os"
	"testing"
	"time"
)

func meet(t *testing.T, mine, other string) {
	dir := os.Getenv("MEET")
	if err := os.WriteFile(dir+"/"+mine, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for range 200 {
		if _, err := os.Stat(dir + "/" + other); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal(other + " is not running")
}

func TestA(t *testing.T) { meet(t, "a", "b") }
func TestB(t *testing.T) { meet(t, "b", "a") }
func TestC(t *testing.T) { t.Run("child", func(t *testing.T) {}) }
func TestFails(t *testing.T) { t.Run("child", func(t *testing.T) { t.Fail() }) }
func TestDies(t *testing.T) { os.Exit(0) }
`)
	write(t, filepath.Join(repo, "internal/other/a_test.go"), "package other\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n")
	again := "AGAIN="
	check := func(want int, tests string, said ...string) string {
		t.Helper()
		out, meet := t.TempDir(), t.TempDir()
		log, code := bash(t, repo, `python3 -B - <<'PYTHON'
import json, os, pathlib, runpy
exits = {}
fast = runpy.run_path("tests/ux/fast.py")
code = fast["check_go"]({"./internal/other": {"TestOther"}, "./internal/hub": set(os.environ["PICKED"].split())}, pathlib.Path(os.environ["OUT"]), os.environ.get("AGAIN"), exits)
print("EXITS", json.dumps(exits))
raise SystemExit(code)
PYTHON`, "OUT="+out, "MEET="+meet, "PICKED="+tests, again, "GOPROXY=off")
		if code != want {
			t.Fatalf("%s: got %d\n%s", tests, code, log)
		}
		for _, one := range said {
			if !strings.Contains(log, one) {
				t.Errorf("%s: missing %q\n%s", tests, one, log)
			}
		}
		return read(t, out, "go-events.jsonl")
	}
	events := check(0, "TestA TestB TestC", "Go 选中 4 个用例，有结果的 4 个", `"./internal/hub": 0`, `"./internal/other": 0`)
	ended := map[string]int{}
	for line := range strings.Lines(events) {
		var one struct{ Action, Test string }
		if err := json.Unmarshal([]byte(line), &one); err != nil {
			t.Fatal(err)
		}
		if one.Test != "" && one.Action == "pass" {
			ended[one.Test]++
		}
	}
	for _, name := range []string{"TestA", "TestB", "TestC", "TestC/child", "TestOther"} {
		if ended[name] != 1 {
			t.Errorf("%s ended %d times", name, ended[name])
		}
	}
	check(1, "TestC TestFails", "Go 选中 3 个用例，有结果的 3 个", "GO_BATCH_FAILED", "单独重跑：go test -race -count=1 -run '^(TestFails)$' ./internal/hub")
	// A process that ends early, and a test that is gone, count as failed.
	check(1, "TestC TestDies", "GO_FAILED github.com/open-alex/alex/internal/hub TestDies")
	check(1, "TestC TestGone", "Go 选中 3 个用例，有结果的 2 个", "TestGone")
	// Tried again, what failed shares one process. Apart, tests that fail only together would pass.
	again = "AGAIN=earlier"
	check(1, "TestC TestFails", "hub 的 2 个用例分成 1 份", "GO_BATCH_FAILED 1/1")
}

// The pages start as soon as the program for this computer is there. Neither the
// checks of the scripts nor the programs for other platforms hold them up, and
// both still count.
func TestFastPagesDoNotWaitForWhatTheyDoNotNeed(t *testing.T) {
	t.Parallel()
	repo, fake := t.TempDir(), t.TempDir()
	for _, file := range []string{"fast.py", "go-names.py", "evidence.py", "offline-vars.txt"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	const wait = `for i in $(seq 200); do if [[ -e "$MEET/pages" ]]; then break; fi; sleep 0.05; done; test -e "$MEET/pages"`
	write(t, filepath.Join(repo, ".gitignore"), ".alex-test/\n")
	write(t, filepath.Join(repo, "docs/design/prototypes/managed.html"), "")
	write(t, filepath.Join(repo, "internal/decide/cases.json"), "")
	write(t, filepath.Join(repo, "waits.sh"), wait+"\n")
	write(t, filepath.Join(repo, "Makefile"), "ci-check:\n\t@bash waits.sh\n")
	write(t, filepath.Join(repo, "tests/ux/build.sh"), `set -e
if [[ $2 == --platforms || $ALEX_KEEP_TEST_BUILD == 1 ]]; then
  bash waits.sh
  [[ -z $BROKEN ]] || { echo "no such platform"; exit 1; }
  mkdir -p "$1/platform-releases" && echo program >"$1/platform-releases/alex-linux-arm64"
fi
[[ $2 == --platforms ]] || { mkdir -p "$1/bin" && echo program >"$1/bin/alex"; }
`)
	write(t, filepath.Join(fake, "npm"), "#!/bin/bash\nmkdir -p node_modules/.bin && ln -s \"$PAGES\" node_modules/.bin/playwright\n")
	write(t, filepath.Join(fake, "playwright"), `#!/bin/bash
[[ $1 == install ]] && exit 0
touch "$MEET/pages"
mkdir -p "$UX_RESULTS"
echo '{"scope":"selected","failed":[],"missing":[],"tests":[{"id":"a","file":"a.spec.js","attempts":["passed"]}]}' >"$UX_RESULTS/flows.json"
`)
	since := commitAll(t, repo)
	write(t, filepath.Join(repo, "tests/ux/a.spec.js"), "changed\n")
	write(t, filepath.Join(repo, "tests/ux/evidence.py"), read(t, "../ux/evidence.py")+"\n")
	commitAll(t, repo)
	for _, broken := range []string{"", "1"} {
		want := len(broken)
		said, code := bash(t, repo, "python3 -B tests/ux/fast.py --since "+since, "PATH="+fake+":"+os.Getenv("PATH"), "PAGES="+filepath.Join(fake, "playwright"),
			"MEET="+t.TempDir(), "BROKEN="+broken, "ALEX_KEEP_TEST_BUILD=1", "UX_SPECS=", "GITHUB_ACTIONS=")
		if code != want || !strings.Contains(said, "页面选中 1 个用例，一次通过的 1 个") {
			t.Fatalf("broken=%q: got %d\n%s", broken, code, said)
		}
		kept, err := filepath.Glob(filepath.Join(repo, ".alex-test/fast-*/releases/alex-linux-arm64"))
		if err != nil || len(kept) != 1 {
			t.Errorf("programs for other platforms: %v %v\n%s", kept, err, said)
		}
		if broken != "" && !strings.Contains(said, "其他平台的程序没有编成") {
			t.Errorf("the reason is missing\n%s", said)
		}
	}
}
