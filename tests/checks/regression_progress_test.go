package checks

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Producers do not close their logs until the terminal has shown all four
// lanes. A replay after wait, duplicate parent failures and test output
// containing private data must all be distinguishable.
func TestRegressionReportsBeforeEachLaneEnds(t *testing.T) {
	t.Setenv("ALEX_REGRESSION_DEFER_LINUX", "0")
	repo := t.TempDir()
	const barrier = `
for i in {1..200}; do
  if [[ -f "$READY" ]]; then echo case-payload-tail; exit 0; fi
  sleep 0.05
done
echo TOO_LATE
exit 9
`
	const goFailure = `
echo 'GO_FAILED fixture TestHere/case-payload child_test.go:7 cleanup_test.go:98' >&2
echo 'GO_FAILED fixture TestHere' >&2
echo 'GO_FAILED fixture ' >&2
echo '1 of 2 Go tests came to an end' >&2
` + barrier
	const browser = `#!/bin/bash
if [[ $1 == install ]]; then exit 0; fi
mkdir -p "$UX_RESULTS"
echo '{"scope":"full","tests":[{"id":"case-payload","file":"one.spec.js","line":8,"attempts":["failed"]}],"failed":[{}],"missing":[]}' >"$UX_RESULTS/flows.json"
echo '  ✘    8 [本机] › one.spec.js:8:3 › case-payload'
echo 'UX_FAILED one.spec.js:8 case-payload (failed)'
` + barrier
	const preflight = `
mkdir -p "$1"
echo '{"scope":"full","tests":[],"failed":[],"missing":["one.spec.js","two.spec.js"]}' >"$1/flows.json"
echo 'Error: INFRA browser preflight failed, UI regression incomplete: case-payload' >&2
echo '  > 80 | throw new Error("INFRA browser preflight failed, UI regression incomplete: case-payload")'
echo 'UX_MISSING one.spec.js'
echo 'UX_MISSING two.spec.js'
` + barrier
	for file, body := range map[string]string{
		"tests/ux/run.sh":           read(t, "../ux/run.sh"),
		"tests/ux/evidence.py":      read(t, "../ux/evidence.py"),
		"tests/ux/offline-vars.txt": read(t, "../ux/offline-vars.txt"),
		"tests/ux/build.sh":         "mkdir -p \"$1/bin\" \"$1/platform-releases\"; printf '#!/bin/bash\\nexit 0\\n' > \"$1/bin/alex\"; chmod +x \"$1/bin/alex\"; printf linux-package > \"$1/platform-releases/alex-linux-amd64\"\n",
		"tests/ux/go-tests.sh":      goFailure, "tests/linux.sh": goFailure,
		"tests/ux/gates.py": "import sys\nprint(sys.stdin.read())\n",
		"tests/ux/mbp.sh":   preflight, "fake/playwright": browser,
		"fake/npm":                "#!/bin/bash\nmkdir -p ux/node_modules/.bin; cp \"$TOOLS/playwright\" ux/node_modules/.bin/\n",
		"fake/golangci-lint":      "#!/bin/bash\nexit 0\n",
		"tests/ux/hub-costs.json": "{}", "tests/ux/go-names.py": "",
		"tests/ux/one.spec.js": "", "tests/ux/package.json": "",
		"docs/design/prototypes/managed.html": "", "internal/decide/cases.json": "",
	} {
		write(t, filepath.Join(repo, file), body)
	}

	fake, ready := filepath.Join(repo, "fake"), filepath.Join(repo, "ready")
	fakeBrowserResources(t, fake)
	cmd := exec.CommandContext(t.Context(), "bash", "tests/ux/run.sh", "mbp")
	cmd.Dir, cmd.Env = repo, append(os.Environ(), "TOOLS="+fake, "PATH="+fake+":"+os.Getenv("PATH"), "READY="+ready, "UX_RESULTS=", "ALEX_KEEP_TEST_BUILD=1", "ALEX_REGRESSION_BUSY_OK=1")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	var evidence string
	want := map[string]bool{
		"[go] GO_FAILED child_test.go:7": true, "[linux] GO_FAILED child_test.go:7": true,
		"[go] GO_MISSING 1 of 2 Go tests came to an end":    true,
		"[linux] GO_MISSING 1 of 2 Go tests came to an end": true,
		"[local] UX_FAILED one.spec.js:8":                   true,
		"[mbp] INFRA browser preflight failed mbp.log":      true,
		"[mbp] UX_MISSING mbp/flows.json":                   true,
	}
	lines := bufio.NewScanner(pipe)
	for lines.Scan() {
		line := lines.Text()
		log.WriteString(line + "\n")
		if path, ok := strings.CutPrefix(line, "回归证据 "); ok {
			evidence = path
		}
		delete(want, line)
		if len(want) == 0 && ready != "" {
			write(t, ready, "")
			ready = ""
		}
	}
	if err = cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 1 || lines.Err() != nil || ready != "" {
		t.Fatalf("status %v, scanner %v\n%s", err, lines.Err(), log.String())
	}
	said := log.String()
	for marker, n := range map[string]int{"case-payload": 0, "UX_MISSING": 1, "UX_FAILED": 1, "INFRA": 1, "GO_FAILED": 2, "GO_MISSING": 2} {
		if strings.Count(said, marker) != n {
			t.Fatalf("expected %d copies of %s:\n%s", n, marker, said)
		}
	}
	for _, name := range []string{"go", "linux", "local", "mbp"} {
		raw := read(t, evidence, name+".log")
		if !strings.Contains(raw, "case-payload-tail") || strings.Count(raw, "case-payload") < 2 {
			t.Errorf("truncated %s log: %q", name, raw)
		}
	}

	if got := read(t, evidence, "releases/alex-linux-amd64"); got != "linux-package" {
		t.Errorf("release package changed: %q", got)
	}

	// The command can exit successfully with a bad receipt and no list output.
	// A retry, an omitted attempt and a skipped test must all keep the gate red.
	write(t, filepath.Join(fake, "playwright"), `#!/bin/bash
if [[ $1 == install ]]; then exit 0; fi
mkdir -p "$UX_RESULTS"
echo '{"scope":"full","tests":[{"id":"a","attempts":'"${PROBE}"'}],"failed":[],"missing":[]}' >"$UX_RESULTS/flows.json"
`)
	for attempts, kind := range map[string]string{
		`["failed","passed"]`: "UX_FAILED", `["timedOut"]`: "UX_FAILED", `[]`: "UX_MISSING", `["skipped"]`: "UX_MISSING",
	} {
		said, code := bash(t, repo, "bash tests/ux/run.sh ui", "TOOLS="+fake, "PATH="+fake+":"+os.Getenv("PATH"), "PROBE="+attempts)
		if code != 1 || !strings.Contains(said, kind) || strings.Count(said, "UX_") != 1 {
			t.Errorf("attempts %s ended with %d\n%s", attempts, code, said)
		}
	}

	// Deferring Linux must still produce its receipt after both Macs and Go.
	phases := filepath.Join(repo, "phases")
	if err := os.Mkdir(phases, 0o700); err != nil {
		t.Fatal(err)
	}
	const receipt = `echo '{"scope":"full","tests":[{"id":"a","attempts":["passed"]}],"failed":[],"missing":[]}'`
	write(t, filepath.Join(fake, "playwright"), `#!/bin/bash
if [[ $1 == install ]]; then exit 0; fi
mkdir -p "$UX_RESULTS"
`+receipt+` >"$UX_RESULTS/flows.json"
touch "$PHASES/local"
`)
	write(t, filepath.Join(repo, "tests/ux/mbp.sh"), `mkdir -p "$1"
`+receipt+` >"$1/flows.json"
touch "$PHASES/mbp"
`)
	write(t, filepath.Join(repo, "tests/ux/go-tests.sh"), `
test -z "${ALEX_REGRESSION_DEFER_LINUX+x}" || exit 1
touch "$PHASES/go"
`)
	write(t, filepath.Join(repo, "tests/linux.sh"), `set -eu
for lane in local mbp go; do test -f "$PHASES/$lane"; done
mkdir -p "$1"
printf '{"result":"passed"}' > "$1/result.json"
`)
	out, code := bash(t, repo, "bash tests/ux/run.sh mbp", "TOOLS="+fake, "PATH="+fake+":"+os.Getenv("PATH"),
		"PHASES="+phases, "ALEX_REGRESSION_DEFER_LINUX=1")
	if code != 0 || !strings.Contains(out, "Linux 通过") {
		t.Fatalf("deferred Linux exited %d:\n%s", code, out)
	}
}

// It says why it does not begin, and leaves no evidence of a run that never was.
func TestRegressionWaitsForAQuietMachine(t *testing.T) {
	t.Parallel()
	repo, fake := t.TempDir(), t.TempDir()
	write(t, filepath.Join(repo, "tests/ux/run.sh"), read(t, "../ux/run.sh"))
	fakeBrowserResources(t, fake)
	write(t, filepath.Join(fake, "uptime"), "#!/bin/bash\necho \"$SAID\"\n")
	write(t, filepath.Join(fake, "pgrep"), "#!/bin/bash\nexit \"$RELEASING\"\n")
	const mac, linux = " 1:50  up 3 days, 4 users, load averages: %s 6.51 8.13", " 01:50:00 up 3 days,  4 users,  load average: %s, 6.51, 8.13"
	for _, tc := range []struct{ name, said, load, releasing, with, mode, want string }{
		{"busy mac", mac, "9.20", "1", "", "all", "负载 9.20"},
		{"busy linux", linux, "9.20", "1", "", "ui", "负载 9.20"},
		{"release", mac, "0.10", "0", "", "mbp", "发布检查正在跑"},
		{"quiet", mac, "8.90", "1", "", "all", ""},
		{"told to", mac, "90.0", "0", "ALEX_REGRESSION_BUSY_OK=1", "all", ""},
		{"CI", linux, "90.0", "0", "CI=true", "all", ""},
		{"small", mac, "90.0", "0", "", "feishu", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := []string{"PATH=" + fake + ":" + os.Getenv("PATH"), "PROBE_CPUS=18", "SAID=" + fmt.Sprintf(tc.said, tc.load), "RELEASING=" + tc.releasing, "CI=", "ALEX_REGRESSION_BUSY_OK=", tc.with}
			said, code := bash(t, repo, "bash tests/ux/run.sh "+tc.mode, env...)
			_, err := os.Stat(filepath.Join(repo, ".alex-test"))
			if held := code == 75; held != (tc.want != "") || held && (!strings.Contains(said, tc.want) || err == nil) {
				t.Fatalf("%d %v\n%s", code, err, said)
			}
			_ = os.RemoveAll(filepath.Join(repo, ".alex-test"))
		})
	}
}
