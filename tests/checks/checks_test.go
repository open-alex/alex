// Package checks holds the scripts that decide over a push and a release to
// their word: whatever goes wrong in between, they must not call it passed.
package checks

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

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
	// These runs are fakes, so the load of the machine is not theirs to mind.
	cmd.Dir, cmd.Env = dir, append(append(os.Environ(), "ALEX_REGRESSION_BUSY_OK=1"), env...)
	out, _ := cmd.CombinedOutput()
	return string(out), cmd.ProcessState.ExitCode()
}

type receipt struct {
	Tests   int
	Failed  []string
	Skipped []string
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

// A full local run has more batches than workers. A failed batch must not
// cancel the remaining names, or prevent its failure reaching the gate.
func TestHubBatchesFinishAfterFailure(t *testing.T) {
	t.Parallel()
	dir, out := t.TempDir(), t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.test/m\n\ngo 1.24\n")
	var src strings.Builder
	src.WriteString("package hub\nimport \"testing\"\nfunc TestBatch0(t *testing.T){ t.Fail() }\n")
	for i := 1; i < 12; i++ {
		src.WriteString("func TestBatch" + strconv.Itoa(i) + "(t *testing.T){}\n")
	}
	write(t, filepath.Join(dir, "internal/hub/a_test.go"), src.String())
	log, code := bash(t, dir, `bash "$TESTS" hub | python3 "$GATES" "$OUT" --part; test "${PIPESTATUS[*]}" = "1 1"`,
		"TESTS="+script(t, "ux/go-tests.sh"), "GATES="+script(t, "ux/gates.py"), "OUT="+out, "ALEX_HUB_PROCESSES=2")
	got := receiptIn(t, out)
	if code != 0 || got.Tests != 12 || !slices.Contains(got.Failed, "TestBatch0") {
		t.Fatalf("batch failure not reported: %+v\n%s", got, log)
	}
	var batches, tests int
	for _, line := range strings.Split(strings.TrimSpace(read(t, out, "go-events.jsonl")), "\n") {
		var event struct{ Action, Test string }
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.Action == "pass" || event.Action == "fail" {
			if event.Test == "" {
				batches++
			} else if event.Action == "pass" {
				tests++
			}
		}
	}
	if batches <= 2 || batches > 8 || tests != 11 {
		t.Fatalf("got %d batches on two workers, %d tests passed\n%s", batches, tests, log)
	}
}

// What is dealt out over several machines is run by one of them, and by no other.
func TestGoTestsAreDealtOutOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.test/m\n\ngo 1.24\n")
	write(t, filepath.Join(dir, "internal/hub/a_test.go"), "package hub\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\nfunc TestB(t *testing.T) { t.Fail() }\nfunc TestC(t *testing.T) {}\nfunc TestD(t *testing.T) {}\nfunc TestE(t *testing.T) {}\nfunc TestG(t *testing.T) {}\nfunc TestH(t *testing.T) {}\n")
	write(t, filepath.Join(dir, "internal/other/a_test.go"), "package other\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {}\n")
	flow := read(t, "../../.github/workflows/ci.yml")
	parts := regexp.MustCompile(`part: \[(.+)\]`).FindStringSubmatch(flow)
	if parts == nil {
		t.Fatal("the workflow deals out nothing")
	}
	// Same artifact for each Hub share, just like the hosted run. The rest
	// lane is independent of the Hub build and starts immediately.
	artifact := t.TempDir()
	env := []string{"TESTS=" + script(t, "ux/go-tests.sh"), "GATES=" + script(t, "ux/gates.py"),
		"NAMES=" + script(t, "ux/go-names.py"), "HUB_BUILD=" + artifact, "ALEX_HUB_PROCESSES=2"}
	if said, code := bash(t, dir, `set -e
git init -q .
git -c user.name=fixture -c user.email=fixture@example.invalid -c commit.gpgsign=false commit --allow-empty -qm init
go test -race -c -o "$HUB_BUILD/hub.test" ./internal/hub
python3 "$NAMES" seal "$HUB_BUILD"`, env...); code != 0 {
		t.Fatalf("shared Hub build: %s", said)
	}
	ran := map[string]int{}
	for part := range strings.SplitSeq(parts[1]+", rest", ", ") {
		out := t.TempDir()
		said, code := bash(t, dir, `set -o pipefail
if [[ "$PART" == rest ]]; then bash "$TESTS" rest; else bash "$TESTS" $PART "$HUB_BUILD"; fi | python3 "$GATES" "$OUT" --part`,
			append(env, "OUT="+out, "PART="+part)...)
		events, bad := read(t, out, "go-events.jsonl"), false
		for _, one := range regexp.MustCompile(`"Action": ?"(?:pass|fail)".*"Test": ?"(Test[A-H])"`).FindAllStringSubmatch(events, -1) {
			ran[one[1]]++
			bad = bad || one[1] == "TestB"
		}
		if failed := receiptIn(t, out).Failed; (code != 0) != bad || slices.Contains(failed, "TestB") != bad || !bad && len(failed) > 0 {
			t.Errorf("%s failed with %v\n%s", part, failed, said)
		}
	}
	for _, corruption := range []string{
		`git -c user.name=fixture -c user.email=fixture@example.invalid -c commit.gpgsign=false commit --allow-empty -qm later`,
		`python3 "$NAMES" seal "$HUB_BUILD"; printf '{}' >"$HUB_BUILD/build.json"`,
		`python3 "$NAMES" seal "$HUB_BUILD"; printf X >>"$HUB_BUILD/hub.test"`,
	} {
		said, code := bash(t, dir, "set -e\n"+corruption+`
bash "$TESTS" hub 1/4 "$HUB_BUILD"`, env...)
		if code == 0 || !strings.Contains(said, "mismatch") {
			t.Errorf("accepted different revision or binary: %s", said)
		}
	}
	for _, name := range []string{"TestA", "TestB", "TestC", "TestD", "TestE", "TestF", "TestG", "TestH"} {
		if ran[name] != 1 {
			t.Errorf("%s ran %d times", name, ran[name])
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

// Each part leaves the tests of the others alone. Together they have to have run
// every test there is.
func TestGatesReportWhatNobodyRan(t *testing.T) {
	out := t.TempDir()
	write(t, filepath.Join(out, "in"), `{"Action":"listed","Package":"p","Test":"TestA"}`+"\n"+`{"Action":"listed","Package":"p","Test":"TestB"}`+"\n"+`{"Action":"pass","Package":"p","Test":"TestA"}`+"\n")
	for part, want := range map[string][]string{" --part": {}, "": {"TestB was not run"}} {
		said, code := bash(t, out, `python3 "$GATES" "$OUT"`+part+` <in`, "GATES="+script(t, "ux/gates.py"), "OUT="+out)
		if got := receiptIn(t, out); !slices.Equal(got.Failed, want) || (code == 0) != (part != "") {
			t.Errorf("gates.py%s ended with %d, %+v\n%s", part, code, got, said)
		}
	}
}

func TestGatesRejectRepeatedResults(t *testing.T) {
	out := t.TempDir()
	write(t, filepath.Join(out, "in"), `{"Action":"listed","Package":"p","Test":"TestA"}
{"Action":"pass","Package":"p","Test":"TestA"}
{"Action":"pass","Package":"p","Test":"TestA"}
`)
	said, code := bash(t, out, `python3 "$GATES" "$OUT" --part <in`, "GATES="+script(t, "ux/gates.py"), "OUT="+out)
	if code == 0 || !slices.Contains(receiptIn(t, out).Failed, "p.TestA ended more than once") {
		t.Fatalf("repeated test accepted: %s", said)
	}
}

// A test that skips is one that nobody ran, unless it needs a real model, or a system
// that this is not.
func TestGatesReportWhatWasSkipped(t *testing.T) {
	other := "linux"
	if runtime.GOOS == other {
		other = "darwin"
	}
	for _, c := range []struct {
		test, says string
		fine       bool
	}{
		{"TestLiveSomethingNew", "needs a real model", true},
		{"TestLives/on", "needs a real model", true},
		{"TestAskOnceLive", "needs a real executor", true},
		{"TestAliveAndWell", "needs a real executor", false},
		{"TestA", "needs a small disk", false},
		{"TestA/two", "only on " + other + ": needs a small disk", true},
		{"TestA/two", "only on " + runtime.GOOS + ": needs a small disk", false},
	} {
		out := t.TempDir()
		name, _, _ := strings.Cut(c.test, "/")
		var parent string
		if c.test != name {
			parent = `{"Action":"pass","Package":"p","Test":"` + name + `"}` + "\n"
		}
		write(t, filepath.Join(out, "in"), `{"Action":"listed","Package":"p","Test":"`+name+`"}`+"\n"+
			`{"Action":"output","Package":"p","Test":"`+c.test+`","Output":"    a_test.go:7: `+c.says+`\n"}`+"\n"+
			`{"Action":"skip","Package":"p","Test":"`+c.test+`"}`+"\n"+parent)
		said, code := bash(t, out, `python3 "$GATES" "$OUT" --part <in`, "GATES="+script(t, "ux/gates.py"), "OUT="+out)
		if got := receiptIn(t, out); (code == 0) != c.fine || !slices.Equal(got.Skipped, []string{c.test}) {
			t.Errorf("%s (%s): ended with %d, %+v\n%s", c.test, c.says, code, got, said)
		}
	}
}

// commitAll puts everything in dir into a new repository and says which commit it is.
func commitAll(t *testing.T, dir string) string {
	t.Helper()
	if said, code := bash(t, dir, `git init -q && git add . && git -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false commit -qm one`); code != 0 {
		t.Fatal(said)
	}
	commit, _ := bash(t, dir, "git rev-parse HEAD")
	return strings.TrimSpace(commit)
}

// linuxHere is a repository with tests/linux.sh, and what the script needs around
// it. A stand-in for the container program runs what the container would.
func linuxHere(t *testing.T) (repo, commit string, env []string) {
	t.Helper()
	const container = `#!/bin/bash
case "$1 $2" in
"system status") exit "$NO_SERVICE" ;;
"image inspect") exit "$NO_IMAGE" ;;
esac
if [ "$1" = kill ]; then
	kill "$(cat "$BOXES/$2")" && rm "$BOXES/$2"
	exit
fi
[ "$1 $2 $3" = "run --rm --name" ] || exit 0
[ "$RUN_EXIT" = 0 ] || exit "$RUN_EXIT"
[ "$HANGS" = 0 ] || { echo $$ >"$BOXES/new" && mv "$BOXES/new" "$BOXES/$4" && exec sleep 100; }
for one in "$@"; do
	[[ $one == bash ]] && break
	case $prev in
	-c) export BOX_CPUS="$one" ;;
	-e) case "$one" in ALEX_LINUX_CPUS=*) export "$one" ;; esac ;;
	esac
	prev=$one
	case $one in *:/out) out=${one%:/out} ;; *:/src:ro) src=${one%:/src:ro} ;; esac
done
cd "$src" && sed "s#/out#$out#g" ci-linux.sh >run.sh && exec bash -o pipefail run.sh
`
	repo = t.TempDir()
	write(t, filepath.Join(repo, "tests/linux.sh"), read(t, "../linux.sh"))
	write(t, filepath.Join(repo, "tests/ux/go-tests.sh"), "echo '{}'\n")
	write(t, filepath.Join(repo, "tests/ux/gates.py"), "import os, sys\nsys.stdin.read()\nopen(sys.argv[1] + '/gates.json', 'w').write('{}')\nsys.exit(int(os.environ['TESTS_FAIL']))\n")
	write(t, filepath.Join(repo, ".github/workflows/ci.yml"), "      - name: Check release binary and offline evaluation\n        run: |\n          test \"$BINARY_FAILS\" = 0\n\n  tests:\n")
	write(t, filepath.Join(repo, "go.mod"), "module example.test/m\n\ngo 1.24\n")
	fake := t.TempDir()
	write(t, filepath.Join(fake, "container"), container)
	return repo, commitAll(t, repo), append(os.Environ(), "PATH="+fake+":"+os.Getenv("PATH"), "ALEX_LINUX_CACHE="+t.TempDir(), "BOXES="+t.TempDir(),
		"NO_SERVICE=0", "NO_IMAGE=0", "TESTS_FAIL=0", "BINARY_FAILS=0", "RUN_EXIT=0", "HANGS=0")
}

type linuxResult struct{ Result, Reason, Commit, Tests, Binary string }

func linuxResultIn(t *testing.T, dir string) (got linuxResult) {
	t.Helper()
	if err := json.Unmarshal([]byte(read(t, dir, "result.json")), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// A release needs to know whether Linux passed, failed or never had a say.
func TestLinuxAlwaysLeavesAResult(t *testing.T) {
	t.Parallel()
	// Keep the image in step with the hosted runner's go-version-file.
	version := regexp.MustCompile(`(?m)^go ([0-9]+[.][0-9]+[.][0-9]+)$`).FindStringSubmatch(read(t, "../../go.mod"))
	if version == nil {
		t.Fatal("missing Go patch version in go.mod")
	}
	image := "golang:" + version[1] + "-trixie"
	repo, commit, env := linuxHere(t)
	for _, tc := range []struct {
		name, with    string
		code          int
		result, words string
		tests, binary string
	}{
		{"passed", "", 0, "passed", "", "passed", "passed"},
		{"service is off", "NO_SERVICE=1", 3, "not_run", "容器服务没有开", "not_run", "not_run"},
		{"image is missing", "NO_IMAGE=1", 3, "not_run", image, "not_run", "not_run"},
		{"a test fails", "TESTS_FAIL=1", 1, "failed", "Go 用例", "failed", "passed"},
		{"the program fails", "BINARY_FAILS=1", 1, "failed", "发布程序", "passed", "failed"},
		{"the container dies", "RUN_EXIT=137", 137, "failed", "137", "not_run", "not_run"},
		{"container exits with reserved code", "RUN_EXIT=3", 1, "failed", "退出码 3", "not_run", "not_run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "linux")
			// What an earlier run left there says nothing about this one.
			write(t, filepath.Join(out, "result.json"), `{"result":"passed"}`)
			write(t, filepath.Join(out, "parts.json"), `{"tests":"passed","binary":"passed"}`)
			said, code := bash(t, repo, `bash tests/linux.sh "$OUT"`, append(slices.Clone(env), "OUT="+out, tc.with)...)
			got := linuxResultIn(t, out)
			if code != tc.code || got.Result != tc.result || !strings.Contains(got.Reason, tc.words) || (got.Reason == "") != (tc.result == "passed") || got.Tests != tc.tests || got.Binary != tc.binary || got.Commit != commit {
				t.Errorf("ended with %d and left %+v\n%s", code, got, said)
			}
		})
	}

	// What it ran then is not what the commit holds, so it does not speak for the commit.
	t.Run("with a file that is not committed", func(t *testing.T) {
		out := t.TempDir()
		write(t, filepath.Join(repo, "new.txt"), "")
		said, code := bash(t, repo, `bash tests/linux.sh "$OUT"`, append(slices.Clone(env), "OUT="+out)...)
		if got := linuxResultIn(t, out); code != 0 || got.Result != "passed" || got.Commit != commit+"-dirty" {
			t.Errorf("ended with %d and left %+v\n%s", code, got, said)
		}
	})
}

// Check the budget the container actually receives and the two commands run
// inside it. Its getconf may count a processor outside the CPU quota.
func TestLinuxWorkerBudget(t *testing.T) {
	t.Parallel()
	repo, _, env := linuxHere(t)
	bin := t.TempDir()
	write(t, filepath.Join(bin, "getconf"), `#!/bin/bash
[[ "$1" == _NPROCESSORS_ONLN && "$HOST_CPUS" != unavailable ]] || exit 1
echo "$HOST_CPUS"
`)
	write(t, filepath.Join(repo, "tests/ux/go-tests.sh"), `echo "$BOX_CPUS $ALEX_HUB_PROCESSES $GOMAXPROCS" > "$BUDGET"
echo '{}'
`)
	ci := filepath.Join(repo, ".github/workflows/ci.yml")
	write(t, ci, strings.Replace(read(t, ci), `test "$BINARY_FAILS" = 0`, `echo "$GOMAXPROCS $ALEX_HUB_PROCESSES" >> "$BUDGET"`, 1))
	for _, tc := range []struct{ host, want string }{
		{"18", "6 5 5"}, {"96", "6 5 5"}, {"15", "5 4 5"}, {"12", "4 3 4"},
		{"8", "3 3 3"}, {"4", "2 3 2"}, {"1", "2 3 2"}, {"unexpected", "2 3 2"}, {"unavailable", "2 3 2"},
	} {
		t.Run(tc.host, func(t *testing.T) {
			out := t.TempDir()
			record := filepath.Join(out, "budget")
			said, code := bash(t, repo, `PATH="$PROBE:$PATH" bash tests/linux.sh "$OUT"`, append(slices.Clone(env), "OUT="+out, "PROBE="+bin, "BUDGET="+record,
				"HOST_CPUS="+tc.host, "GOMAXPROCS=7", "ALEX_HUB_PROCESSES=9")...)
			if code != 0 || linuxResultIn(t, out).Result != "passed" {
				t.Fatal(code, said)
			}
			if got := strings.TrimSpace(read(t, record)); got != tc.want+"\n7 9" {
				t.Errorf("got %q, want %q for the tests and the original environment for the build", got, tc.want)
			}
		})
	}
}

// The container would otherwise keep its allocated processors and 8 GB.
func TestLinuxEndsItsContainer(t *testing.T) {
	repo, _, env := linuxHere(t)
	out, boxes := t.TempDir(), t.TempDir()
	cmd := exec.CommandContext(t.Context(), "bash", "tests/linux.sh", out)
	cmd.Dir, cmd.Env = repo, append(env, "HANGS=1", "BOXES="+boxes)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	box := filepath.Join(boxes, "alex-linux-"+strconv.Itoa(cmd.Process.Pid))
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(box); err == nil {
			break
		} else if time.Since(start) > 20*time.Second {
			t.Fatal("the container never started")
		}
	}
	pid, err := strconv.Atoi(strings.TrimSpace(read(t, box)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if _, err := os.Stat(box); !os.IsNotExist(err) {
		t.Error("its container is still running")
	}
	if got := linuxResultIn(t, out); cmd.ProcessState.ExitCode() != 143 || got.Result != "failed" || got.Reason == "" {
		t.Errorf("ended with %d and left %+v", cmd.ProcessState.ExitCode(), got)
	}
}

// The launcher's resource probes must see the fixture, never the CI host.
func fakeBrowserResources(t *testing.T, bin string) {
	t.Helper()
	write(t, filepath.Join(bin, "getconf"), `#!/bin/bash
[[ "$*" == _NPROCESSORS_ONLN && "$PROBE_CPUS" != unavailable ]] || exit 1
echo "$PROBE_CPUS"
`)
	write(t, filepath.Join(bin, "sysctl"), `#!/bin/bash
[[ "$*" == "-n hw.memsize" && "$PROBE_RAM" != unavailable ]] || exit 1
echo "$PROBE_RAM"
`)
}

// Its parts run side by side. Whichever of them fails, the regression has failed.
func TestRegressionFailsWithAnyOfItsParts(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	write(t, filepath.Join(repo, "tests/ux/run.sh"), read(t, "../ux/run.sh"))
	for name, body := range map[string]string{
		"tests/ux/evidence.py":      read(t, "../ux/evidence.py"),
		"tests/ux/offline-vars.txt": read(t, "../ux/offline-vars.txt"),
		"tests/linux.sh":            "if [[ $LINUX == 3 ]]; then mkdir -p \"$1\"; echo '{\"result\":\"not_run\"}' >\"$1/result.json\"; fi\nexit $LINUX\n",
		"tests/ux/build.sh":         "mkdir -p \"$1/bin\"\nprintf '#!/bin/bash\\nexit $EVAL\\n' >\"$1/bin/alex\"\nchmod +x \"$1/bin/alex\"\n",
		"tests/ux/go-tests.sh":      "exit $GO\n",
		"tests/ux/gates.py":         "import os, sys\nsys.exit(int(os.environ['GATES']))\n",
		"tests/ux/hub-costs.json":   "{}", "tests/ux/go-names.py": "", "tests/ux/mbp.sh": "", "tests/ux/one.spec.js": "", "tests/ux/package.json": "",
		"docs/design/prototypes/managed.html": "", "internal/decide/cases.json": "",
	} {
		write(t, filepath.Join(repo, name), body)
	}
	fake := t.TempDir()
	fakeBrowserResources(t, fake)
	write(t, filepath.Join(fake, "golangci-lint"), "#!/bin/bash\nexit $LINT\n")
	write(t, filepath.Join(fake, "npm"), `#!/bin/bash
mkdir -p ux/node_modules/.bin
cat >ux/node_modules/.bin/playwright <<'CMD'
#!/bin/bash
[[ "$1" == test ]] || exit 0
[[ "$*" == *"--workers=33%"* ]] || exit 8
if [[ -n "${EDIT_DURING_RUN:-}" ]]; then
  printf '%16384s\nexit 17\n' ' ' > "$EDIT_DURING_RUN"
fi
for key in $PROBE_KEYS; do
  [[ -z "${!key-}" ]] || exit 7
done
[[ "$RECEIPT" != absent ]] || exit 0
mkdir -p "$UX_RESULTS"
printf '{"scope":"%s","tests":[{"id":"first","attempts":["passed"]},{"id":"second","attempts":["passed"]}],"missing":[],"failed":[],"known":[]}\n' "${RECEIPT:-full}" > "$UX_RESULTS/flows.json"
exit "$BROWSER"
CMD
chmod +x ux/node_modules/.bin/playwright
`)
	write(t, filepath.Join(fake, "go"), `#!/bin/bash
[[ "$ALEX_LIVE_CLI" == 1 && "$*" == *TestScenariosLive* ]] || exit 5
touch "$EXPLICIT"
`)
	t.Run("isolate and allow explicit live only", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "live")
		env := append(offlineProbe(t, fake), "LINUX=0", "GO=0", "GATES=0", "LINT=0", "EVAL=0", "BROWSER=0", "EXPLICIT="+marker)
		for _, mode := range []string{"ui", "all", "live"} {
			said, code := bash(t, repo, "bash tests/ux/run.sh "+mode, env...)
			if _, e := os.Stat(marker); code != 0 || (e == nil) != (mode == "live") {
				t.Fatalf("%s: %d, marker %v\n%s", mode, code, e, said)
			}
		}
	})
	for with, want := range map[string]int{
		"": 0, "LINUX=1": 1, "LINUX=137": 1, "GO=1": 1, "GATES=1": 1, "LINT=1": 1, "EVAL=1": 1, "BROWSER=1": 1, "RECEIPT=absent": 1, "RECEIPT=selected": 1,
		"LINUX=3": 0, // this computer cannot; GitHub says it after the push
	} {
		t.Run(with, func(t *testing.T) {
			said, code := bash(t, repo, "bash tests/ux/run.sh", "PATH="+fake+":"+os.Getenv("PATH"), "LINUX=0", "GO=0", "GATES=0", "LINT=0", "EVAL=0", "BROWSER=0", with)
			if code != want {
				t.Errorf("ended with %d, want %d\n%s", code, want, said)
			}
		})
	}

	t.Run("the launcher changes while the browser is open", func(t *testing.T) {
		// Edit a disposable second copy. The running shell must still finish
		// its own receipt checks, never execute the replacement.
		path := filepath.Join(repo, "tests/ux/launcher.sh")
		write(t, path, read(t, "../ux/run.sh"))
		said, code := bash(t, repo, "bash tests/ux/launcher.sh", "PATH="+fake+":"+os.Getenv("PATH"),
			"LINUX=0", "GO=0", "GATES=0", "LINT=0", "EVAL=0", "BROWSER=0", "EDIT_DURING_RUN="+path)
		if code != 0 || strings.Count(said, "回归证据 ") != 2 || !strings.HasSuffix(read(t, path), "exit 17\n") {
			t.Fatalf("lost the running script: %d\n%s", code, said)
		}
	})

	// Both machines use the installed snapshot. Have each wait for the other
	// to start. Serial runs cannot pass, nor can a dropped background failure.
	write(t, filepath.Join(repo, "tests/linux.sh"), `
mkdir -p "$1"
case "$LINUX" in
  3) echo '{"result":"not_run"}' > "$1/result.json"; exit 3 ;;
  done) echo '{"result":"passed"}' > "$1/result.json"; exit 0 ;;
esac
for i in {1..100}; do
  [[ -e "$1/../local.log" ]] && exit "$LINUX"
  sleep 0.05
done
exit 9
`)
	write(t, filepath.Join(repo, "tests/ux/mbp.sh"), `
test -x ux/node_modules/.bin/playwright || exit 5
touch remote-started
mkdir -p "$1"
if [[ "$REMOTE_RECEIPT" != absent ]];then
  printf '{"scope":"%s","tests":[{"id":"second","attempts":["passed"]},{"id":"%s","attempts":["passed"]}],"missing":[],"failed":[],"known":[]}\n' "${REMOTE_RECEIPT:-full}" "${REMOTE_ID-first}" > "$1/flows.json"
fi
for i in {1..60}; do
  [[ -e local-started ]] && exit "$MBP"
  sleep 0.05
done
exit 6
`)
	write(t, filepath.Join(fake, "npm"), `#!/bin/bash
if [[ "$LINUX" == 3 || "$LINUX" == done ]]; then
  for i in {1..60}; do
    [[ -s "$ALEX_MOTION_EVIDENCE/../linux/result.json" ]] && break
    sleep 0.05
  done
fi
mkdir -p ux/node_modules/.bin
cat >ux/node_modules/.bin/playwright <<'CMD'
#!/bin/bash
[[ "$1" == test ]] || exit 0
touch ../local-started
want=${WANT_WORKERS:-25%}
if [[ "$LINUX" == 3 ]]; then want=33%; fi
[[ " $* " == *" --workers=$want "* ]] || exit 8
mkdir -p "$UX_RESULTS"
echo '{"scope":"full","tests":[{"id":"first","attempts":["passed"]},{"id":"second","attempts":["passed"]}],"missing":[],"failed":[],"known":[]}' > "$UX_RESULTS/flows.json"
for i in {1..60}; do
  [[ -e ../remote-started ]] && exit "$BROWSER"
  sleep 0.05
done
exit 6
CMD
chmod +x ux/node_modules/.bin/playwright
`)
	dual := []string{"PATH=" + fake + ":" + os.Getenv("PATH"), "LINUX=0", "GO=0", "GATES=0", "LINT=0", "EVAL=0", "BROWSER=0", "MBP=0",
		"PROBE_CPUS=8", "PROBE_RAM=34359738368", "WANT_WORKERS=25%", "ALEX_UX_LOW_LOAD=0"}
	for _, part := range []string{"", "LINUX=3", "MBP=1", "BROWSER=1", "REMOTE_RECEIPT=absent", "REMOTE_RECEIPT=selected", "REMOTE_ID=unrelated", "REMOTE_ID=second", "REMOTE_ID="} {
		t.Run("dual/"+part, func(t *testing.T) {
			said, code := bash(t, repo, "bash tests/ux/run.sh mbp", append(slices.Clone(dual), part)...)
			if (code == 0) != (part == "" || part == "LINUX=3") {
				t.Errorf("dual: %s ended with %d\n%s", part, code, said)
			}
		})
	}
	for _, tc := range []struct{ cpus, ram, linux, low, want, reason string }{
		{"18", "34359738368", "0", "0", "5", "至少 18 核"},
		{"32", "68719476736", "0", "0", "5", "至少 18 核"},
		{"18", "68719476736", "0", "1", "4", "手动减载"},
		{"17", "68719476736", "0", "0", "25%", "少于 18"},
		{"6", "68719476736", "0", "1", "25%", "少于 18"},
		{"18", "34359738367", "0", "0", "4", "内存不足"},
		{"18", "unavailable", "0", "0", "4", "无法核实"},
		{"18", "64 GiB", "0", "0", "4", "无法核实"},
		{"unavailable", "68719476736", "0", "0", "25%", "未能核实"},
		{"18+1", "68719476736", "0", "0", "25%", "未能核实"},
		{"18", "68719476736", "done", "0", "25%", "未确认"},
		{"18", "68719476736", "3", "0", "33%", "Linux 未运行"},
	} {
		t.Run("workers/"+tc.cpus+"/"+tc.ram+"/"+tc.linux, func(t *testing.T) {
			env := append(slices.Clone(dual), "PROBE_CPUS="+tc.cpus, "PROBE_RAM="+tc.ram, "LINUX="+tc.linux, "ALEX_UX_LOW_LOAD="+tc.low, "WANT_WORKERS="+tc.want)
			said, code := bash(t, repo, "bash tests/ux/run.sh mbp", env...)
			if code != 0 || !strings.Contains(said, "--workers="+tc.want+"，") || !strings.Contains(said, tc.reason) {
				t.Fatalf("worker budget %+v: %d\n%s", tc, code, said)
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
	if !strings.Contains(flow, "github.event.pull_request.number || github.run_id") || !strings.Contains(flow, "cancel-in-progress: ${{ github.event_name == 'pull_request' }}") {
		t.Error("superseded PR checks must not compete with new ones or cancel checks of a main commit")
	}
	if !strings.Contains(flow, "  push:\n    branches: [main-next]\n") {
		t.Error("what becomes main has to be checked before, on main-next")
	}
	for _, use := range regexp.MustCompile(`uses: (\S+)`).FindAllStringSubmatch(flow, -1) {
		if !strings.HasPrefix(use[1], "actions/") && !regexp.MustCompile(`@[0-9a-f]{40}$`).MatchString(use[1]) {
			t.Errorf("%s can change under us", use[1])
		}
	}
	// Only with this does a pipe fail with what goes into it.
	piped := 0
	for step := range strings.SplitSeq(flow, "\n      - ") {
		if strings.Contains(step, "| python3 tests/ux/gates.py") {
			if piped++; !strings.Contains(step, "\n        shell: bash\n") {
				t.Errorf("the tests may break off unnoticed:\n%s", step)
			}
		}
	}
	if piped != 3 {
		t.Errorf("%d steps read the tests", piped)
	}
	_, gates, found := strings.Cut(flow, "\n  gates:")
	if !found || !strings.Contains(gates, "\n    needs: [check, program, browser, hub-build, tests, rest]\n") || !strings.Contains(gates, "\n    if: always()\n") {
		t.Fatalf("the last job is left out when a part failed:\n%s", gates)
	}
	if !strings.Contains(gates, `run: test "${{ needs.tests.result }}" = success && test "${{ needs.check.result }}" = success`) || !strings.Contains(flow, "python3 tests/ux/fast.py --ci-binary bin/alex") {
		t.Errorf("a part that failed does not fail the last job:\n%s", gates)
	}
	for _, job := range []string{"hub-build", "rest", "program", "browser"} {
		if !strings.Contains(gates, `test "${{ needs.`+job+`.result }}" = success`) {
			t.Error(job + " does not fail the gate")
		}
	}
	if strings.Count(flow, "go test -race -c ") != 1 || strings.Count(flow, "hub-race-${{ github.sha }}") != 2 ||
		!strings.Contains(flow, `go-tests.sh ${{ matrix.part }} "$RUNNER_TEMP/hub"`) ||
		!strings.Contains(flow, "part: [hub 1/6, hub 2/6, hub 3/6, hub 4/6, hub 5/6, hub 6/6]") ||
		!strings.Contains(flow, "go-tests.sh rest |") || !strings.Contains(gates, "go-names.py merge parts 6 ") || !strings.Contains(flow, "ALEX_HUB_PROCESSES: 3") {
		t.Fatal("expected one Hub build, six consumers and an independent rest lane")
	}
	if strings.Count(flow, "uses: actions/upload-artifact@v4\n        if: always()") != 3 ||
		strings.Count(flow, "-${{ github.run_attempt }}") != 2 || strings.Count(flow, "name: failed-") != 2 ||
		strings.Count(flow, "overwrite: true") != 5 || !strings.Contains(gates, "pattern: events-*") {
		t.Fatal("a failed lane or previous attempt would lose its event stream")
	}
	_, jobs, found := strings.Cut(flow, "\n  browser:\n")
	browser, _, ok := strings.Cut(jobs, "\n  rest:\n")
	if !found || !ok || !strings.Contains(browser, "needs: program") || !strings.Contains(browser, "fail-fast: false") ||
		!strings.Contains(browser, "fromJSON(needs.program.outputs.matrix)") || strings.Contains(browser, "go build") ||
		strings.Count(flow, "go build -ldflags") != 1 || strings.Count(flow, "npm --prefix web run build") != 1 ||
		strings.Count(flow, "name: browser-program-${{ github.sha }}") != 3 {
		t.Fatal("browser jobs must reuse this workflow's sole release binary")
	}
	for _, needle := range []string{"browser-proof-${{ matrix.batch }}", "browser-retry-", "--ci-batch", "timings.json",
		"needs.program.outputs.seal", "pattern: browser-proof-*", "browser_batches.py merge verified-program/manifest.json browser-parts"} {
		if !strings.Contains(flow, needle) {
			t.Fatalf("missing browser plan check: %s", needle)
		}
	}
}

// Only placeholders reach the stand-ins. Never run a live exam to check
// whether an offline entry point would have inherited its settings.
func offlineProbe(t *testing.T, fake string) []string {
	t.Helper()
	const keys = "UX_SHARD PLAYWRIGHT_LAST_RUN_OUTPUT_FILE ALEX_UX_RETRY_IDS ALEX_HOME ALEX_HUB ALEX_LIVE_CLI ALEX_ASK_ONCE ALEX_ASK_ALL ALEX_COPY_REPO ALEX_OUTSIDER_LIVE ALEX_TOPIC_SET ALEX_SPLIT_SET ALEX_EXAM_URL ALEX_EXAM_MODEL ALEX_DECIDE_URL ALEX_DECIDE_MODEL ALEX_DECIDE_KEY_FILE ALEX_DECIDE_CASES ALEX_DECIDE_HALF ALEX_DECIDE_ONLY"
	env := []string{"PATH=" + fake + ":" + os.Getenv("PATH"), "PROBE_KEYS=" + keys}
	for _, key := range strings.Fields(keys) {
		env = append(env, key+"=unused")
	}
	return append(env, "UX_SHARD=1/2", "ALEX_LIVE_CLI=1")
}

func TestFastPlanFollowsSharedViews(t *testing.T) {
	// A missing image falls back to the same file link as ordinary Markdown.
	// Changing only its display previously missed the picture tests entirely.
	const probe = `import runpy
plan = runpy.run_path("../ux/fast.py")["plan"]
examples = {
    "components/chat/ContextUsageRing.tsx": {"usage", "usage-work"},
    "components/shell/Frame.tsx": {"workspace"},
    "lib/usageCost.ts": {"usage", "usage-work", "workspace"},
    "components/chat/DeviceFile.tsx": {"pictures", "executors", "markdown"},
    "components/chat/MarkdownMessage.tsx": {"pictures", "executors", "markdown", "table-reader"},
    "components/chat/Composer.tsx": {"mobile-composer", "composer"},
    "components/home/task-pane.css": {"task-pane"},
    "components/home/reading.css": {"reading", "table-reader", "conversation", "chat-smooth"},
    "styles/look/ours.css": {"composer", "mobile-composer", "split", "split-routes", "choices", "handover", "task-pane", "wait-origin"},
    "lib/composer.tsx": {"followup"},
    "lib/skin.ts": {"skin", "plans"},
    "pages/health/Use.tsx": {"workspace", "usage-work", "health"},
    "components/models/AvailabilityPanel.tsx": {"availability", "feishu-day"},
    "pages/settings/assistant.tsx": {"permission", "feishu-day", "availability"},
    "components/kit/chart.tsx": {"workspace", "health"},
    "api/useEvents.ts": {"task-sync", "feishu-access"},
    "components/WaitContext.tsx": {"wait-origin"},
    "components/topics/TopicNotes.tsx": {"topic-notes", "daily"},
    "pages/health/Daily.tsx": {"daily"},
    "pages/knowledge/Library.tsx": {"archive-results"},
    "components/home/TaskPane.tsx": {"topic-tasks", "task-pane"},
}
errors = []
for path, required in examples.items():
    picked, _ = plan(["web/src/" + path])
    if required - picked:
        errors.append((path, sorted(required - picked)))
    if path == "lib/skin.ts" and picked != {"skin", "plans"}:
        errors.append((path, "unrelated checks", sorted(picked)))
# Check single-file changes, then pair them with a known, unrelated
# selection: a fallback to the default CI set must not mask a missing rule.
queue = {"slots", "stop", "takeover"}
for path, required in {
    "web/src/components/chat/FlowDialog.tsx": {"work-flow"},
    "web/src/components/chat/flow-dialog.css": {"work-flow"},
    "web/src/components/affect/agent-tree.tsx": {"work-flow"},
    "web/src/components/affect/agent-fleet.tsx": {"work-flow"},
    "web/src/components/affect/approval-card.tsx": {"approval-card", "claude-approval"},
    "web/src/components/approvals/ApprovalRequest.tsx": {"approval-card", "claude-approval"},
    "web/src/components/affect/model-picker.tsx": {"model-picker", "availability"},
    "internal/hub/parallel.go": {"work-flow"},
    "web/src/components/MeetPortrait.tsx": {"meet"},
    "web/src/components/meet-portrait.css": {"meet"},
    "internal/hub/meet_review.go": {"meet"},
    "web/src/components/nodes/NodeUpgrade.tsx": {"device-works", "node-upgrade"},
    "internal/node/device_update.go": {"device-works", "node-upgrade"},
    "internal/hub/device_update.go": {"device-works", "node-upgrade"},
    "web/src/components/nodes/NodeCapacity.tsx": queue,
    "internal/domain/node_resources.go": queue,
    "internal/hub/slots.go": queue,
    "internal/hub/elsewhere.go": {"no-device"},
    "internal/hub/device_return.go": {"no-device"},
}.items():
    alone, _ = plan([path])
    together, _ = plan([path, "web/src/lib/skin.ts"])
    if required - alone or (required | {"skin"}) - together:
        errors.append((path, sorted(required - alone), sorted((required | {"skin"}) - together)))
if errors:
    raise SystemExit(str(errors))
for helper, affected in {
    "route-width.js": {"split", "split-routes"},
    "card-width.js": {"choices", "handover", "task-pane", "wait-origin"},
    "topic-device.js": {"topic-tasks", "topic-notes", "topic-advice"},
    "demo-device.js": {"conversation", "skin"},
}.items():
    picked, _ = plan(["tests/ux/" + helper])
    if picked != affected:
        raise SystemExit("unexpected helper selection for " + helper + ": " + str(sorted(picked)))
for path, spec in {
    "internal/hub/quota_relay_test.go": "limits",
    "internal/hub/split_routes.go": "split-routes",
    "internal/hub/permission.go": "followup",
    "internal/hub/availability.go": "availability",
    "internal/hub/runtime_config.go": "feishu-day",
    "internal/store/topic_notes.go": "topic-notes",
    "internal/hub/archive_results.go": "archive-results",
    "internal/hub/takeover.go": "limits",
    "internal/hub/project_delivery.go": "uncommitted",
    "internal/hub/delivery.go": "wait-origin",
}.items():
    if spec not in plan([path])[0]:
        raise SystemExit("did not select " + spec + " for " + path)
for path, pkg, required in [
    ("internal/store/storetest/storetest.go", "./internal/store", "TestEmptyTestStoresAreIndependent"),
    ("internal/hub/intake.go", "./internal/hub", "TestUsageCostPresenceFromDevice"),
    ("internal/adapter/pi.go", "./internal/adapter", "TestNativeCostPresence"),
]:
    files, packages = plan([path, "web/src/lib/skin.ts"])
    if required not in packages.get(pkg, set()):
        raise SystemExit("missing related test " + required)
    if "storetest" not in path and not {"usage", "usage-work"} <= files:
        raise SystemExit("missing usage flow for " + path)
for src in ("internal/store/store_chat.go", "internal/hub/reconcile.go"):
    pages, go = plan([src])
    if "away" not in pages or not {"TestHalfAnAnswerStays", "TestAnswersDoNotRunTogether",
                                    "TestTheAnswerOutlivesTheDeviceProgram", "TestOrphanNoticeAndTurnSettleTogether"} <= go["./internal/hub"]:
        raise SystemExit("missing interruption coverage for " + src)
for src in ("internal/hub/meet_read.go", "internal/store/store_core.go"):
    if not {"TestMeetingRefusedSkippedOrLeftAlone", "TestMeetingExpiryAndNoticeCommitTogether"} <= plan([src])[1]["./internal/hub"]:
        raise SystemExit("missing consent expiry coverage for " + src)
# A new dispatch path can appear in a file with no paired tests.
for name in ("delivery.go", "takeover.go", "new_entry.go"):
    _, go = plan(["internal/hub/" + name])
    if not {"TestEveryStartOfATurnHasARow", "TestEveryAddressThatBeginsTurnsIsTried"} <= go["./internal/hub"]:
        raise SystemExit("dispatch entry coverage missing for " + name)
    if "TestHubDoesNotGrow" not in go.get("./internal/archtest", set()):
        raise SystemExit("Hub growth check missing for " + name)
# What looks at all sources runs for any of them, on top of what the change picks by itself.
archtest = {"TestHubDoesNotGrow", "TestLayerImportBoundaries", "TestPagesKnowEveryEventOfTheHub", "TestProgramsOfTestsCanBeStartedAtOnce"}
for path in ("web/src/api/useEvents.ts", "internal/feishu/send.go", "internal/hub/isolated_test.go"):
    if missing := archtest - plan([path])[1].get("./internal/archtest", set()):
        raise SystemExit("no check of the module boundaries for " + path + ": " + str(sorted(missing)))
    if "TestNothingIsLeftUntranslated" not in plan([path])[1].get("./internal/say", set()):
        raise SystemExit("a sentence without English is not noticed for " + path)
usual = plan(["README.md"])[0]
for path in ("web/src/styles/look/unknown.css", "web/scripts/look.mjs"):
    if plan([path])[0] != usual | {"style-cost"}:
        raise SystemExit("the cost of styles is not checked, or replaces the usual pages, for " + path)
if "TestReleaseKeepsTasksRunning" not in plan(["scripts/ship.py"])[1].get("./scripts", set()):
    raise SystemExit("a change of the release script is not tried out before it releases")
# Another executor going on, or not, was decided here while no page about it was picked.
for src in ("internal/hub/takeover.go", "internal/hub/circuit.go", "internal/hub/model_silent.go", "internal/adapter/failure.go", "web/src/components/chat/ModelRefused.tsx"):
    if not {"executors", "next-executor"} <= plan([src])[0]:
        raise SystemExit("the pages about changing executors are not picked for " + src)
# A plain go test leaves out a file that asks for a tag of our own.
for src in ("internal/node/outsider_native_test.go", "internal/adapter/workspace_native_test.go"):
    if found := plan([src])[1].get("./" + src.rsplit("/", 1)[0]):
        raise SystemExit("picked tests that cannot run: " + str(sorted(found)))
`
	if out, err := exec.Command("python3", "-c", probe).CombinedOutput(); err != nil {
		t.Fatalf("inaccurate focused selection: %v\n%s", err, out)
	}
}

func TestOfflineEntryPoints(t *testing.T) {
	repo, fake := t.TempDir(), t.TempDir()
	for _, name := range []string{"fast.py", "evidence.py", "go-tests.sh", "go-names.py", "offline-vars.txt"} {
		write(t, filepath.Join(repo, "tests/ux", name), read(t, "../ux", name))
	}
	// Let the selector discover a live-named Go test. Stand-ins stop before
	// compilation, dependency installation or browser startup.
	for _, name := range []string{"owner-https", "task-sync", "task-pane", "queue-status", "mission-review", "table-reader", "availability", "feishu-day"} {
		write(t, filepath.Join(repo, "tests/ux", name+".spec.js"), "")
	}
	for _, name := range []string{"docs/design/prototypes/managed.html", "internal/decide/cases.json"} {
		write(t, filepath.Join(repo, name), "")
	}
	write(t, filepath.Join(repo, "tests/ux/build.sh"), "exit 1\n")
	write(t, filepath.Join(repo, "Makefile"), read(t, "../../Makefile"))
	commitAll(t, repo)
	write(t, filepath.Join(repo, "internal/decide/topic_test.go"), "package decide\nfunc TestLiveTopicSet() {}\n")
	const probe = `#!/bin/bash
echo called > "$PROBE"
for key in $PROBE_KEYS; do
  [[ -z "${!key-}" ]] || echo "$key" >> "$PROBE"
done
exit 1
`
	for _, program := range []string{"go", "npm"} {
		write(t, filepath.Join(fake, program), probe)
	}
	for name, command := range map[string]string{
		"go":        "bash tests/ux/go-tests.sh rest",
		"fast":      "python3 tests/ux/fast.py",
		"ci-binary": "python3 tests/ux/fast.py --ci-binary unused",
		"make test": "make test",
	} {
		t.Run(name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "keys")
			env := append(offlineProbe(t, fake), "PROBE="+marker, "UX_SPECS=")
			_, code := bash(t, repo, command, env...)
			if seen := read(t, marker); code == 0 || seen != "called\n" {
				t.Fatalf("expected the stand-in to stop without any live inputs, status %d: %s", code, seen)
			}
		})
	}
}

// A platform skip in one package must not cover a same-named skipped test in
// another. A named live or native test can also skip for an unrelated reason.
func TestSkippedTestsNeedTheirOwnReason(t *testing.T) {
	other := "darwin"
	if runtime.GOOS == other {
		other = "linux"
	}
	const app = "github.com/open-alex/alex/cmd/alex"
	for _, c := range []struct {
		title, pkg, name, reason string
		alsoElsewhere, allowed   bool
	}{
		{"same name", "example.test/p", "TestRoom", "no room", true, false},
		{"unrelated live prefix", "example.test/p", "TestLivePanel", "broken fixture", false, false},
		{"missing native Pi", app, "TestPiNativeLoopback", "pi not installed", false, true},
		{"broken native Pi", app, "TestPiNativeLoopback", "bad installation", false, false},
		{"Pi name reused", "example.test/p", "TestPiNativeLoopback", "pi not installed", false, false},
	} {
		t.Run(c.title, func(t *testing.T) {
			out := t.TempDir()
			var events strings.Builder
			add := func(pkg, reason string) {
				for _, action := range []string{"listed", "output", "skip"} {
					r := map[string]string{"Package": pkg, "Action": action, "Test": c.name}
					if action == "output" {
						r["Output"] = "    audit_test.go:10: " + reason + "\n"
					}
					if e := json.NewEncoder(&events).Encode(r); e != nil {
						t.Fatal(e)
					}
				}
			}
			if c.alsoElsewhere {
				add("example.test/q", "only on "+other)
			}
			add(c.pkg, c.reason)
			write(t, filepath.Join(out, "in"), events.String())
			said, code := bash(t, out, `python3 "$GATES" "$OUT" --part --without TestPiNativeLoopback < in`, "GATES="+script(t, "ux/gates.py"), "OUT="+out)
			var report struct {
				Scope      string
				Unexpected []string
				Passed     map[string][]string
			}
			if err := json.Unmarshal([]byte(read(t, out, "gates.json")), &report); err != nil {
				t.Fatal(err)
			}
			if (code == 0) != c.allowed || (len(report.Unexpected) == 0) != c.allowed {
				t.Errorf("wrong skip result: %s", said)
			}
			if report.Scope != "part" {
				t.Errorf("partial receipt marked %q", report.Scope)
			}
			for gate, names := range report.Passed {
				if len(names) > 0 {
					t.Errorf("skip counted towards %s: %v", gate, names)
				}
			}
		})
	}
}
