package checks

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Use a tiny checkout and a local Playwright stand-in. The real selector,
// Git and Go handle receipts, commit identity and the names actually run.
func TestFastRetry(t *testing.T) {
	t.Parallel()
	repo, fake := t.TempDir(), t.TempDir()
	for _, file := range []string{"fast.py", "evidence.py", "offline-vars.txt", "gates.py", "go-names.py"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	for _, file := range []string{"docs/design/prototypes/managed.html", "internal/decide/cases.json",
		"tests/ux/a.spec.js", "tests/ux/b.spec.js"} {
		write(t, filepath.Join(repo, file), "")
	}
	write(t, filepath.Join(repo, ".gitignore"), ".alex-test/\n")
	write(t, filepath.Join(repo, "Makefile"), "ci-check:\n\t@echo CI_PROBE; exit $$CHECK_CODE\n")
	write(t, filepath.Join(repo, "go.mod"), "module github.com/open-alex/alex\n\ngo 1.23\n")
	write(t, filepath.Join(repo, "cmd/alex/main.go"), "package main\nfunc main() { panic(\"do not execute this binary\") }\n")
	write(t, filepath.Join(repo, "internal/example/example_test.go"), `package example
import "testing"
func TestFixed(t *testing.T) {
	t.Run("子场景", func(t *testing.T) {
		t.Run("literal.*[one]", func(t *testing.T) {})
		t.Run("path//with/slash/", func(t *testing.T) {})
		t.Run("跳过", func(t *testing.T) { t.Skip("unavailable") })
	})
}
func TestNoTurnBeginsWithMoreThanTheOwnerSees(t *testing.T) {}
func TestSkipped(t *testing.T) { t.Skip("unavailable") }
func TestUnrelated(t *testing.T) { t.Fatal("wrong selection") }
`)
	write(t, filepath.Join(repo, "tests/ux/build.sh"), `mkdir -p "$1/bin"
if [[ -n "$SEED_BIN" ]]; then
  cp "$SEED_BIN" "$1/bin/alex" && printf '%s' "$SEED_LOG"
else
  echo rebuilt > "$1/bin/alex"
fi
`)
	write(t, filepath.Join(fake, "npm"), `#!/bin/bash
mkdir -p node_modules/.bin && ln -s "$PROBE" node_modules/.bin/playwright
`)
	write(t, filepath.Join(fake, "playwright"), `#!/bin/bash
[[ "$1" == install ]] && exit 0
[[ "$1" == test && "$ALEX_UX_STRICT" == selected && -f "$UX_BIN" && -z "$ALEX_LIVE_CLI$UX_SHARD" ]] || exit 7
echo "selected $ALEX_UX_FILES"
mkdir -p "$UX_RESULTS"
if [[ -n "$EXPECTED_IDS" ]]; then
  exec python3 "$PROBE.ids.py" "$@"
fi
if [ -f "$PROBE.empty" ]; then
  echo '{"scope":"selected","failed":[],"missing":[],"tests":[]}' > "$UX_RESULTS/flows.json"
else
  echo '{"scope":"selected","failed":[],"missing":[],"tests":[{"id":"a","file":"a.spec.js","attempts":["passed"]},{"id":"b","file":"b.spec.js","attempts":["passed"]},{"id":"domain","file":"域名 a.spec.js","attempts":["passed"]},{"id":"volume","file":"有量 b.spec.js","attempts":["passed"]}]}' > "$UX_RESULTS/flows.json"
fi
`)
	head := commitAll(t, repo)
	if out, code := bash(t, repo, "python3 tests/ux/fast.py", "UX_SPECS=   "); code == 0 || !strings.Contains(out, "没有选中页面文件") {
		t.Fatalf("empty selection: %d %s", code, out)
	}
	root := filepath.Join(repo, ".alex-test", "regression-20260101-010101.local")
	probe := func(dir string, extra ...string) (string, int) {
		env := []string{"SOURCE=" + dir, "GOPROXY=off",
			"PATH=" + fake + ":" + os.Getenv("PATH"), "PROBE=" + filepath.Join(fake, "playwright"),
			"UX_SPECS=unrelated", "ALEX_LIVE_CLI=1", "UX_SHARD=1/2", "CHECK_CODE=0"}
		return bash(t, repo, `python3 tests/ux/fast.py --failed-from "$SOURCE"`, append(env, extra...)...)
	}
	run := func(dir string, success bool, want string) {
		t.Helper()
		out, code := probe(dir)
		if (code == 0) != success || !strings.Contains(out, want) {
			t.Fatalf("expected success=%t and %q, got %d\n%s", success, want, code, out)
		}
	}
	const local = `{"scope":"full","tests":[{"id":"domain","file":"域名 a.spec.js","attempts":["failed","passed"]}],"failed":[],"missing":[]}`
	const mbp = `{"scope":"full","tests":[],"failed":[{"id":"volume","file":"有量 b.spec.js"}],"missing":["a.spec.js"]}`
	const failed = `{"Action":"fail","Package":"github.com/open-alex/alex/internal/example","Test":"TestFixed/子场景"}` + "\n"
	const pkg = `{"Action":"fail","Package":"github.com/open-alex/alex/internal/example"}` + "\n"
	write(t, filepath.Join(root, "local/flows.json"), local)
	write(t, filepath.Join(root, "mbp/flows.json"), mbp)
	write(t, filepath.Join(root, "go-events.jsonl"), failed+pkg)
	run(root, true, "selected a.spec.js b.spec.js")
	dirs, err := filepath.Glob(filepath.Join(repo, ".alex-test/fast-*"))
	if err != nil || len(dirs) != 1 || !strings.Contains(read(t, dirs[0], "go-events.jsonl"), `"Test":"TestFixed"`) || read(t, root, "local/flows.json") != local {
		t.Fatal("missing focused results or original receipt was overwritten", dirs, err)
	}

	// Only the retained artifact from the clean checkout may be reused.
	if out, code := bash(t, repo, `go build -ldflags "-X github.com/open-alex/alex/internal/version.Commit=$HEAD" -o "$SOURCE/alex" ./cmd/alex`,
		"GOPROXY=off", "HEAD="+head, "SOURCE="+root); code != 0 {
		t.Fatal(out)
	}
	binary := filepath.Join(root, "alex")
	sum := sha256.Sum256([]byte(read(t, binary)))
	log := fmt.Sprintf("alex 3.0.1 (protocol=1, commit=%s)\n%x  bin/alex\n", head, sum)
	write(t, filepath.Join(root, "build.log"), log)
	old := filepath.Join(root, "go-events.jsonl")
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	run(root, true, "复用已核验构建")
	t.Run("platform_receipts", func(t *testing.T) {
		// Linux and the host may both fail on the same test. Each gate
		// must agree with its own events before we union the local retry.
		const linuxFailed = `{"result":"failed","tests":"failed","binary":"passed"}`
		const linuxPassed = `{"result":"passed","tests":"passed","binary":"passed"}`
		const linuxNotRun = `{"result":"not_run","tests":"not_run","binary":"not_run"}`
		const gate = `{"scope":"offline","tests":1,"ended":1,"missing":[],"unexpected":[],"failed":["TestFixed/子场景","TestFixed","github.com/open-alex/alex/internal/example"]}`
		const passed = `{"scope":"offline","tests":1,"ended":1,"missing":[],"unexpected":[],"failed":[]}`
		parent := strings.Replace(failed, "/子场景", "", 1)
		good := strings.Replace(parent, "fail", "pass", 1)
		skip := strings.NewReplacer("pass", "skip", "TestFixed", "TestLiveTopicSet").Replace(good)
		optional := strings.Replace(passed, `"unexpected":[]`, `"skipped":["TestLiveTopicSet"],"unexpected":[]`, 1)
		bad := failed + parent + pkg
		lane := func(path, events, gates, result string) {
			t.Helper()
			for file, body := range map[string]string{"go-events.jsonl": events, "gates.json": gates, "result.json": result} {
				if body != "" {
					write(t, filepath.Join(path, file), body)
				}
			}
		}
		both := filepath.Join(repo, ".alex-test", "regression-20260101-010101.both")
		lane(both, bad, gate, "")
		lane(filepath.Join(both, "linux"), bad, gate, linuxFailed)
		write(t, filepath.Join(both, "local/flows.json"), local)
		write(t, filepath.Join(both, "mbp/flows.json"), strings.Replace(local, `"failed","passed"`, `"passed"`, 1))
		write(t, filepath.Join(both, "alex"), read(t, binary))
		write(t, filepath.Join(both, "build.log"), log)
		out, code := probe(both)
		_, result, found := strings.Cut(out, "定向检查结果 ")
		if code != 3 || !found || strings.Count(out, "Linux 失败用例 ") != 1 || !strings.Contains(out, "Linux 仍待复验") ||
			strings.Count(out, "+ go test ") != 1 || !strings.Contains(out, "-run ^(TestFixed)$ ") ||
			!strings.Contains(out, "selected a.spec.js") || !strings.Contains(out, "复用已核验构建") {
			t.Fatalf("merged retry: %d %s", code, out)
		}
		dir := strings.TrimSpace(result)
		linuxSource, err := filepath.EvalSymlinks(filepath.Join(both, "linux"))
		if err != nil {
			t.Fatal(err)
		}
		var plan struct {
			Platform string `json:"retry_platform"`
			Go       map[string][]string
			Pending  struct {
				Source string
				Go     map[string][]string
			} `json:"linux_pending"`
		}
		if err := json.Unmarshal([]byte(read(t, dir, "plan.json")), &plan); err != nil ||
			plan.Platform == "" || plan.Pending.Source != linuxSource ||
			strings.Join(plan.Pending.Go["./internal/example"], ",") != "TestFixed,TestFixed/子场景" ||
			strings.Join(plan.Go["./internal/example"], ",") != "TestFixed,TestFixed/子场景" {
			t.Fatalf("wrong origins: %+v %v", plan, err)
		}
		if !strings.Contains(read(t, dir, "timings.json"), `"exit": 3`) || read(t, dir, "build.log") != log ||
			sha256.Sum256([]byte(read(t, dir, "alex"))) != sum || read(t, both, "linux/go-events.jsonl") != bad {
			t.Fatal("lost status, retained candidate or Linux evidence")
		}
		if out, code = probe(dir); code != 3 || !strings.Contains(out, "Linux 仍待复验") || strings.Contains(out, "+ go ") || strings.Contains(out, "+ npm ") {
			t.Fatalf("a second local pass cannot settle Linux: %d %s", code, out)
		}
		// Only the guest failed. Its tests still get a local probe. A
		// local failure must keep exit 1 instead of the pending-only code.
		for _, tc := range []struct {
			name string
			code int
		}{{"TestFixed", 3}, {"TestSkipped", 1}} {
			dir := t.TempDir()
			lane(dir, good, passed, "")
			lane(filepath.Join(dir, "linux"), strings.ReplaceAll(bad, "TestFixed", tc.name), strings.ReplaceAll(gate, "TestFixed", tc.name), linuxFailed)
			if tc.code == 3 {
				write(t, filepath.Join(dir, "local/flows.json"), local)
			}
			out, code := probe(dir)
			if code != tc.code || !strings.Contains(out, "-run ^("+tc.name+")$ ") || strings.Contains(out, "+ npm ") != (tc.code == 3) || !strings.Contains(out, "Linux 仍待复验") {
				t.Fatalf("guest-only %s: %d %s", tc.name, code, out)
			}
		}
		for _, tc := range []struct {
			name, events, gates, state, want string
			code                             int
		}{
			{"guest passed", good, passed, linuxPassed, "selected a.spec.js", 0},
			{"guest allowed skip", skip, optional, linuxPassed, "selected a.spec.js", 0},
			{"optional guest", "", "", linuxNotRun, "Linux 未运行", 0},
			{"guest binary", good, passed, `{"result":"failed","tests":"passed","binary":"failed"}`, "Linux 发布程序", 3},
			{"missing result", bad, gate, "", "缺失 Linux 结果", 2},
			{"missing gates", bad, "", linuxFailed, "Linux 缺失 Go 回执", 2},
			{"missing events", "", gate, linuxFailed, "Linux 缺失 Go 回执", 2},
			{"duplicate on guest", bad + parent, gate, linuxFailed, "重复结束", 2},
			{"unrecorded skip", skip, passed, linuxPassed, "回执不完整", 2},
			{"lost parent", failed + pkg, gate, linuxFailed, "回执不完整", 2},
			{"mismatched status", bad, gate, linuxPassed, "不符", 2},
			{"guest unexpected skip", good, strings.Replace(passed, `"unexpected":[]`, `"unexpected":["TestFixed"]`, 1), linuxPassed, "回执不完整", 2},
			{"guest missing gate", good, strings.Replace(passed, `"missing":[]`, `"missing":["G01"]`, 1), linuxPassed, "回执不完整", 2},
			{"host failure cannot explain guest", good, gate, linuxFailed, "回执不完整", 2},
		} {
			dir := t.TempDir()
			if tc.code == 2 {
				lane(dir, bad, gate, "")
			}
			write(t, filepath.Join(dir, "local/flows.json"), local)
			lane(filepath.Join(dir, "linux"), tc.events, tc.gates, tc.state)
			out, code := probe(dir)
			if code != tc.code || !strings.Contains(out, tc.want) || strings.Contains(out, "+ go ") ||
				strings.Contains(out, "+ npm ") != (tc.code != 2) {
				t.Fatalf("%s: %d %s", tc.name, code, out)
			}
		}
	})
	write(t, filepath.Join(root, "build.log"), strings.Replace(log, head, strings.Repeat("a", 40), 1))
	run(root, true, "重新构建")
	write(t, filepath.Join(root, "build.log"), log)
	write(t, filepath.Join(repo, "tests/ux/a.spec.js"), "// changed")
	run(root, true, "重新构建")
	write(t, filepath.Join(repo, "tests/ux/a.spec.js"), "")
	outside := filepath.Join(t.TempDir(), "alex")
	if err := os.Rename(binary, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, binary); err != nil {
		t.Fatal(err)
	}
	run(root, true, "重新构建")
	if err := os.Remove(binary); err != nil {
		t.Fatal(err)
	}
	write(t, binary, "changed binary")
	run(root, true, "重新构建")
	// Even a matching SHA in an untrusted log cannot turn a script into Alex.
	write(t, filepath.Join(root, "build.log"), fmt.Sprintf("alex 3.0.1 (protocol=1, commit=%s)\n%x  bin/alex\n", head, sha256.Sum256([]byte(read(t, binary)))))
	run(root, true, "重新构建")

	t.Run("exact_browser_ids", func(t *testing.T) { checkExactRetries(t, repo, fake) })

	t.Run("retained_fast_build", func(t *testing.T) {
		// Drive the real Makefile, independently of the failed browser receipt.
		check := func(target, reuse, keep string, reused bool) string {
			t.Helper()
			out, code := bash(t, repo, `make -f "$LAUNCHER" "$TARGET"`, "LAUNCHER="+script(t, "../Makefile"), "TARGET="+target,
				"PATH="+fake+":"+os.Getenv("PATH"), "PROBE="+filepath.Join(fake, "playwright"), "GOPROXY=off",
				"UX_SPECS=a b", "SEED_BIN="+outside, "SEED_LOG="+log, "FROM="+root, "REUSE_FROM="+reuse, "ALEX_KEEP_TEST_BUILD="+keep)
			_, dir, found := strings.Cut(out, "定向检查结果 ")
			dir, _, _ = strings.Cut(dir, "\n")
			if code != 0 || !found || !strings.Contains(out, "selected a.spec.js b.spec.js") ||
				strings.Contains(out, "复用已核验构建") != reused || strings.Contains(out, "+ bash ") == reused {
				t.Fatalf("%s reuse=%t, exit %d: %s", target, reused, code, out)
			}
			return dir
		}
		first := check("regression-fast", "", "1", false)
		if info, err := os.Stat(filepath.Join(first, "alex")); err != nil || info.Mode().Perm() != 0o700 ||
			sha256.Sum256([]byte(read(t, first, "alex"))) != sum || read(t, first, "build.log") != log {
			t.Fatalf("invalid retained binary or build log: %v", err)
		}
		second := check("regression-fast", first, "0", true)
		check("regression-failed", second, "0", true)
		write(t, filepath.Join(first, "alex"), "tampered")
		check("regression-fast", first, "0", false)
		write(t, filepath.Join(repo, "new.go"), "package example\n")
		check("regression-fast", second, "0", false)
		commitAll(t, repo)
		check("regression-fast", second, "0", false)
	})

	quick := t.TempDir()
	selected := strings.Replace(local, "full", "selected", 1)
	t.Run("mixed_watch_emits_named_results", func(t *testing.T) {
		write(t, filepath.Join(repo, "internal/example/named_test.go"), `package example
import "testing"
func TestNamed(t *testing.T) { t.Run("one", func(t *testing.T) { t.Log("not part of a receipt") }) }
func TestLiveTopicSet(t *testing.T) { t.Skip("no local exam requested") }
`)
		write(t, filepath.Join(repo, "internal/helper/helper.go"), "package helper\n")
		out, code := bash(t, repo, `printf '%s' "$BATCH" | python3 tests/ux/fast.py --watch`,
			`BATCH={"discover":false,"paths":["tests/ux/fast.py","tests/ux/a.spec.js","internal/example/named_test.go","internal/helper/helper.go"]}`,
			"CHECK_CODE=1", "PATH="+fake+":"+os.Getenv("PATH"), "PROBE="+filepath.Join(fake, "playwright"), "GOPROXY=off")
		_, result, found := strings.Cut(out, "定向检查结果 ")
		if !found || code == 0 || !strings.Contains(out, "CI_PROBE") || !strings.Contains(out, "+ go vet ./internal/helper") || !strings.Contains(out, "selected a.spec.js") {
			t.Fatalf("mixed run: %d %s", code, out)
		}
		dir := strings.TrimSpace(result)
		events := read(t, dir, "go-events.jsonl")
		for _, name := range []string{"TestNamed", "TestNamed/one", "TestLiveTopicSet"} {
			if strings.Count(events, `"Test":"`+name+`"`) != 1 {
				t.Fatalf("missing or repeated %s: %s", name, events)
			}
		}
		for line := range strings.SplitSeq(strings.TrimSpace(events), "\n") {
			var event map[string]string
			if json.Unmarshal([]byte(line), &event) != nil || event["Package"] != "github.com/open-alex/alex/internal/example" {
				t.Fatalf("invalid terminal event: %s", line)
			}
			want := "pass"
			if event["Test"] == "TestLiveTopicSet" {
				want = "skip"
			}
			if event["Action"] != want {
				t.Fatalf("want %s: %s", want, line)
			}
			for key := range event {
				if key != "Action" && key != "Package" && key != "Test" {
					t.Fatalf("unnecessary event data: %s", line)
				}
			}
		}
		if out, code = probe(dir); code != 0 || !strings.Contains(out, "CI_PROBE") || strings.Contains(out, "+ go ") || strings.Contains(out, "+ npm ") {
			t.Fatalf("only ci-check should run again: %d %s", code, out)
		}
		// Even the right test name cannot explain a different skip. A failed
		// test explicitly requested again must run regardless of the reason.
		raw := read(t, dir, "go.log")
		broken := strings.ReplaceAll(raw, "no local exam requested", "broken fixture")
		write(t, filepath.Join(dir, "go.log"), broken)
		run(dir, false, "缺失上轮 Go 检查结果")
		// Only the invalid skip should become an explicit retry.
		write(t, filepath.Join(dir, "go.log"), raw+strings.ReplaceAll(broken, "TestLiveTopicSet", "TestLiveSplitSet"))
		const audit = `import os,runpy,pathlib
allowed = runpy.run_path("tests/ux/fast.py")["allowed_skips"]
pkg = "github.com/open-alex/alex/internal/example"
valid, invalid = (pkg, "TestLiveTopicSet"), (pkg, "TestLiveSplitSet")
assert allowed(pathlib.Path(os.environ["LOG"]), {valid, invalid}) == {valid}
`
		if out, code = bash(t, repo, "python3 -c '"+audit+"'", "LOG="+filepath.Join(dir, "go.log")); code != 0 {
			t.Fatal(out)
		}
		write(t, filepath.Join(dir, "go.log"), raw)
		write(t, filepath.Join(dir, "plan.json"), `{"scope":"selected","failed_from":"prior",`+strings.TrimPrefix(read(t, dir, "plan.json"), "{"))
		run(dir, false, "缺失上轮 Go 检查结果")
	})
	t.Run("truncated_mixed_run", func(t *testing.T) {
		const plan = `{"specs":["a.spec.js"],"required_files":["域名 a.spec.js"],"ci_check":true,"go":{"./internal/example":["TestFixed","TestFixed/子场景"]}}`
		child := strings.Replace(failed, "fail", "pass", 1)
		parent := strings.Replace(child, "/子场景", "", 1)
		for _, tc := range []struct{ name, rows, page, exit string }{
			{"missing child", parent, selected, "0"},
			{"missing parent", child, selected, "0"},
			{"skipped child", parent + strings.Replace(child, "pass", "skip", 1), selected, "0"},
			{"other package", parent + strings.Replace(child, "internal/example", "internal/helper", 1), selected, "0"},
			{"duplicate", parent + child + parent, selected, "0"},
			{"unexplained exit", parent + child, selected, "1"},
			{"switched entry", parent + child, strings.Replace(selected, "域名 a", "a", 1), "0"},
		} {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "plan.json"), plan)
			write(t, filepath.Join(dir, "go-events.jsonl"), tc.rows)
			write(t, filepath.Join(dir, "selected/flows.json"), tc.page)
			write(t, filepath.Join(dir, "timings.json"), `{"go":{"exit":`+tc.exit+`},"browser":{"exit":1},"ci_check":{"exit":1}}`)
			out, code := probe(dir)
			if code == 0 || !strings.Contains(out, "无法安全复验") || strings.Contains(out, "CI_PROBE") || strings.Contains(out, "+ npm ") || strings.Contains(out, "+ go ") {
				t.Fatalf("%s: accepted incomplete evidence: %d %s", tc.name, code, out)
			}
		}
	})
	t.Run("do_not_drop_a_failed_vet_during_browser_retry", func(t *testing.T) {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "plan.json"), `{"specs":["a.spec.js"],"go":{"./internal/example":[]}}`)
		write(t, filepath.Join(dir, "selected/flows.json"), selected)
		write(t, filepath.Join(dir, "go.log"), "vet: missing import")
		run(dir, false, "上轮 Go 检查")
		write(t, filepath.Join(dir, "timings.json"), `{"go":{"exit":1}}`)
		run(dir, false, "上轮 Go 检查")
		write(t, filepath.Join(dir, "timings.json"), `{"go":{"exit":0}}`)
		run(dir, true, "selected a.spec.js")
	})
	t.Run("mixed_ci_retry", func(t *testing.T) {
		for _, tc := range []struct{ ci, ui, goFailed, failAgain bool }{
			{true, false, false, true}, {true, true, false, false}, {false, true, false, false}, {true, false, true, false},
		} {
			dir := t.TempDir()
			exit := map[bool]string{true: "1", false: "0"}
			write(t, filepath.Join(dir, "plan.json"), `{"specs":["a.spec.js"],"ci_check":true}`)
			write(t, filepath.Join(dir, "timings.json"), `{"ci_check":{"exit":`+exit[tc.ci]+`},"browser":{"exit":`+exit[tc.ui]+`}}`)
			receipt := selected
			if !tc.ui {
				receipt = strings.Replace(receipt, `"failed","passed"`, `"passed"`, 1)
			}
			write(t, filepath.Join(dir, "selected/flows.json"), receipt)
			if tc.goFailed {
				write(t, filepath.Join(dir, "go-events.jsonl"), failed)
			}
			out, code := probe(dir, "CHECK_CODE="+exit[tc.failAgain])
			if (code != 0) != tc.failAgain || strings.Contains(out, "CI_PROBE") != tc.ci ||
				strings.Contains(out, "+ npm ") != tc.ui || strings.Contains(out, "+ go test ") != tc.goFailed {
				t.Fatalf("wrong retry for %+v, exit %d: %s", tc, code, out)
			}
			if tc.failAgain {
				_, again, _ := strings.Cut(out, "定向检查结果 ")
				run(strings.TrimSpace(again), true, "CI_PROBE")
			}
		}
	})
	write(t, filepath.Join(quick, "selected/flows.json"), selected)
	run(quick, true, "selected a.spec.js")
	// A sibling test in the same file is no substitute for a lost case.
	write(t, filepath.Join(quick, "selected/flows.json"), strings.Replace(selected, `"id":"domain"`, `"id":"removed"`, 1))
	run(quick, false, "UX_MISSING 用例 ID")
	write(t, filepath.Join(quick, "selected/flows.json"), selected)
	write(t, filepath.Join(fake, "playwright.empty"), "")
	run(quick, false, "UX_MISSING")
	write(t, filepath.Join(quick, "selected/flows.json"), strings.Replace(selected, "域名 a", "../a", 1))
	run(quick, false, "无法安全复验")
	onlyGo := t.TempDir()
	event := filepath.Join(onlyGo, "go-events.jsonl")
	write(t, filepath.Join(onlyGo, "plan.json"), `{"specs":[]}`)
	t.Run("failed_required_test_is_in_the_inventory", func(t *testing.T) {
		dir := t.TempDir()
		const name = "TestNoTurnBeginsWithMoreThanTheOwnerSees"
		const receipt = `{"tests":1,"ended":1,"failed":["TestNoTurnBeginsWithMoreThanTheOwnerSees"],"missing":["Alex3_DispatchPermissions"],"unexpected":[]}`
		gates := filepath.Join(dir, "gates.json")
		write(t, filepath.Join(dir, "go-events.jsonl"), strings.Replace(failed, "TestFixed/子场景", name, 1))
		write(t, gates, receipt)
		run(dir, true, name)
		for _, invalid := range []string{
			strings.Replace(receipt, "Alex3_DispatchPermissions", "OtherGate", 1),
			strings.Replace(receipt, `"ended":1`, `"ended":0`, 1),
			strings.Replace(receipt, `"unexpected":[]`, `"unexpected":["TestOther"]`, 1),
			strings.Replace(receipt, `"failed":["TestNoTurnBeginsWithMoreThanTheOwnerSees"]`, `"failed":[]`, 1),
		} {
			write(t, gates, invalid)
			run(dir, false, "无法安全复验")
		}
	})
	t.Run("exact_subtests", func(t *testing.T) {
		child := func(name string) string { return strings.Replace(failed, "子场景", "子场景/"+name, 1) }
		write(t, event, child("literal.*[one]"))
		out, code := probe(onlyGo)
		if code != 0 || !strings.Contains(out, "-run ^(TestFixed)$ ") || !strings.Contains(out, `"Test":"TestFixed/子场景/literal.*[one]"`) {
			t.Fatalf("subtest name must stay out of the test command: %s", out)
		}
		write(t, event, child("path//with/slash/"))
		run(onlyGo, true, "TestFixed/子场景/path//with/slash/")
		raw := child("删除") + child("跳过") + failed
		write(t, event, raw)
		out, code = probe(onlyGo)
		if code == 0 || !strings.Contains(out, "没有运行") {
			t.Fatalf("parent pass hid lost subtests: %s", out)
		}
		first, _, _ := strings.Cut(out, "\n")
		_, next, ok := strings.Cut(first, "定向检查，不作发布证据 ")
		if !ok || read(t, event) != raw {
			t.Fatalf("unsaved or overwritten retry evidence: %s", out)
		}
		events := read(t, next, "go-events.jsonl")
		missing := map[string]bool{"TestFixed/子场景/删除": true, "TestFixed/子场景/跳过": true}
		for line := range strings.SplitSeq(strings.TrimSpace(events), "\n") {
			var row struct{ Action, Test string }
			if err := json.Unmarshal([]byte(line), &row); err != nil {
				t.Fatal(err)
			}
			if row.Action == "fail" {
				delete(missing, row.Test)
			}
		}
		if len(missing) > 0 {
			t.Fatalf("retry lost %v: %s", missing, events)
		}
		if out, code = probe(next); code == 0 || !strings.Contains(out, "没有运行") {
			t.Fatal("a further retry hid missing children", out)
		}
	})
	for _, source := range []string{"browser.log", "plan.json", "build.log"} {
		t.Run("browser_never_started_"+source, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "go-events.jsonl"), failed)
			write(t, filepath.Join(dir, source), `{"specs":["a.spec.js"]}`)
			if out, code := probe(dir); code == 0 || !strings.Contains(out, "缺失") || strings.Contains(out, "+ go test") {
				t.Fatal("a failed browser start was mistaken for a Go-only selection", out)
			}
		})
	}
	t.Run("lost_previous_browser_id", func(t *testing.T) {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "go-events.jsonl"), failed)
		write(t, filepath.Join(dir, "plan.json"), `{"specs":["a.spec.js"],"required_ids":["removed"]}`)
		write(t, filepath.Join(dir, "selected/flows.json"), `{"scope":"selected","tests":[{"id":"sibling","file":"a.spec.js","attempts":["passed"]}],"failed":[],"missing":[]}`)
		if out, code := probe(dir); code == 0 || !strings.Contains(out, "removed") || strings.Contains(out, "+ go test") {
			t.Fatal("a lost browser ID was mistaken for a Go-only selection", out)
		}
	})
	write(t, event, strings.Replace(failed, "子场景", "", 1))
	run(onlyGo, false, "无法安全复验")
	write(t, event, strings.Replace(failed, "TestFixed", "TestGone", 1))
	run(onlyGo, false, "没有运行")
	write(t, event, strings.Replace(failed, "TestFixed", "TestSkipped", 1))
	run(onlyGo, false, "没有运行")
	write(t, event, pkg)
	run(onlyGo, false, "包级失败")
	write(t, event, "")
	run(onlyGo, false, "没有完成的 Go 测试记录")
	write(t, event, strings.Replace(failed, "TestFixed", "Test.*", 1))
	run(onlyGo, false, "无法安全复验")
	write(t, event, strings.Replace(failed, "internal/example", "../external", 1))
	run(onlyGo, false, "无法安全复验")
	write(t, event, failed)
	write(t, filepath.Join(onlyGo, "selected/flows.json"), `{"scope":"selected","tests":[],"failed":[],"missing":[]}`)
	run(onlyGo, false, "没有执行记录")
	run(t.TempDir(), false, "没有可定位的失败")
}

// A selected ID includes both the project and the containing describes. The
// reporter must not accept a different test with the same file and title.
func checkExactRetries(t *testing.T, repo, fake string) {
	t.Helper()
	// Check the CLI and reporter inputs independently of the output receipt.
	// The real last-run reporter overwrites the supplied file at the end.
	write(t, filepath.Join(fake, "playwright.ids.py"), `import json, os, sys
from pathlib import Path
env = os.environ
want = sorted(json.loads(env["EXPECTED_IDS"]))
args = sys.argv[1:]
assert sorted(json.loads(env.get("ALEX_UX_RETRY_IDS") or "[]")) == want
if want:
    assert args.count("--last-failed") == args.count("--last-failed-file") == 1
    selection = Path(args[args.index("--last-failed-file") + 1])
    assert selection.is_absolute() and selection.is_file() and not selection.is_symlink()
    assert selection.resolve().is_relative_to(Path.cwd().parent.resolve())
    assert not selection.resolve().is_relative_to(Path(env["SOURCE"]).resolve())
    assert sorted(json.loads(selection.read_text())["failedTests"]) == want
    selection.write_text('{"status":"passed","failedTests":[]}')
else:
    assert "--last-failed" not in args and "--last-failed-file" not in args
    assert not env.get("PLAYWRIGHT_LAST_RUN_OUTPUT_FILE")
print("checked retry inputs")
(Path(env["UX_RESULTS"]) / "flows.json").write_text(env["PROBE_RESULT"])
sys.exit(int(env["PROBE_EXIT"]))
`)
	const local = "aaaaaaaaaaaaaaaaaaaa-11111111111111111111"
	const domain = "aaaaaaaaaaaaaaaaaaaa-22222222222222222222"
	const volume = "bbbbbbbbbbbbbbbbbbbb-33333333333333333333"
	const sibling = "aaaaaaaaaaaaaaaaaaaa-44444444444444444444"
	const other = "bbbbbbbbbbbbbbbbbbbb-55555555555555555555"
	row := func(id, file string, attempts ...string) string {
		data, err := json.Marshal(map[string]any{"id": id, "file": file, "attempts": attempts, "title": "同名"})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	a := row(local, "a.spec.js", "passed")
	b := row(domain, "域名 a.spec.js", "passed")
	c := row(volume, "有量 b.spec.js", "passed")
	d := row(sibling, "a.spec.js", "passed")
	e := row(other, "b.spec.js", "passed")
	failed := row(local, "a.spec.js", "failed")
	failedVolume := row(volume, "有量 b.spec.js", "timedOut")
	// Overlap between machines and between failed[] and tests[] is normal.
	first := `{"scope":"full","tests":[` + failed + `,` + b + `,` + failedVolume + `],"failed":[` + failed + `,` + failedVolume + `],"missing":[]}`
	second := `{"scope":"full","tests":[` + a + `,` + row(domain, "域名 a.spec.js", "failed", "passed") + `,` + failedVolume + `],"failed":[],"missing":[]}`
	exact := strings.Join([]string{c, b, a}, ",")
	full := exact + "," + d + "," + e
	for _, tc := range []struct {
		name, rows string
		ok         bool
	}{
		{"passed", exact, true},
		{"omitted", a + "," + c, false},
		{"extra", exact + "," + d, false},
		{"sibling instead", d + "," + b + "," + c, false},
		{"duplicate", exact + "," + b, false},
		{"swapped projects", row(domain, "a.spec.js", "passed") + "," + row(local, "域名 a.spec.js", "passed") + "," + c, false},
		{"retried", a + "," + row(domain, "域名 a.spec.js", "failed", "passed") + "," + c, false},
		{"skipped", a + "," + row(domain, "域名 a.spec.js", "skipped") + "," + c, false},
		{"runner failed", exact, false},
		{"force files", full, true},
		{"missing file", full, true},
		{"legacy id", strings.ReplaceAll(full, domain, "legacy"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := filepath.Join(t.TempDir(), "旧 [报告] 目录")
			input := second
			want := `["` + local + `","` + domain + `","` + volume + `"]`
			cmd := `python3 tests/ux/fast.py --failed-from "$SOURCE"`
			exit := "0"
			switch tc.name {
			case "force files":
				want = "[]"
				cmd += " --retry-files"
			case "missing file":
				want = "[]"
				input = strings.Replace(input, `"missing":[]`, `"missing":["b.spec.js"]`, 1)
			case "legacy id":
				want = "[]"
				input = strings.ReplaceAll(input, domain, "legacy")
			case "runner failed":
				exit = "19"
			}
			write(t, filepath.Join(source, "local/flows.json"), first)
			write(t, filepath.Join(source, "mbp/flows.json"), input)
			write(t, filepath.Join(source, ".last-run.json"), "untouched")
			said, code := bash(t, repo, cmd, "SOURCE="+source, "PATH="+fake+":"+os.Getenv("PATH"), "PROBE="+filepath.Join(fake, "playwright"),
				"GOPROXY=off", "ALEX_LIVE_CLI=1", "UX_SHARD=1/2", "UX_SPECS=unrelated",
				"PLAYWRIGHT_LAST_RUN_OUTPUT_FILE="+filepath.Join(source, ".last-run.json"),
				"ALEX_UX_RETRY_IDS="+`["`+sibling+`"]`, "EXPECTED_IDS="+want, "PROBE_EXIT="+exit,
				"PROBE_RESULT="+`{"scope":"selected","failed":[],"missing":[],"tests":[`+tc.rows+`]}`)
			if (code == 0) != tc.ok || !strings.Contains(said, "checked retry inputs") {
				t.Fatalf("unexpected retry result %d: %s", code, said)
			}
			if tc.name == "runner failed" || tc.name == "swapped projects" || tc.name == "extra" {
				// A second retry must not hide a broken browser selection behind
				// an unrelated Go failure in the same evidence directory.
				line, _, _ := strings.Cut(said, "\n")
				_, result, found := strings.Cut(line, "定向检查，不作发布证据 ")
				if !found {
					t.Fatal("missing output location", said)
				}
				write(t, filepath.Join(result, "go-events.jsonl"), `{"Action":"fail","Package":"github.com/open-alex/alex/internal/example","Test":"TestFixed"}`)
				out, code := bash(t, repo, `python3 tests/ux/fast.py --failed-from "$SOURCE"`, "SOURCE="+result, "GOPROXY=off")
				if code == 0 || !strings.Contains(out, "无法安全复验") || strings.Contains(out, "+ go test") {
					t.Fatal("subsequent retry ignored the browser failure", out)
				}
			}
			if read(t, source, "local/flows.json") != first || read(t, source, "mbp/flows.json") != input || read(t, source, ".last-run.json") != "untouched" {
				t.Fatal("original evidence was overwritten")
			}
		})
	}
	// Invalid evidence cannot supply a test selector or invoke the runner.
	for name, sourceRow := range map[string]string{
		"missing id":     row("", "域名 a.spec.js", "failed"),
		"conflicting id": row(local, "域名 a.spec.js", "failed"),
	} {
		t.Run(name, func(t *testing.T) {
			source := t.TempDir()
			write(t, filepath.Join(source, "local/flows.json"), first)
			write(t, filepath.Join(source, "mbp/flows.json"), `{"scope":"full","tests":[`+sourceRow+`],"failed":[],"missing":[]}`)
			out, code := bash(t, repo, `python3 tests/ux/fast.py --failed-from "$SOURCE"`,
				"SOURCE="+source, "GOPROXY=off", "PROBE="+filepath.Join(fake, "playwright"), "PATH="+fake+":"+os.Getenv("PATH"))
			if code == 0 || !strings.Contains(out, "无法安全复验") || strings.Contains(out, "+ npm") {
				t.Fatalf("invalid ID reached the runner: %d %s", code, out)
			}
		})
	}
}
