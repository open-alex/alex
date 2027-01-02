package checks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCIBrowserSelection(t *testing.T) {
	repo := t.TempDir()
	write(t, filepath.Join(repo, "tests/ux/fast.py"), read(t, "../ux", "fast.py"))
	original := filepath.Join(repo, "web/src/components/chat/FlowDialog.tsx")
	write(t, original, "before")
	base := commitAll(t, repo)
	write(t, filepath.Join(repo, "docs/note.md"), "unrelated")
	docs := commitAll(t, repo)
	check := func(before, added string) {
		t.Helper()
		probe := `import os,runpy
f = runpy.run_path("tests/ux/fast.py")
expected = f["CI"] | set(os.environ["EXTRA"].split())
selected = f["ci_specs"](os.environ["BEFORE"])
assert expected == selected, (selected, expected)
`
		if out, code := bash(t, repo, "python3 -c '"+probe+"'", "BEFORE="+before, "EXTRA="+added); code != 0 {
			t.Fatalf("browser selection: %s", out)
		}
	}
	check(base, "")
	write(t, filepath.Join(repo, "plugins/larkagentx/source.py"), "source")
	plugin := commitAll(t, repo)
	check(docs, "feishu-access")
	// A renamed file still affects the old feature. New rules may only
	// add to the permanent checks, even for a force-push with no base.
	if err := os.Rename(original, filepath.Join(repo, "web/src/components/chat/new.tsx")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "internal/hub/slots.go"), "changed")
	routing := commitAll(t, repo)
	check(plugin, "work-flow slots stop takeover")
	write(t, filepath.Join(repo, "internal/decide/route.go"), "changed")
	stream := commitAll(t, repo)
	check(routing, "classifier")
	write(t, filepath.Join(repo, "web/src/components/chat/useChatStream.ts"), "changed")
	talk := commitAll(t, repo)
	check(stream, "stream rereads live-tail phone-reading")
	write(t, filepath.Join(repo, "web/src/components/chat/Talk.tsx"), "changed")
	managed := commitAll(t, repo)
	check(talk, "work-flow partial-table mission-autonomy task-session live-tail phone-reading")
	write(t, filepath.Join(repo, "docs/design/prototypes/managed.html"), "changed")
	cost := commitAll(t, repo)
	check(managed, "managed-preview")
	write(t, filepath.Join(repo, "web/src/lib/usageCost.ts"), "changed")
	composer := commitAll(t, repo)
	check(cost, "usage usage-work")
	write(t, filepath.Join(repo, "web/src/components/chat/Composer.tsx"), "changed")
	keys := commitAll(t, repo)
	check(composer, "composer composer-hints mobile-composer permission-receipt")
	write(t, filepath.Join(repo, "web/src/shell/Shell.tsx"), "changed")
	appearance := commitAll(t, repo)
	check(keys, "palette")
	write(t, filepath.Join(repo, "web/src/lib/appearance.ts"), "changed")
	typing := commitAll(t, repo)
	check(appearance, "appearance")
	write(t, filepath.Join(repo, "web/src/lib/composer.tsx"), "changed")
	origin := commitAll(t, repo)
	check(typing, "composer composer-hints")
	write(t, filepath.Join(repo, "internal/hub/origin.go"), "changed")
	beforePatrol := commitAll(t, repo)
	check(origin, "work-flow")
	write(t, filepath.Join(repo, "internal/hub/rsi.go"), "changed")
	beforeReconnect := commitAll(t, repo)
	check(beforePatrol, "usage usage-work patrol")
	write(t, filepath.Join(repo, "internal/hub/reconcile.go"), "changed")
	beforeDirect := commitAll(t, repo)
	check(beforeReconnect, "away")
	write(t, filepath.Join(repo, "tests/ux/arbitrary.spec.js"), "changed")
	write(t, filepath.Join(repo, "tests/ux/uncommitted.spec.js"), "changed")
	beforeSkin := commitAll(t, repo)
	check(beforeDirect, "arbitrary uncommitted")
	write(t, filepath.Join(repo, "web/src/lib/skin.ts"), "changed")
	beforeLimit := commitAll(t, repo)
	check(beforeSkin, "skin")
	write(t, filepath.Join(repo, "internal/hub/limit_wait.go"), "changed")
	beforeTable := commitAll(t, repo)
	check(beforeLimit, "limits")
	write(t, filepath.Join(repo, "internal/hub/missions_http.go"), "changed")
	beforeClaude := commitAll(t, repo)
	check(beforeTable, "partial-table mission-autonomy task-session")
	write(t, filepath.Join(repo, "internal/adapter/claude.go"), "changed")
	commitAll(t, repo)
	check(beforeClaude, "permission-receipt mobile-composer")
	for _, missing := range []string{"", strings.Repeat("0", 40), "--output=bad"} {
		check(missing, "front-desk project-spares aside panes web-terminal browser approval-card claude-approval work-flow slots stop takeover meet device-works node-upgrade node-version classifier no-device stream rereads managed-preview usage usage-work mobile-composer composer composer-hints palette appearance away patrol skin limits uncommitted arbitrary permission-receipt partial-table mission-autonomy task-session timeline chat-smooth reading settings restart live-tail phone-reading continue-trial")
	}
	workflow := read(t, "../../.github/workflows/ci.yml")
	for _, part := range []string{"github.event.pull_request.base.sha", `--ci-base "${BASE_SHA:-$(git merge-base origin/main HEAD)}"`,
		"/browser/fast-*/plan.json", "/browser/fast-*/selected/flows.json"} {
		if !strings.Contains(workflow, part) {
			t.Errorf("missing CI browser step %s", part)
		}
	}
}

// Only CI edits may avoid a product build. Mixed edits must run both lanes.
func TestWatchScope(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	for _, file := range []string{"fast.py", "evidence.py", "go-names.py", "offline-vars.txt"} {
		write(t, filepath.Join(repo, "tests/ux", file), read(t, "../ux", file))
	}
	write(t, filepath.Join(repo, "tests/ux/build.sh"), "echo BUILD_PROBE; exit 2\n")
	write(t, filepath.Join(repo, "tests/ux/sample.spec.js"), "")
	write(t, filepath.Join(repo, "Makefile"), "ci-check:\n\t@echo CI_PROBE; exit $$CHECK_CODE\n")
	base := commitAll(t, repo)
	write(t, filepath.Join(repo, "tests/ux/watch.js"), "// edit\n")
	for _, tc := range []struct {
		batch, checkCode string
		fail, ci, build  bool
	}{
		{`{"discover":true,"paths":[]}`, "0", false, true, false},
		{`{"discover":false,"paths":[".github/workflows/ci.yml"]}`, "1", true, true, false},
		{`{"discover":false,"paths":["tests/ux/sample.spec.js"]}`, "0", true, false, true},
		{`{"discover":false,"paths":["tests/ux/fast.py","tests/ux/sample.spec.js"]}`, "0", true, true, true},
		{`{"discover":false,"paths":["tests/ux/gone.spec.js","tests/ux/sample.spec.js"]}`, "0", true, false, false},
		{`{"discover":false,"paths":["../other.go"]}`, "0", true, false, false},
	} {
		out, code := bash(t, repo, `printf '%s' "$BATCH" | python3 tests/ux/fast.py --watch`,
			"BATCH="+tc.batch, "CHECK_CODE="+tc.checkCode, "UX_SPECS=unrelated")
		if (code != 0) != tc.fail || strings.Contains(out, "CI_PROBE") != tc.ci || strings.Contains(out, "BUILD_PROBE") != tc.build {
			t.Fatalf("watch %s exit %d: %s", tc.batch, code, out)
		}
	}
	// A specific file must not erase a shared fixture's core checks. It also
	// must not pull them in for a purely feature-specific edit.
	const mixed = `import runpy
f = runpy.run_path("tests/ux/fast.py")
plan = f["plan"]
one = "tests/ux/sample.spec.js"
assert plan([one])[0] == {"sample"}
assert plan([one, "docs/design/prototypes/managed.html"])[0] == {"sample", "managed-preview"}
for path in ("fixture.js", "device.js", "required.js", "playwright.config.js"):
    assert plan([one, "tests/ux/" + path])[0] == f["CI"] | {"sample"}
for path in ("internal/protocol/product.go", "internal/mcpshim/shim.go"):
    assert "TestBuiltinListsGolden" in plan([path])[1]["./internal/adapter"], path
`
	if out, code := bash(t, repo, "python3 -c '"+mixed+"'"); code != 0 {
		t.Fatal(out)
	}
	// Even with Git rename detection enabled, losing the old file must be
	// visible before a build or any part of a retry starts.
	if out, code := bash(t, repo, "git config diff.renames true && git mv tests/ux/sample.spec.js tests/ux/renamed.spec.js"); code != 0 {
		t.Fatal(out)
	}
	for _, mode := range []string{"staged", "committed", "ci"} {
		args := ""
		switch mode {
		case "committed":
			commitAll(t, repo)
		case "ci":
			args = " --ci-binary unused --ci-base " + base
		}
		out, code := bash(t, repo, "python3 tests/ux/fast.py"+args, "UX_SPECS=")
		if code == 0 || !strings.Contains(out, "UX_MISSING") || !strings.Contains(out, "sample.spec.js") || strings.Contains(out, "BUILD_PROBE") {
			t.Fatalf("%s rename went unnoticed: %d %s", mode, code, out)
		}
	}
}
