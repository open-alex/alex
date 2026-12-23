// Package checks holds the scripts that decide over a push and a release to
// their word: whatever goes wrong in between, they must not call it passed.
package checks

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/testprog"
)

func read(t *testing.T, path ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := testprog.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func script(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", name))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func bash(t *testing.T, dir, command string, env ...string) (string, int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "bash", "-c", command)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	out, _ := cmd.CombinedOutput()
	return string(out), cmd.ProcessState.ExitCode()
}

type receipt struct {
	Tests  int
	Failed []string
}

func receiptIn(t *testing.T, dir string) (got receipt) {
	t.Helper()
	if err := json.Unmarshal([]byte(read(t, dir, "gates.json")), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// A test that never comes to an end must not look like one that passed.
func TestGoTestsReportWhatDidNotEnd(t *testing.T) {
	const head = "package %s\n\nimport (\n\t\"os\"\n\t\"syscall\"\n\t\"testing\"\n)\n\nvar _, _ = os.Exit, syscall.Kill\n\n"
	for name, body := range map[string]string{
		"nothing wrong":     "func TestBad(t *testing.T) {}\n",
		"killed":            "func TestBad(t *testing.T) { _ = syscall.Kill(os.Getpid(), syscall.SIGKILL); select {} }\n",
		"exits as if done":  "func TestBad(t *testing.T) { os.Exit(0) }\n",
		"never starts them": "func TestBad(t *testing.T) {}\n\nfunc TestMain(m *testing.M) { os.Exit(0) }\n",
		"does not build":    "func TestBad(t *testing.T) { nothingOfThatName() }\n",
		"data race":         "func TestBad(t *testing.T) {\n\tn, done := 0, make(chan bool)\n\tgo func() { n++; close(done) }()\n\tn++\n\t<-done\n}\n",
	} {
		for _, pkg := range []string{"hub", "other"} {
			t.Run(name+"/"+pkg, func(t *testing.T) {
				t.Parallel()
				dir, out := t.TempDir(), t.TempDir()
				write(t, filepath.Join(dir, "go.mod"), "module example.test/m\n\ngo 1.24\n")
				for _, one := range []string{"hub", "other"} {
					write(t, filepath.Join(dir, "internal", one, "good_test.go"), "package "+one+"\n\nimport \"testing\"\n\nfunc TestGood(t *testing.T) {}\n")
				}
				write(t, filepath.Join(dir, "internal", pkg, "bad_test.go"), strings.Replace(head, "%s", pkg, 1)+body)
				said, code := bash(t, dir, `bash "$TESTS" | python3 "$GATES" "$OUT" --part; echo "${PIPESTATUS[*]}"`,
					"TESTS="+script(t, "ux/go-tests.sh"), "GATES="+script(t, "ux/gates.py"), "OUT="+out, "ALEX_HUB_PROCESSES=2")
				lines := strings.Fields(said[strings.LastIndex(strings.TrimSpace(said), "\n")+1:])
				got := receiptIn(t, out)
				if code != 0 || len(lines) != 2 || got.Tests != 3 {
					t.Fatalf("wrong fixture: %+v\n%s", got, said)
				}
				if name == "nothing wrong" {
					if lines[0] != "0" || lines[1] != "0" || len(got.Failed) != 0 {
						t.Fatalf("%v %+v\n%s", lines, got, said)
					}
					return
				}
				named := slices.Contains(got.Failed, "TestBad") || slices.Contains(got.Failed, "example.test/m/internal/"+pkg)
				if lines[0] == "0" || lines[1] == "0" || !named {
					t.Fatalf("the scripts ended with %v and say that these failed: %v\n%s", lines, got.Failed, said)
				}
			})
		}
	}
}

// Whatever comes in between the events, there is a receipt, and it says so.
func TestGatesReportWhatTheyCannotRead(t *testing.T) {
	for _, line := range []string{"go: no space left on device", `"Action"`, `{"Action":"listed"}`, "cut off \xe4\xb8"} {
		out := t.TempDir()
		write(t, filepath.Join(out, "in"), `{"Action":"listed","Package":"p","Test":"TestA"}`+"\n"+line+"\n"+`{"Action":"pass","Package":"p","Test":"TestA"}`+"\n")
		said, code := bash(t, out, `python3 "$GATES" "$OUT" --part <in`, "GATES="+script(t, "ux/gates.py"), "OUT="+out)
		if got := receiptIn(t, out); code == 0 || got.Tests != 1 || !slices.ContainsFunc(got.Failed, func(one string) bool { return strings.Contains(one, strings.ToValidUTF8(line, "")) }) {
			t.Errorf("%s: ended with %d, %+v\n%s", line, code, got, said)
		}
	}
}

// A release needs to know whether Linux passed, failed or never had a say.
func TestLinuxAlwaysLeavesAResult(t *testing.T) {
	// It stands in for the container program and runs what the container would.
	const container = `#!/bin/bash
case "$1 $2" in
"system status") exit "$NO_SERVICE" ;;
"image inspect") exit "$NO_IMAGE" ;;
esac
[ "$1" = run ] || exit 0
[ "$DIES" = 0 ] || exit 137
for one in "$@"; do
	case $one in *:/out) out=${one%:/out} ;; *:/src:ro) src=${one%:/src:ro} ;; esac
done
cd "$src" && sed "s#/out#$out#g" ci-linux.sh >run.sh && exec bash -o pipefail run.sh
`
	repo := t.TempDir()
	write(t, filepath.Join(repo, "tests/linux.sh"), read(t, "../linux.sh"))
	write(t, filepath.Join(repo, "tests/ux/go-tests.sh"), "echo '{}'\n")
	write(t, filepath.Join(repo, "tests/ux/gates.py"), "import os, sys\nopen(sys.argv[1] + '/gates.json', 'w').write('{}')\nsys.exit(int(os.environ['TESTS_FAIL']))\n")
	write(t, filepath.Join(repo, ".github/workflows/ci.yml"), "      - name: Check release binary and offline evaluation\n        run: |\n          test \"$BINARY_FAILS\" = 0\n\n  tests:\n")
	write(t, filepath.Join(repo, "go.mod"), "module example.test/m\n\ngo 1.24\n")
	if said, code := bash(t, repo, `git init -q && git add . && git -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false commit -qm one`); code != 0 {
		t.Fatal(said)
	}
	commit, _ := bash(t, repo, "git rev-parse HEAD")
	fake := t.TempDir()
	write(t, filepath.Join(fake, "container"), container)

	for _, tc := range []struct {
		name, with    string
		code          int
		result, words string
		tests, binary string
	}{
		{"passed", "", 0, "passed", "", "passed", "passed"},
		{"service is off", "NO_SERVICE=1", 3, "not_run", "容器服务没有开", "not_run", "not_run"},
		{"image is missing", "NO_IMAGE=1", 3, "not_run", "golang:bookworm", "not_run", "not_run"},
		{"a test fails", "TESTS_FAIL=1", 1, "failed", "Go 用例", "failed", "passed"},
		{"the program fails", "BINARY_FAILS=1", 1, "failed", "发布程序", "passed", "failed"},
		{"the container dies", "DIES=1", 137, "failed", "137", "not_run", "not_run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "linux")
			// What an earlier run left there says nothing about this one.
			write(t, filepath.Join(out, "result.json"), `{"result":"passed"}`)
			write(t, filepath.Join(out, "parts.json"), `{"tests":"passed","binary":"passed"}`)
			env := []string{"PATH=" + fake + ":" + os.Getenv("PATH"), "OUT=" + out, "ALEX_LINUX_CACHE=" + t.TempDir(), "NO_SERVICE=0", "NO_IMAGE=0", "TESTS_FAIL=0", "BINARY_FAILS=0", "DIES=0"}
			if tc.with != "" {
				env = append(env, tc.with)
			}
			said, code := bash(t, repo, `bash tests/linux.sh "$OUT"`, env...)
			var got struct{ Result, Reason, Commit, Tests, Binary string }
			if err := json.Unmarshal([]byte(read(t, out, "result.json")), &got); err != nil {
				t.Fatal(err)
			}
			if code != tc.code || got.Result != tc.result || !strings.Contains(got.Reason, tc.words) || (got.Reason == "") != (tc.result == "passed") || got.Tests != tc.tests || got.Binary != tc.binary || got.Commit != strings.TrimSpace(commit) {
				t.Errorf("ended with %d and left %+v\n%s", code, got, said)
			}
		})
	}
}

// The Linux half may be over before the regression is.
func TestRegressionCleansUpAfterAnEndedHalf(t *testing.T) {
	trap := regexp.MustCompile(`(?m)^trap .* EXIT$`).FindString(read(t, "../ux/run.sh"))
	if trap == "" {
		t.Fatal("run.sh cleans nothing up")
	}
	scratch := filepath.Join(t.TempDir(), "scratch")
	write(t, filepath.Join(scratch, "file"), "")
	said, code := bash(t, t.TempDir(), "set -euo pipefail\nscratch=$SCRATCH\nlinux=\n"+trap+"\ntrue &\nlinux=$!\nwait $linux\nexit 0", "SCRATCH="+scratch)
	if _, err := os.Stat(scratch); code != 0 || said != "" || !os.IsNotExist(err) {
		t.Fatalf("ended with %d, said %q, and what it made is still there: %v", code, said, err)
	}
}

// Nobody but GitHub itself may change what runs there from one day to the next,
// and the last word is a no if a part before it failed.
func TestWorkflowOnGitHub(t *testing.T) {
	flow := read(t, "../../.github/workflows/ci.yml")
	for _, use := range regexp.MustCompile(`uses: (\S+)`).FindAllStringSubmatch(flow, -1) {
		if !strings.HasPrefix(use[1], "actions/") && !regexp.MustCompile(`@[0-9a-f]{40}$`).MatchString(use[1]) {
			t.Errorf("%s can change under us", use[1])
		}
	}
	_, gates, found := strings.Cut(flow, "\n  gates:")
	if !found || !strings.Contains(gates, "\n    needs: tests\n") || !strings.Contains(gates, "\n    if: always()\n") {
		t.Fatalf("the last job is left out when a part failed:\n%s", gates)
	}
	if !strings.Contains(gates, `run: test "${{ needs.tests.result }}" = success`) {
		t.Errorf("a part that failed does not fail the last job:\n%s", gates)
	}
	upload, _, _ := strings.Cut(flow[strings.Index(flow, "actions/upload-artifact"):], "\n\n")
	if !strings.Contains(upload, "if: always()") {
		t.Errorf("a part that failed leaves nothing for the last job to read:\n%s", upload)
	}
}
