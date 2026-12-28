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
	repo, fake := t.TempDir(), t.TempDir()
	for _, file := range []string{"fast.py", "offline-vars.txt", "gates.py"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	for _, file := range []string{"docs/design/prototypes/managed.html", "internal/decide/cases.json",
		"tests/ux/a.spec.js", "tests/ux/b.spec.js"} {
		write(t, filepath.Join(repo, file), "")
	}
	write(t, filepath.Join(repo, ".gitignore"), ".alex-test/\n")
	write(t, filepath.Join(repo, "go.mod"), "module github.com/open-alex/alex\n\ngo 1.23\n")
	write(t, filepath.Join(repo, "cmd/alex/main.go"), "package main\nfunc main() { panic(\"do not execute this binary\") }\n")
	write(t, filepath.Join(repo, "internal/example/example_test.go"), `package example
import "testing"
func TestFixed(t *testing.T) {
	t.Run("子场景", func(t *testing.T) {
		t.Run("literal.*[one]", func(t *testing.T) {})
		t.Run("跳过", func(t *testing.T) { t.Skip("unavailable") })
	})
}
func TestNoTurnBeginsWithMoreThanTheOwnerSees(t *testing.T) {}
func TestSkipped(t *testing.T) { t.Skip("unavailable") }
func TestUnrelated(t *testing.T) { t.Fatal("wrong selection") }
`)
	write(t, filepath.Join(repo, "tests/ux/build.sh"), `mkdir -p "$1/bin"
echo rebuilt > "$1/bin/alex"
`)
	write(t, filepath.Join(fake, "npm"), `#!/bin/bash
mkdir -p node_modules/.bin && ln -s "$PROBE" node_modules/.bin/playwright
`)
	write(t, filepath.Join(fake, "playwright"), `#!/bin/bash
[[ "$1" == install ]] && exit 0
[[ "$1" == test && "$ALEX_UX_STRICT" == selected && -f "$UX_BIN" && -z "$ALEX_LIVE_CLI$UX_SHARD" ]] || exit 7
echo "selected $ALEX_UX_FILES"
mkdir -p "$UX_RESULTS"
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
	probe := func(dir string) (string, int) {
		return bash(t, repo, `python3 tests/ux/fast.py --failed-from "$SOURCE"`, "SOURCE="+dir, "GOPROXY=off",
			"PATH="+fake+":"+os.Getenv("PATH"), "PROBE="+filepath.Join(fake, "playwright"),
			"UX_SPECS=unrelated", "ALEX_LIVE_CLI=1", "UX_SHARD=1/2")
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

	quick := t.TempDir()
	selected := strings.Replace(local, "full", "selected", 1)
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
