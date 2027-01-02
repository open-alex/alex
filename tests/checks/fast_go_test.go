package checks

import (
	"encoding/json"
	"os"
	"os/exec"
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

// What failed in a batch is checked again in the next one, whichever change was
// behind it. What no longer exists must not stop a release, and only the quick
// release reads the list.
func TestFastChecksWhatTheQueueAddsToo(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	for _, file := range []string{"fast.py", "go-names.py", "evidence.py", "offline-vars.txt"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	write(t, filepath.Join(repo, ".gitignore"), ".alex-test/\n")
	write(t, filepath.Join(repo, "go.mod"), "module github.com/open-alex/alex\n\ngo 1.23\n")
	write(t, filepath.Join(repo, "tests/ux/build.sh"), "exit 2\n") // the plan is written before
	write(t, filepath.Join(repo, "tests/ux/b.spec.js"), "")
	write(t, filepath.Join(repo, "internal/node/a_test.go"), "package node\n\nimport \"testing\"\n\nfunc TestThere(t *testing.T) {}\n")
	write(t, filepath.Join(repo, "internal/node/plain.go"), "package node\n")
	write(t, filepath.Join(repo, "tests/ux/a.spec.js"), "")
	since := commitAll(t, repo)
	write(t, filepath.Join(repo, "tests/ux/a.spec.js"), "changed\n")
	write(t, filepath.Join(repo, "internal/node/plain.go"), "package node\n\nvar X = 1\n")
	commitAll(t, repo)
	source := t.TempDir()
	write(t, filepath.Join(source, "local/flows.json"), `{"scope":"full","missing":[],"failed":[{"id":"x","file":"a.spec.js"}],"tests":[{"id":"x","file":"a.spec.js","attempts":["failed"]}]}`)
	const also = "ALEX_CHECK_ALSO=b.spec.js ./internal/node:TestThere gone.spec.js ./internal/node:TestGone ./nowhere:TestThere ../b.spec.js ./../x:TestThere nonsense"
	for _, tc := range []struct{ args, specs, tests string }{
		{"--since " + since, `["a.spec.js","b.spec.js"]`, `["TestThere"]`},
		{"--failed-from " + source, `["a.spec.js"]`, ``},
		{"--watch", `["a.spec.js"]`, `[]`},
	} {
		said, _ := bash(t, repo, `rm -rf .alex-test; echo '{"discover":false,"paths":["tests/ux/a.spec.js","internal/node/plain.go"]}' | python3 -B tests/ux/fast.py `+tc.args,
			also, "GOPROXY=off", "UX_SPECS=", "GITHUB_ACTIONS=")
		plans, err := filepath.Glob(filepath.Join(repo, ".alex-test/fast-*/plan.json"))
		if err != nil || len(plans) != 1 {
			t.Fatalf("%s: no plan %v\n%s", tc.args, err, said)
		}
		var got struct {
			Specs json.RawMessage
			Go    map[string]json.RawMessage
		}
		if err := json.Unmarshal([]byte(read(t, plans[0])), &got); err != nil {
			t.Fatal(err)
		}
		tight := func(raw json.RawMessage) string { return strings.Join(strings.Fields(string(raw)), "") }
		if tight(got.Specs) != tc.specs || tight(got.Go["./internal/node"]) != tc.tests {
			t.Errorf("%s: picked %s and %s\n%s", tc.args, got.Specs, got.Go["./internal/node"], said)
		}
		named := strings.Count(said, "这项不存在，没有加：")
		if first := strings.HasPrefix(tc.args, "--since"); (named == 6) != first || (named == 0) == first {
			t.Errorf("%s: named %d that are gone\n%s", tc.args, named, said)
		}
		// The whole package was to be vetted. Naming one test must not end that.
		if strings.HasPrefix(tc.args, "--since") && !strings.Contains(said, "-vet=all") {
			t.Errorf("the package is no longer vetted\n%s", said)
		}
	}
}

// Eight pages at a time on a calm computer, four on a busy one. GitHub and the
// second try of a release keep what they had.
func TestFastPagesMindTheLoad(t *testing.T) {
	t.Parallel()
	const probe = `import os, runpy
f = runpy.run_path("../ux/fast.py")
run = f["page_run"]
def check(cores, load, again, options, env, **set):
    for key in ("ALEX_UX_PATIENT", "GITHUB_ACTIONS", "ALEX_UX_RECORD"):
        os.environ.pop(key, None)
    os.environ.update(set)
    os.cpu_count = lambda: cores
    assert run(load, again) == (options, env), (cores, load, again, set, run(load, again))
quiet, side = {"ALEX_UX_RECORD": "0"}, "--fully-parallel"
check(10, 3, False, ["--workers=8", side], quiet)
check(18, 12, False, ["--workers=8", side], quiet)
check(18, 12.1, False, ["--workers=4", side], quiet)
check(8, 3, False, ["--workers=2", side], quiet)
check(18, 3, True, ["--workers=8", side], {})
check(18, 3, False, ["--workers=8", side], {}, ALEX_UX_RECORD="1")
check(18, 3, True, ["--workers=1"], {}, ALEX_UX_PATIENT="1")
check(4, 3, False, ["--workers=2"], {"ALEX_UX_PATIENT": "1"}, GITHUB_ACTIONS="true")
`
	if out, err := exec.Command("python3", "-B", "-c", probe).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A run that never began has nothing to try again. Trying would take the whole
// batch through once more and end the same way.
func TestFastDoesNotRetryAShortList(t *testing.T) {
	t.Parallel()
	source := t.TempDir()
	write(t, filepath.Join(source, "plan.json"), `{"specs":["task-pane.spec.js"],"go":{}}`)
	write(t, filepath.Join(source, "selected/flows.json"), `{"scope":"selected","tests":[],"failed":[],"missing":["task-pane.spec.js"],"not_started":true}`)
	said, code := bash(t, "../..", "python3 -B tests/ux/fast.py --failed-from "+source, "GITHUB_ACTIONS=")
	if code != 2 || !strings.Contains(said, "没有开跑") || !strings.Contains(said, "task-pane.spec.js") {
		t.Fatalf("got %d\n%s", code, said)
	}
}
