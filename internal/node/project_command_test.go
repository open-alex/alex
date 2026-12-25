package node

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// ownCheckRepo is a checkout that its owner has checked his own way, and run does it.
func ownCheckRepo(t *testing.T) (repo string, d *Daemon, run func(check string) protocol.ProjectResult) {
	if runtime.GOOS != "darwin" {
		t.Skip("only on darwin: elsewhere nothing confines the command")
	}
	d, repo = testCheckRepo(t)
	d.grant.AcceptanceTests, d.grant.Verification = "", protocol.AnyCheck
	return repo, d, func(check string) protocol.ProjectResult {
		t.Helper()
		q := changeNow(t, d, repo)
		q.Check = check
		return jobEnds(t, d, q)
	}
}

func TestTheOwnersOwnCheckDecides(t *testing.T) {
	repo, d, run := ownCheckRepo(t)
	put(t, repo, "check.sh", "echo looking at it; [ \"$(cat answer)\" = 42 ] || { echo \"expected 42, got $(cat answer)\" >&2; exit 1; }\n")
	put(t, repo, "answer", "41\n")
	if r := run("sh check.sh"); r.Status != "failed" || !strings.Contains(r.Summary, "expected 42, got 41") {
		t.Fatalf("he does not learn why: %+v", r)
	}
	put(t, repo, "answer", "42\n")
	q := changeNow(t, d, repo)
	q.Check = "sh ./check.sh"
	r := jobEnds(t, d, q)
	if r.Status != "passed" || !slices.Equal(r.Exam, []string{"check.sh"}) {
		t.Fatalf("the change wrote its own exam, and nobody says so: %+v", r)
	}
	if left, err := os.ReadDir(d.jobDir(q.ID)); err != nil || slices.ContainsFunc(left, func(e os.DirEntry) bool { return e.Name() == "repo" }) {
		t.Errorf("the copy with all it fetched is still there: %v %v", left, err)
	}
	q.Step = "integrate"
	if r = jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	if head, err := rev(t.Context(), repo, "HEAD"); err != nil || head != r.Commit {
		t.Fatalf("at %s, not at what was checked: %+v %v", head, r, err)
	}
	put(t, repo, "answer", "42 \n")
	if r = run("test -s result.go"); r.Status != "passed" || len(r.Exam) != 0 {
		t.Fatalf("%+v", r)
	}
	// A program that is not there is nothing for a model to mend.
	if r = run("no-such-program --all"); r.Status != "review" || !strings.Contains(r.Summary, "no-such-program") {
		t.Fatalf("%+v", r)
	}
}

func TestTheOwnersOwnCheckKeepsToItself(t *testing.T) {
	repo, _, run := ownCheckRepo(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	put(t, home, "key", "private-canary\n")
	for _, dir := range []string{".ssh", ".alex", ".codex", ".claude"} {
		if err := os.Mkdir(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(filepath.Join(home, "key"), filepath.Join(home, dir, "id")); err != nil {
			t.Fatal(err)
		}
	}
	put(t, repo, "check.sh", fmt.Sprintf(`
mkdir "$GOMODCACHE" && [ "$(dirname "$GOMODCACHE")" = "$TMPDIR" ] || { echo a new module has no place to go; exit 1; }
echo mine >"$HOME/a" && echo mine >"$(mktemp)" && echo mine >b && git -c user.name=t -c user.email=t@t commit -q --allow-empty -m mine || exit 1
! echo theirs >%[1]s/sneaked || { echo wrote into the repository; exit 1; }
! git push -q %[1]s HEAD:refs/heads/sneaked || { echo pushed by the path; exit 1; }
! git push -q origin HEAD:refs/heads/sneaked || { echo pushed to the origin; exit 1; }
! git push -q https://example.invalid/x HEAD:refs/heads/sneaked 2>said || exit 1
grep -q "not allowed" said || { cat said; exit 1; }
cat %[2]s/key || exit 1
for dir in .ssh .alex .codex .claude; do ! cat %[2]s/$dir/id || { echo read a key; exit 1; }; done
`, repo, home))
	if r := run("sh check.sh"); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	if out, err := gitRun(t.Context(), repo, "for-each-ref", "refs/heads"); err != nil || strings.Contains(out, "sneaked") {
		t.Fatalf("%s %v", out, err)
	}
}

// The file on the device is the upper bound, whatever the Hub asks for.
func TestAGrantSaysWhichChecksThereAre(t *testing.T) {
	d, repo := testCheckRepo(t)
	q := changeNow(t, d, repo)
	for _, tc := range []struct {
		grant, check string
		runs         bool
	}{
		{"go-test", "go-test", true},
		{"go-test", "npm test", false},
		{"regression", "npm test", false},
		{"", "npm test", false},
		{"", "", false},
		{"npm test", "npm test", true},
		{"npm test", "npm test; true", false},
		{protocol.AnyCheck, "npm ci && npm test", true},
		{protocol.AnyCheck, "go-test", true},
		{protocol.AnyCheck, "regression", false},
		{protocol.AnyCheck, protocol.AnyCheck, false}, // which does nothing, and passes
		{protocol.AnyCheck, "npm test\nrm -r .", false},
	} {
		d.grant.Verification, q.Check = tc.grant, tc.check
		if err := d.validateJob(q); (err == nil) != tc.runs {
			t.Errorf("a device that allows %q is asked for %q: %v", tc.grant, tc.check, err)
		}
	}
}
