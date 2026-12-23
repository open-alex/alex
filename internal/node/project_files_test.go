package node

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func hosted(r *changesRig) func(*protocol.DispatchCommandParams) {
	return func(p *protocol.DispatchCommandParams) { p.ObserveRepo = r.repo }
}

func newHostedRig(t *testing.T) (*changesRig, func(args ...string) string) {
	t.Helper()
	repo, git := repository(t)
	git("branch", "-M", "main")
	d, hub := connectStandIn(t, t.Context(), obedient, func(d *Daemon) {
		d.grant = &protocol.WorkspaceGrant{Work: repo, Scratch: t.TempDir(), Checkout: repo, Verification: "go-test", TargetBranch: "main"}
	})
	return &changesRig{stopHub: hub, d: d, repo: repo}, git
}

// ends runs a turn to whatever end it comes to and returns what the device says
// of the checkout.
func (r *changesRig) ends(script, kind string) protocol.ProjectReport {
	r.t.Helper()
	r.begin(script, hosted(r))
	got, raw := r.event(protocol.EventSessionCompleted, protocol.EventSessionError)
	var out protocol.ProjectReport
	if b, err := json.Marshal(raw); err != nil || json.Unmarshal(b, &out) != nil || got != kind {
		r.t.Fatalf("ended as %s: %v", got, raw)
	}
	return out
}

func wantReport(t *testing.T, r protocol.ProjectReport, found, made, left, staged string) {
	t.Helper()
	if r.Change == nil || r.Files == nil {
		t.Fatalf("says nothing: %+v", r)
	}
	for _, list := range []struct {
		name, want string
		got        []string
	}{{"found", found, r.Files.Found}, {"made", made, r.Files.Made}, {"left", left, r.Files.Left}, {"staged", staged, r.Files.Staged}} {
		if got := strings.Join(list.got, " "); got != list.want {
			t.Errorf("%s: %q, want %q", list.name, got, list.want)
		}
	}
}

func TestATurnSaysWhatItChangedHoweverItEnds(t *testing.T) {
	t.Parallel()
	const edit = "echo two >> 账单.md; echo x > new.txt; "
	r, git := newHostedRig(t)
	put(t, r.repo, "mine.txt", "by the owner\n")
	head := git("rev-parse", "HEAD")

	got := r.ends(edit, protocol.EventSessionCompleted)
	wantReport(t, got, "mine.txt", "new.txt 账单.md", "mine.txt new.txt 账单.md", "")
	if !got.Change.DirtyStart || got.Change.Base != head || got.Files.Head != head || got.Files.Branch != "main" || got.Change.Conflict != "" {
		t.Fatalf("%+v %+v", got.Change, got.Files)
	}
	got = r.ends("echo three >> 账单.md; kill -9 $PPID", protocol.EventSessionError)
	wantReport(t, got, "mine.txt new.txt 账单.md", "账单.md", "mine.txt new.txt 账单.md", "")
	got = r.ends("git add new.txt 账单.md; git -c user.name=t -c user.email=t@t commit -qm own", protocol.EventSessionCompleted)
	wantReport(t, got, "mine.txt new.txt 账单.md", "", "mine.txt", "")
	if got.Files.Head == head || got.Files.Head != git("rev-parse", "HEAD") {
		t.Fatalf("no word of the commit: %+v", got.Files)
	}
	git("add", "mine.txt")
	put(t, r.repo, "mine.txt", "half of it\n")
	wantReport(t, r.ends("true", protocol.EventSessionCompleted), "mine.txt", "", "mine.txt", "mine.txt")
	git("add", "mine.txt") // all of it, and a commit of the file loses nothing
	wantReport(t, r.ends("true", protocol.EventSessionCompleted), "mine.txt", "", "mine.txt", "")
}

// The device lost power in the middle of a turn. The next one says what that did.
func TestATurnSaysWhatTheOneBeforeItCouldNot(t *testing.T) {
	t.Parallel()
	r, _ := newHostedRig(t)
	r.ends("true", protocol.EventSessionCompleted)
	_, commit, err := SnapshotTurnRef(t.Context(), r.repo, "ses", 0)
	if err != nil || r.d.changesBegin(t.Context(), "ses", r.repo, commit) != nil {
		t.Fatal(err)
	}
	put(t, r.repo, "half.txt", "half\n")
	wantReport(t, r.ends("true", protocol.EventSessionCompleted), "", "half.txt", "half.txt", "")
	wantReport(t, r.ends("true", protocol.EventSessionCompleted), "half.txt", "", "half.txt", "")
}

func TestTooManyFilesAreNotNamed(t *testing.T) {
	t.Parallel()
	r, _ := newHostedRig(t)
	got := r.ends(fmt.Sprintf("i=0; while [ $i -le %d ]; do : > f$i; i=$((i+1)); done", maxNamedFiles), protocol.EventSessionCompleted)
	if got.Files != nil || got.Change == nil || got.Change.After == got.Change.Before {
		t.Fatalf("%+v", got)
	}
}

func (r *changesRig) probe(kind string, session domain.SessionID) protocol.ProbeResult {
	r.t.Helper()
	msg := r.reply(r.send(protocol.MethodProjectProbe, protocol.ProjectProbe{Repository: r.repo, Kind: kind, Session: session}))
	var out protocol.ProbeResult
	if msg.Error != nil || json.Unmarshal(msg.Result, &out) != nil {
		r.t.Fatalf("%v %s", msg.Error, msg.Result)
	}
	return out
}

func TestTheHubCanLookAtTheCheckout(t *testing.T) {
	t.Parallel()
	r, git := newHostedRig(t)
	put(t, r.repo, "by hand.txt", "one\n")
	r.ends("echo two >> 账单.md", protocol.EventSessionCompleted)
	refs := git("for-each-ref", "refs/alex")
	now := r.probe(protocol.ProbeChanges, "")
	wantReport(t, now.ProjectReport, "", "", "by hand.txt 账单.md", "")
	if now.Change.Base != git("rev-parse", "HEAD") || now.Change.Before != now.Change.After || now.Change.Branch != "main" {
		t.Fatalf("%+v", now.Change)
	}
	wantReport(t, r.probe(protocol.ProbeChanges, "ses").ProjectReport, "by hand.txt", "账单.md", "by hand.txt 账单.md", "")
	wantReport(t, r.probe(protocol.ProbeChanges, "ses_other").ProjectReport, "", "", "by hand.txt 账单.md", "")
	light := r.probe(protocol.ProbeStatus, "").Files
	slices.Sort(light.Left)
	if light == nil || light.Head != now.Change.Base || strings.Join(light.Left, "|") != "by hand.txt|账单.md" {
		t.Fatalf("%+v", light)
	}
	taken := func(since string) string {
		r.t.Helper()
		msg := r.reply(r.send(protocol.MethodProjectProbe, protocol.ProjectProbe{Repository: r.repo, Kind: protocol.ProbeChanges, Since: since}))
		var out protocol.ProbeResult
		if msg.Error != nil || json.Unmarshal(msg.Result, &out) != nil {
			t.Fatalf("%v %s", msg.Error, msg.Result)
		}
		return strings.Join(out.Files.Taken, "|")
	}
	base := now.Change.Base
	git("add", "账单.md")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "by hand")
	if got := taken(base); got != "" {
		t.Fatalf("committed, and nothing newer in it: %q", got)
	}
	put(t, r.repo, "账单.md", "newer\n")
	if got := taken(base); got != "账单.md" {
		t.Fatalf("%q", got)
	}
	if got := taken(git("rev-parse", "HEAD")); got != "" {
		t.Fatalf("%q", got)
	}
	if got := taken(strings.Repeat("1", 40)); got != "by hand.txt|账单.md" { // an unknown commit may have had anything
		t.Fatalf("%q", got)
	}
	if after := git("for-each-ref", "refs/alex"); after != refs {
		t.Fatalf("looking left refs behind:\n%s", after)
	}
}

// changeNow is a job for everything in the checkout as a turn leaves it.
func changeNow(t *testing.T, d *Daemon, repo string, agreed ...string) protocol.ProjectJob {
	t.Helper()
	r, err := d.lookAt(t.Context(), repo, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if tree, err := captureTree(t.Context(), repo, "ses"); err != nil || tree != r.Change.After {
		t.Fatal(tree, err)
	}
	return protocol.ProjectJob{ID: domain.NewID("job"), Step: "check", Check: "go-test", Finish: "commit", Change: *r.Change, Paths: r.Files.Left, Agreed: agreed}
}

func jobEnds(t *testing.T, d *Daemon, q protocol.ProjectJob) protocol.ProjectResult {
	t.Helper()
	for limit := time.Now().Add(90 * time.Second); time.Now().Before(limit); time.Sleep(20 * time.Millisecond) {
		if r := d.startOrPollJob(t.Context(), q); r.Status != "running" {
			return r
		}
	}
	t.Fatal("the job did not end")
	return protocol.ProjectResult{}
}

// What would do something to the owner's files that he has not seen waits for
// his word, and goes through with it.
func TestACheckAsksBeforeItTakesMoreThanAnEdit(t *testing.T) {
	d, repo := testCheckRepo(t)
	d.grant.AcceptanceTests = ""
	git := func(args ...string) string {
		out, err := gitRun(t.Context(), repo, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	put(t, repo, "old.go", "package check\n")
	put(t, repo, "keep.go", "package check\n")
	if r := jobEnds(t, d, changeNow(t, d, repo)); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	git("add", "-A")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "more")
	if err := os.Remove(filepath.Join(repo, "old.go")); err != nil {
		t.Fatal(err)
	}
	put(t, repo, "keep.go", "package check\n\n// first\n")
	git("add", "keep.go")
	put(t, repo, "keep.go", "package check\n\n// first\n// second\n")

	r := jobEnds(t, d, changeNow(t, d, repo))
	if r.Status != "review" || !slices.Equal(r.Ask, []string{"old.go"}) {
		t.Fatalf("a deletion went by: %+v", r)
	}
	r = jobEnds(t, d, changeNow(t, d, repo, "old.go"))
	if r.Status != "review" || !slices.Equal(r.Ask, []string{"keep.go"}) {
		t.Fatalf("what is staged in part went by: %+v", r)
	}
	put(t, repo, ".env", "TOKEN=x\n")
	if r = jobEnds(t, d, changeNow(t, d, repo, "old.go", "keep.go", ".env")); r.Status != "review" || len(r.Ask) != 0 || !strings.Contains(r.Summary, ".env") {
		t.Fatalf("credentials can be agreed to: %+v", r)
	}
	if err := os.Remove(filepath.Join(repo, ".env")); err != nil {
		t.Fatal(err)
	}
	q := changeNow(t, d, repo, "old.go", "keep.go")
	if r = jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	q.Step = "integrate"
	if r = jobEnds(t, d, q); r.Status != "passed" || git("rev-parse", "HEAD") != r.Commit || git("status", "--porcelain") != "" {
		t.Fatalf("%+v %s", r, git("status", "--porcelain"))
	}
}

func TestAJobSaysWhenTheCheckoutMovedOn(t *testing.T) {
	d, repo := testCheckRepo(t)
	d.grant.AcceptanceTests = ""
	put(t, repo, "more.go", "package check\n")
	q := changeNow(t, d, repo)
	put(t, repo, "late.txt", "owner")
	if r := jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("another file is in its way: %+v", r)
	}
	put(t, repo, "more.go", "package check\n\n// more\n")
	q.Step = "integrate"
	if r := jobEnds(t, d, q); r.Status != "moved" {
		t.Fatalf("%+v", r)
	}
	q.ID, q.Step = domain.NewID("job"), "check"
	if r := jobEnds(t, d, q); r.Status != "moved" {
		t.Fatalf("%+v", r)
	}
	q = changeNow(t, d, repo)
	q.Paths = nil // an older Hub names no files
	put(t, repo, "late.txt", "owner again")
	if r := jobEnds(t, d, q); r.Status != "moved" {
		t.Fatalf("%+v", r)
	}
}

func TestACheckCanBeStopped(t *testing.T) {
	d, repo := testCheckRepo(t)
	d.grant.AcceptanceTests = ""
	out := filepath.Join(t.TempDir(), "out")
	put(t, repo, "slow_test.go", `package check
import ("os/exec"; "testing")
func TestSlow(t *testing.T) { _ = exec.Command("sh", "-c", `+"`while :; do echo x >>\""+out+"\"; sleep 0.05; done`"+`).Run() }
`)
	q := changeNow(t, d, repo)
	for limit := time.Now().Add(60 * time.Second); fileSize(out) == 0; time.Sleep(20 * time.Millisecond) {
		if r := d.startOrPollJob(t.Context(), q); r.Status != "running" || time.Now().After(limit) {
			t.Fatalf("the check never got to work: %+v", r)
		}
	}
	d.stopCheck(q.ID)
	if r := jobEnds(t, d, q); r.Status != "interrupted" {
		t.Fatalf("%+v", r)
	}
	if stillWriting(out) {
		t.Fatal("the check goes on")
	}
}
