package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func testCheckRepo(t *testing.T) (*Daemon, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := func(rel string) string { return filepath.Join(root, rel) }
	repo := path("work/repo")
	for _, dir := range []string{repo, path("scratch"), path("acceptance"), path("node")} {
		if err = os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// The check would build the standard library anew for every test.
	built, err := exec.CommandContext(t.Context(), "go", "env", "GOCACHE").Output()
	if err == nil {
		err = os.Symlink(strings.TrimSpace(string(built)), path("scratch/go-build"))
	}
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		cmd := exec.CommandContext(t.Context(), "git", SafeGitArgs(append([]string{"-C", repo}, args...)...)...)
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("git %s: %s", args[0], out)
		}
	}
	git("init", "-q", "-b", "main")
	for file, data := range map[string]string{"go.mod": "module check\n\ngo 1.23\n", "result.go": "package check\nfunc result(n int)int{return n}\n"} {
		if err = os.WriteFile(filepath.Join(repo, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "go.mod", "result.go")
	git("-c", "user.name=Test", "-c", "user.email=qa@local", "commit", "-qm", "baseline")
	d, err := NewDaemon(t.Context(), DaemonConfig{NodeDir: path("node")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(context.Background()) })
	d.grant = &protocol.WorkspaceGrant{Work: path("work"), Scratch: path("scratch"), Checkout: repo, Verification: "go-test", AcceptanceTests: path("acceptance"), TargetBranch: "main"}
	return d, repo
}

func TestIndependentThreeHiddenChecks(t *testing.T) {
	d, repo := testCheckRepo(t)
	ctx := t.Context()
	if err := os.WriteFile(filepath.Join(d.grant.AcceptanceTests, "private_test.go"), []byte(`package check
import "testing"
func TestNegative(t *testing.T){if result(-7)!=7{t.Fatal("negative case")}}
func TestZero(t *testing.T){if result(0)!=1{t.Fatal("zero case")}}
func TestPositive(t *testing.T){if result(9)!=9{t.Fatal("positive case")}}
`), 0600); err != nil {
		t.Fatal(err)
	}
	_, commit, err := SnapshotTurnRef(ctx, repo, "agent", 0)
	if err != nil {
		t.Fatal(err)
	}
	change, err := beginChange(ctx, repo, commit)
	if err != nil {
		t.Fatal(err)
	}
	run := func(q protocol.ProjectJob) protocol.ProjectResult {
		t.Helper()
		timeout := time.Now().Add(90 * time.Second)
		for time.Now().Before(timeout) {
			result := d.startOrPollJob(ctx, q)
			if result.Status != "running" {
				return result
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatal("independent check did not finish")
		return protocol.ProjectResult{}
	}
	var q protocol.ProjectJob
	for _, tc := range []struct{ body, fail string }{
		{"if n==0{return 1};return n", "negative case"},
		{"if n<0{return -n};return n", "zero case"},
		{"if n<0{return -n};return 1", "positive case"},
		{"if n<0{return -n};if n==0{return 1};return n", ""},
	} {
		if err = os.WriteFile(filepath.Join(repo, "result.go"), []byte(fmt.Sprintf("package check\nfunc result(n int)int{%s}\n", tc.body)), 0600); err != nil {
			t.Fatal(err)
		}
		change.After, err = captureTree(ctx, repo, "agent")
		if err != nil {
			t.Fatal(err)
		}
		q = protocol.ProjectJob{ID: domain.NewID("job"), Step: "check", Check: "go-test", Finish: "commit", Change: *change}
		result := run(q)
		if tc.fail == "" && result.Status != "passed" || tc.fail != "" && (result.Status != "failed" || !strings.Contains(result.Summary, tc.fail)) {
			t.Fatalf("expected %q, got %+v", tc.fail, result)
		}
		if !reflect.DeepEqual(run(q), result) {
			t.Fatal("duplicate check returned another result")
		}
		if _, err = os.Stat(filepath.Join(repo, "private_test.go")); !os.IsNotExist(err) {
			t.Fatal("hidden tests appeared in the working repository")
		}
	}
	q.Step = "integrate"
	if err = os.WriteFile(filepath.Join(repo, "late.txt"), []byte("owner"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := run(q); r.Status != "moved" {
		t.Fatalf("unreviewed change committed: %+v", r)
	}
	if got, _ := rev(ctx, repo, "HEAD"); got != change.Base {
		t.Fatal("owner's edit advanced branch")
	}
	if content, e := os.ReadFile(filepath.Join(repo, "late.txt")); e != nil || string(content) != "owner" {
		t.Fatal("owner's edit lost")
	}
}

func TestProjectJobRequiresNodeGrant(t *testing.T) {
	d, repo := testCheckRepo(t)
	q := protocol.ProjectJob{ID: domain.NewID("job"), Step: "integrate", Check: "go-test", Finish: "commit", Change: protocol.ProjectChange{Repository: repo, Base: strings.Repeat("a", 40), Branch: "main", Before: strings.Repeat("b", 40), After: strings.Repeat("c", 40)}}
	if r := d.executeProjectJob(t.Context(), q); r.Status != "review" {
		t.Fatal("missing check allowed")
	}
	q.Change.Repository = filepath.Dir(repo)
	if d.validateJob(q) == nil {
		t.Fatal("cross-checkout job allowed")
	}
	q.Change.Repository = repo
	q.Check = "sh -c anything"
	if d.validateJob(q) == nil {
		t.Fatal("injected command allowed")
	}
	q.Check = "go-test"
	q.Finish = "staging"
	if d.validateJob(q) == nil {
		t.Fatal("staging grant absent")
	}
}

// What the check runs may have been written by a model a minute ago.
func TestACheckCannotPushToTheOrigin(t *testing.T) {
	d, repo := testCheckRepo(t)
	d.grant.AcceptanceTests = ""
	put(t, repo, "result_test.go", `package check

import (
	"os/exec"
	"testing"
)

func TestResult(t *testing.T) {
	if out, err := exec.Command("git", "push", "origin", "HEAD:refs/heads/sneaked").CombinedOutput(); err == nil {
		t.Fatalf("pushed: %s", out)
	}
}
`)
	if r := jobEnds(t, d, changeNow(t, d, repo)); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
}

func TestRepairReceivesFirstDiagnostic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "check.log")
	for _, fail := range []string{"internal/domain/types.go:244:1: File is not properly formatted (gofmt)", "--- FAIL: TestCondition (0.00s)\n    wait_test.go:12: missing receipt", "✘  9 stream.spec.js:126:1 › 中断后保留公开进度\n    Error: expected earlier tools"} {
		data := strings.Repeat("running gates\n", 600) + fail + "\n" + strings.Repeat("\n  ✓  99 workspace.spec.js:352 (1.1s)\n", 600) + "94 passed\nmake: *** [regression] Error 1"
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		got := boundedCheckLog(path)
		if !strings.Contains(strings.Join(strings.Fields(got), " "), strings.Join(strings.Fields(fail), " ")) || len(got) > 1800 {
			t.Fatalf("lost %q in %q", fail, got)
		}
	}
}

func TestRepairSkipsPassingGoOutput(t *testing.T) {
	const passed = `    e2e_test.go:439: set ALEX_LIVE_CLI=1 to execute live CLI gate (Codex + Claude)
PASS
ok  	github.com/open-alex/alex/internal/store	17.838s
PASS
ok  	github.com/open-alex/alex/tests/e2e	25.605s
    feishu_motion_test.go:173: timeline [OnIt spinner running delta delta running running terminal remove DONE], chunks [已读 已读取日志]
Gate receipt /tmp/gates.json missing [] failed [] skipped ['TestScenariosLive']
`
	for _, tc := range []struct{ name, output, want string }{
		{"go", "--- FAIL: TestDelivery (0.02s)\n    delivery_test.go:42: missing receipt", "delivery_test.go:42: missing receipt"},
		{"lint", "internal/store/delivery.go:42:1: unused declaration (unused)", "unused declaration"},
		{"race", "WARNING: DATA RACE\nWrite at address", "WARNING: DATA RACE"},
		{"gate", "Gate receipt /tmp/gates.json missing ['V05_ReleaseEvidence'] failed [] skipped []", "V05_ReleaseEvidence"},
		{"eval", "Eval Compare: FAIL\ncase 8 regressed", "case 8 regressed"},
		{"browser", "✘  9 audit.spec.js:12:1 › 完结核验\n" + strings.Repeat("  ✓ other test\n", 80) + "  1) audit.spec.js:12:1 › 完结核验\n    Error: expected receipt", "audit.spec.js:12:1 › 完结核验\nError: expected receipt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "check.log")
			log := passed + tc.output + "\n" + strings.Repeat("  ✓ other test\n", 600) + "make: *** [regression] Error 1"
			if err := os.WriteFile(path, []byte(log), 0600); err != nil {
				t.Fatal(err)
			}
			got := boundedCheckLog(path)
			if !strings.Contains(got, tc.want) || strings.Contains(got, "e2e_test.go:439") || len(got) > 1750 {
				t.Fatalf("wrong repair evidence %q", got)
			}
		})
	}
}

func TestNodeInterruptedCheckRequiresOriginalDigest(t *testing.T) {
	d, repo := testCheckRepo(t)
	ctx := t.Context()
	job := protocol.ProjectJob{ID: domain.NewID("job"), Step: "check", Check: "go-test", Finish: "commit", Change: protocol.ProjectChange{Repository: repo, Base: strings.Repeat("a", 40), Before: strings.Repeat("b", 40), After: strings.Repeat("c", 40), Branch: "main"}}
	raw, _ := json.Marshal(job)
	id := job.ID + ":check"
	if dupe, err := d.journal.TryRecordInboundCommand(ctx, id, domain.ComputeHash(string(raw)), protocol.MethodProjectJob); err != nil || dupe {
		t.Fatal(err)
	}
	if _, err := d.journal.db.ExecContext(ctx, "UPDATE inbound_commands SET status='interrupted' WHERE command_id=?", id); err != nil {
		t.Fatal(err)
	}
	if r := d.startOrPollJob(ctx, job); r.Status != "interrupted" {
		t.Fatal(r)
	}
	job.Change.After = strings.Repeat("d", 40)
	if r := d.startOrPollJob(ctx, job); r.Status != "review" {
		t.Fatal("digest mismatch authorized", r)
	}
	if _, err := os.Stat(d.jobDir(job.ID)); !os.IsNotExist(err) {
		t.Fatal("query started another job")
	}
}
