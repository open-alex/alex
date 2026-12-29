package checks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Run the real CLI in a throwaway checkout, also when the regression snapshot
// has no .git. Only the read commands below are available on fake GitHub.
func TestCIResult(t *testing.T) {
	t.Parallel()
	const commit = "0123456789abcdef0123456789abcdef01234567"
	const url = "https://example.invalid/repo/actions/runs/7"
	const job = `{"name":"tests (hub 2/4)","databaseId":125,"conclusion":"failure","url":"https://example.invalid/job/999","completedAt":"2026-01-01T12:01:00Z"}`
	const gate = `{"name":"gates","databaseId":126,"conclusion":"failure","completedAt":"2026-01-01T12:01:10Z"}`
	const first = `{"databaseId":7,"headSha":"` + commit + `","event":"push","headBranch":"main","attempt":1,"status":"completed","conclusion":"failure","createdAt":"2026-01-01T12:00:00Z","updatedAt":"2026-01-01T12:01:10Z","jobs":[` + job + `,` + gate + `]}`
	const again = `{"databaseId":7,"headSha":"` + commit + `","event":"push","headBranch":"main","attempt":2,"status":"completed","conclusion":"success","createdAt":"2026-01-01T12:00:00Z","updatedAt":"2026-01-01T12:03:21Z","jobs":[{"name":"tests (hub 2/4)","conclusion":"success"}]}`
	const failed = `[{"databaseId":7,"status":"completed","conclusion":"failure","url":"` + url + `"}]`
	passed := strings.Replace(failed, "failure", "success", 1)
	noSteps := strings.ReplaceAll(first, `"conclusion":"failure","completedAt"`, `"conclusion":"failure","steps":[],"completedAt"`)
	noSteps = strings.Replace(noSteps, `"url":"https://example.invalid/job/999"`, `"steps":[],"url":"https://example.invalid/job/999"`, 1)
	mixed := strings.Replace(noSteps, `"steps":[],"completedAt"`, `"steps":[{"name":"verify"}],"completedAt"`, 1)
	notes := map[string]string{
		"account limit":           `[{"annotation_level":"failure","message":"The job was not started because recent account payments have failed or your spending limit needs to be increased. PRIVATE"}]`,
		"mixed account failure":   `[{"annotation_level":"failure","message":"The job was not started because of the spending limit"}]`,
		"unrelated start failure": `[{"annotation_level":"failure","message":"The job was not started because a runner was unavailable."}]`,
		"unrelated annotation":    `[{"annotation_level":"notice","message":"The job was not started because of the spending limit."}]`,
		"invalid annotations":     "not json",
	}
	two := strings.Replace(first, gate, `{"name":"tests (rest)","databaseId":127,"conclusion":"failure"}`, 1)
	stillFailed := strings.NewReplacer(`"attempt":1`, `"attempt":2`, "hub 2/4", "hub 3/4", "125", "128").Replace(first)
	const buildMissing = "##[error]Unable to download artifact(s): Artifact not found for name: hub-race-" + commit
	const program = `{"name":"program","databaseId":130,"conclusion":"success"}`
	const proof = `{"name":"browser (0)","databaseId":131,"conclusion":"success"}`
	const browser = `{"name":"browser (1)","databaseId":132,"conclusion":"failure"}`
	const missingProgram = "##[error]Unable to download artifact(s): Artifact not found for name: browser-program-" + commit
	const missingProof = "UX_MISSING browser inventory: missing browser proofs for " + commit + ": browser-proof-"
	oneBrowser := strings.Replace(first, job, program+","+proof+","+browser, 1)
	onlyGate := strings.Replace(oneBrowser, browser, strings.Replace(browser, "failure", "success", 1), 1)
	older := strings.ReplaceAll(first, "2026-01-01", "2020-01-01")
	logs := map[string]string{
		"browser did not start": strings.Repeat("UX_FAILED a.spec.js:5 example (not run)\n", 35) +
			"##[error]Error: INFRA browser preflight failed, UI regression incomplete: no frames\n" +
			"GO_FAILED github.com/open-alex/alex/internal/hub TestStopped\n",
		"gone events":              "ValueError: missing test lanes: ['events-rest'], unexpected: []",
		"empty stream":             "ValueError: empty test artifact parts/events-0/events.jsonl",
		"unrelated artifact":       "ValueError: missing test lanes: [], unexpected: ['logs']",
		"gone build":               buildMissing,
		"another build":            strings.Replace(buildMissing, commit, strings.Repeat("a", 40), 1),
		"missing successful shard": "ValueError: missing test lanes: ['0', '1']",
		"missing failed shard":     "ValueError: missing test lanes: ['1']",
		"build itself failed":      "ValueError: missing test lanes: ['0', '1', '2', '3']",
		"only a possible expiry":   "Please ensure that your artifact is not expired",
		"browser failed":           missingProof + "1",
		"browser program gone":     missingProgram + "\n" + missingProof + "1",
		"browser proof gone":       missingProof + "0",
		"two browser proofs gone":  missingProof + "0,browser-proof-1",
		"browser program failed":   missingProgram,
		"browser and Go":           missingProgram,
		"invalid program ID":       missingProgram,
		"other browser commit":     strings.Replace(missingProgram, commit, strings.Repeat("a", 40), 1),
		"other proof commit":       strings.Replace(missingProof, commit, strings.Repeat("a", 40), 1) + "0",
		"older browser archive":    missingProgram + "-attempt1",
		"extra proof":              "UX_MISSING browser inventory: unexpected browser job",
		"possible browser expiry":  "Please ensure that your artifact is not expired",
	}
	for _, tc := range []struct {
		name, run, view, original string
		exit                      int
		contains, absent          []string
	}{
		{"account limit", failed, noSteps, "", 1, []string{"账单限制", "Billing & plans", "没有通过"}, []string{"gh run rerun", "TestOnLinux", "PRIVATE"}},
		{"mixed account failure", failed, mixed, "", 1, []string{"账单限制", "TestOnLinux"}, []string{"gh run rerun"}},
		{"unrelated start failure", failed, noSteps, "", 1, []string{"没有通过"}, []string{"账单限制"}},
		{"unrelated annotation", failed, noSteps, "", 1, []string{"没有通过"}, []string{"账单限制"}},
		{"invalid annotations", failed, noSteps, "", 1, []string{"没有通过"}, []string{"账单限制", "Traceback"}},
		{"annotations unavailable", failed, noSteps, "", 1, []string{"没有通过"}, []string{"账单限制", "Traceback"}},
		{"one failed shard", failed, first, "", 1,
			[]string{"没有通过", "TestOnLinux", "首轮", "1分10秒", "总耗时", "tests (hub 2/4)", "https://example.invalid/job/999", "gh run rerun --job 125", url + "/attempts/1"},
			[]string{"--job 999", "--job 126", "--failed"}},
		{"more than one", failed, two, "", 1,
			[]string{"tests (hub 2/4)", "tests (rest)", "gh run rerun 7 --failed"}, []string{"--job"}},
		{"different failure on retry", failed, stillFailed, first, 1,
			[]string{"首轮未通过的分片  tests (hub 2/4)", "本轮未通过的分片  tests (hub 3/4)", "gh run rerun --job 128"}, []string{"--job 125"}},
		{"passed on second attempt", passed, again, first, 0,
			[]string{"检查通过了", "首轮", "1分10秒", "总耗时", "3分21秒", "tests (hub 2/4)", url + "/attempts/1"}, []string{"gh run rerun", "TestOnLinux"}},
		{"first attempt unavailable", passed, again, "", 0,
			[]string{"检查通过了", url + "/attempts/1", "3分21秒"}, []string{"gh run rerun", "1分10秒"}},
		{"old gh", failed, "", "", 1,
			[]string{"没有通过", "TestOnLinux", url, "gh run rerun 7 --failed"}, []string{"--job"}},
		{"unreadable details", passed, "bad json", "", 0,
			[]string{"检查通过了", url}, []string{"Traceback", "gh run rerun"}},
		{"wrong commit", failed, strings.Replace(first, commit, "wrong", 1), "", 1,
			[]string{"没有通过", "TestOnLinux"}, []string{"tests (hub 2/4)", "--job"}},
		{"partial jobs do not replace a failure", failed, again, first, 1,
			[]string{"没有通过", "TestOnLinux"}, []string{"检查通过了", "共 2 轮"}},
		{"browser did not start", failed, first, "", 1,
			[]string{"INFRA browser preflight failed", "GO_FAILED github.com/open-alex/alex/internal/hub TestStopped"}, []string{"(not run)"}},
		{"gone build", failed, first, "", 1,
			[]string{"缺少所需工件（Hub 测试程序）", "gh run rerun 7 重跑整次"}, []string{"--job", "--failed"}},
		{"another build", failed, first, "", 1,
			[]string{"gh run rerun --job 125"}, []string{"重跑整次"}},
		{"missing successful shard", failed, first, "", 1,
			[]string{"缺少所需工件（分片记录 events-0）", "gh run rerun 7 重跑整次"}, []string{"--job", "--failed"}},
		{"gone events", failed, first, "", 1,
			[]string{"缺少所需工件（分片记录 events-rest）", "gh run rerun 7 重跑整次"}, []string{"--job", "--failed"}},
		{"empty stream", failed, first, "", 1,
			[]string{"缺少所需工件（分片记录 events-0）", "gh run rerun 7 重跑整次"}, []string{"--job", "--failed"}},
		{"unrelated artifact", failed, first, "", 1,
			[]string{"gh run rerun --job 125"}, []string{"重跑整次"}},
		{"missing failed shard", failed, first, "", 1,
			[]string{"gh run rerun --job 125"}, []string{"重跑整次"}},
		{"build itself failed", failed, strings.Replace(first, "tests (hub 2/4)", "hub-build", 1), "", 1,
			[]string{"gh run rerun --job 125"}, []string{"重跑整次"}},
		{"only a possible expiry", failed, older, "", 1,
			[]string{"只保留 1 天", "gh run rerun --job 125"}, []string{"重跑整次"}},
		{"browser failed", failed, oneBrowser, "", 1,
			[]string{"未通过的分片  browser (1)", "gh run rerun --job 132"}, []string{"--job 130", "重跑整次"}},
		{"browser program gone", failed, oneBrowser, "", 1,
			[]string{"缺少所需工件（浏览器候选程序）", "gh run rerun --job 130"}, []string{"--job 132", "--failed", "重跑整次"}},
		{"browser proof gone", failed, onlyGate, "", 1,
			[]string{"浏览器回执 browser-proof-0", "gh run rerun --job 131"}, []string{"--job 130", "--failed", "重跑整次"}},
		{"two browser proofs gone", failed, onlyGate, "", 1,
			[]string{"browser-proof-0、browser-proof-1", "gh run rerun --job 130"}, []string{"--job 131", "--failed", "重跑整次"}},
		{"browser program failed", failed, strings.Replace(first, "tests (hub 2/4)", "program", 1), "", 1,
			[]string{"gh run rerun --job 125"}, []string{"缺少所需工件", "重跑整次"}},
		{"browser and Go", failed, strings.Replace(oneBrowser, gate, job+","+gate, 1), "", 1,
			[]string{"gh run rerun 7 重跑整次"}, []string{"--job", "--failed"}},
		{"invalid program ID", failed, strings.Replace(oneBrowser, "130", "false", 1), "", 1,
			[]string{"gh run rerun 7 重跑整次"}, []string{"--job", "--failed"}},
		{"other browser commit", failed, oneBrowser, "", 1,
			[]string{"gh run rerun --job 132"}, []string{"缺少所需工件", "重跑整次"}},
		{"other proof commit", failed, oneBrowser, "", 1,
			[]string{"gh run rerun --job 132"}, []string{"缺少所需工件", "重跑整次"}},
		{"older browser archive", failed, oneBrowser, "", 1,
			[]string{"gh run rerun --job 132"}, []string{"缺少所需工件", "重跑整次"}},
		{"extra proof", failed, onlyGate, "", 1,
			[]string{"gh run rerun 7 --failed"}, []string{"缺少所需工件", "--job", "重跑整次"}},
		{"possible browser expiry", failed, strings.ReplaceAll(oneBrowser, "2026-01-01", "2020-01-01"), "", 1,
			[]string{"浏览器候选程序", "只保留 1 天", "gh run rerun --job 132"}, []string{"缺少所需工件", "重跑整次"}},
		{"malformed list", "not-json", "", "", 2,
			[]string{"没看到 GitHub 上的检查结果"}, []string{"Traceback", "gh run rerun"}},
		{"wrong list type", "{}", "", "", 2,
			[]string{"没看到 GitHub 上的检查结果"}, []string{"Traceback", "gh run rerun"}},
		{"missing status", "[{}]", "", "", 2,
			[]string{"没看到 GitHub 上的检查结果"}, []string{"Traceback", "gh run rerun"}},
		{"no conclusion", strings.Replace(failed, "failure", "", 1), "", "", 2,
			[]string{"没看到 GitHub 上的检查结果"}, []string{"Traceback", "gh run rerun"}},
		{"list unavailable", "", again, first, 2,
			[]string{"没看到 GitHub 上的检查结果"}, []string{"检查通过了", "gh run rerun"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "scripts", "ci_result.py"), read(t, "../../scripts/ci_result.py"))
			write(t, filepath.Join(dir, "git"), "#!/bin/sh\necho "+commit+"\n")
			write(t, filepath.Join(dir, "gh"), `#!/bin/sh
echo "$*" >> calls
case "$*" in
  "run list "*"--workflow ci.yml "*"--event push "*"--commit `+commit+` "*) result="$RUN" ;;
  "api repos/{owner}/{repo}/check-runs/125/annotations") result="$NOTES" ;;
  "run view 7 --log-failed") printf '%s\n' "${FAIL_LOG:-tests (hub 2/4) --- FAIL: TestOnLinux (0.01s)}"; exit 0 ;;
  "run view 7 "*"--attempt 1 "*) result="$ORIGINAL" ;;
  "run view 7 --json "*) result="$VIEW" ;;
  *) echo "unexpected command" >> calls; exit 1 ;;
esac
test -n "$result" || exit 1
printf '%s\n' "$result"
`)
			out, code := bash(t, dir, "python3 scripts/ci_result.py", "PATH="+dir+":"+os.Getenv("PATH"),
				"RUN="+tc.run, "VIEW="+tc.view, "ORIGINAL="+tc.original, "FAIL_LOG="+logs[tc.name], "NOTES="+notes[tc.name])
			calls := read(t, dir, "calls")
			if code != tc.exit || strings.Contains(calls, "unexpected command") || strings.Contains(calls, "rerun") ||
				!strings.Contains(calls, "--branch main") || strings.Count(calls, "--log-failed") > 1 {
				t.Fatalf("exit %d, calls %s\n%s", code, calls, out)
			}
			for _, want := range tc.contains {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in %s", want, out)
				}
			}
			for _, no := range tc.absent {
				if strings.Contains(out, no) {
					t.Errorf("unexpected %q in %s", no, out)
				}
			}
			if tc.name == "passed on second attempt" {
				// The release path should not need permission to read the optional job details.
				write(t, filepath.Join(dir, "scripts", "release.py"), read(t, "../../scripts/release.py"))
				out, code = bash(t, dir, `: > calls
cd scripts && python3 -B -c 'import release; assert release.on_github(release.Path("."), "`+commit+`", "main")[0]'`,
					"PATH="+dir+":"+os.Getenv("PATH"), "RUN="+passed)
				calls = read(t, dir, "calls")
				if code != 0 || !strings.HasPrefix(calls, "run list ") || strings.Count(calls, "\n") != 1 {
					t.Fatalf("release requested more than the run verdict: %d %s %s", code, calls, out)
				}
			}
		})
	}
}

// A complete matrix can consume 20 minutes for its build, 45 for the
// browser or race job and another 5 for merge, before queue delays.
func TestCIResultWaitsForTheLongestChain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "ci_result.py"), read(t, "../../scripts/ci_result.py"))
	out, code := bash(t, dir, `python3 -B - <<'PY'
import ci_result as ci
import contextlib, io
class Clock:
    def __init__(self):
        self.now = 0
    def monotonic(self):
        return self.now
    def sleep(self, seconds):
        self.now += seconds
ci.time = Clock()
ci.latest = lambda _, branch: {"url":"example", "status":"completed" if ci.time.now >= 70 * 60 else "in_progress"}
heartbeat = io.StringIO()
with contextlib.redirect_stderr(heartbeat):
    assert ci.wait("commit")["status"] == "completed"
assert len(heartbeat.getvalue().splitlines()) == 14 and "65 分钟" in heartbeat.getvalue()
ci.latest = lambda _, branch: {"url":"example", "status":"in_progress"}
for options, seconds in [({}, 75 * 60), ({"finish":30}, 30)]:
    ci.time = Clock()
    try:
        ci.wait("commit", **options)
    except ci.Unknown as err:
        assert ci.time.now == seconds and "未取得最终结论" in str(err) and "example" in str(err)
    else:
        raise AssertionError("still running but reported a verdict")
PY`)
	if code != 0 {
		t.Fatal(out)
	}
}
