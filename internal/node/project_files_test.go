package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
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
	was, err := r.d.observe(t.Context(), r.repo, "ses", "")
	if err = errors.Join(err, r.d.journal.tellLater(t.Context(), "ses", was)); err != nil {
		t.Fatal(err)
	}
	put(t, r.repo, "half.txt", "half\n")
	put(t, r.repo, "mine.txt", "by the owner, before the next one\n")
	wantReport(t, r.ends("echo more > more.txt", protocol.EventSessionCompleted), "half.txt mine.txt", "half.txt mine.txt more.txt", "half.txt mine.txt more.txt", "")
	wantReport(t, r.ends("true", protocol.EventSessionCompleted), "half.txt mine.txt more.txt", "", "half.txt mine.txt more.txt", "")
}

// The owner is resolving a merge. What a turn changes meanwhile is known all the
// same, and is checked once he is through with it.
func TestATurnInTheMiddleOfAMerge(t *testing.T) {
	t.Parallel()
	r, git := newHostedRig(t)
	as := []string{"-c", "user.name=t", "-c", "user.email=t@t"}
	git("branch", "other")
	put(t, r.repo, "both.txt", "here\n")
	git("add", ".")
	git(append(as, "commit", "-qm", "here")...)
	git("checkout", "-q", "other")
	put(t, r.repo, "both.txt", "there\n")
	git("add", ".")
	git(append(as, "commit", "-qm", "there")...)
	git("checkout", "-q", "main")
	merge := exec.CommandContext(t.Context(), "git", append(append([]string{"-C", r.repo}, as...), "merge", "-q", "other")...)
	if out, err := merge.CombinedOutput(); err == nil {
		t.Fatalf("no conflict: %s", out)
	}
	got := r.ends("echo two >> 账单.md", protocol.EventSessionCompleted)
	wantReport(t, got, "both.txt", "账单.md", "both.txt 账单.md", "")

	r.d.grant.AcceptanceTests = ""
	job := func() protocol.ProjectResult {
		now, err := r.d.lookAt(t.Context(), r.repo, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return jobEnds(t, r.d, protocol.ProjectJob{ID: domain.NewID("job"), Step: "check", Check: "go-test", Finish: "commit", Change: *now.Change, Paths: []string{"账单.md"}})
	}
	if res := job(); res.Status != "review" || !strings.Contains(res.Summary, "还没解决的冲突") {
		t.Fatalf("%+v", res)
	}
	put(t, r.repo, "both.txt", "both\n")
	git("add", "both.txt")
	if res := job(); strings.Contains(res.Summary, "冲突") { // there is no go.mod for the check itself
		t.Fatalf("%+v", res)
	}
}

// Git failed just when a turn had ended. Whoever is asked first says what that one
// did, and nobody says it twice.
func TestAChangeThatCouldNotBeToldIsToldOnce(t *testing.T) {
	t.Parallel()
	r, _ := newHostedRig(t)
	silent := func(edit string) {
		was, err := r.d.observe(t.Context(), r.repo, "ses", "")
		if err != nil {
			t.Fatal(err)
		}
		r.ends(edit, protocol.EventSessionCompleted)
		if err := r.d.journal.tellLater(t.Context(), "ses", was); err != nil { // as it was during that turn
			t.Fatal(err)
		}
		for { // until that turn is all over
			r.d.mu.Lock()
			if _, on := r.d.access["ses"]; !on {
				break
			}
			r.d.mu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
		r.d.access["ses"] = sessionAccess{change: was}
		r.d.mu.Unlock()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if out := r.d.endPayload(ctx, "ses", map[string]any{}); len(out) != 1 || out["project_error"] == "" {
			t.Fatalf("%v", out)
		}
		r.d.mu.Lock()
		delete(r.d.access, "ses")
		r.d.mu.Unlock()
	}
	silent("echo x > a.txt")
	wantReport(t, r.ends("echo x > b.txt", protocol.EventSessionCompleted), "a.txt", "a.txt b.txt", "a.txt b.txt", "")
	silent("echo x > c.txt")
	wantReport(t, r.probe(protocol.ProbeChanges, "ses").ProjectReport, "a.txt b.txt", "c.txt", "a.txt b.txt c.txt", "")
	wantReport(t, r.ends("true", protocol.EventSessionCompleted), "a.txt b.txt c.txt", "", "a.txt b.txt c.txt", "")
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

// A repository inside the checkout, which a turn has cloned there. The cheap look
// goes by the same name as the full one, or it would miss it every minute.
func TestARepositoryInsideHasOneName(t *testing.T) {
	t.Parallel()
	r, _ := newHostedRig(t)
	got := r.ends("git init -q sub; echo x > sub/x; git -C sub add x; git -C sub -c user.name=t -c user.email=t@t commit -qm x", protocol.EventSessionCompleted)
	wantReport(t, got, "", "sub", "sub", "")
	if light := r.probe(protocol.ProbeStatus, "").Files; !slices.Equal(light.Left, got.Files.Left) {
		t.Fatalf("%q, and at the end of the turn %q", light.Left, got.Files.Left)
	}
}

// Between two turns the owner writes to a file that the first one has changed. What
// is in it tells, even if git has long thrown away the snapshots.
func TestTheDeviceSaysWhatIsInTheFiles(t *testing.T) {
	t.Parallel()
	r, _ := newHostedRig(t)
	was := r.ends("echo two >> 账单.md; echo x > new.txt", protocol.EventSessionCompleted)
	quiet := r.ends("true", protocol.EventSessionCompleted)
	if !maps.Equal(quiet.Files.FoundAs, was.Files.LeftAs) || len(was.Files.LeftAs) != 2 || len(was.Files.FoundAs) != 0 {
		t.Fatalf("%v, and left %v", quiet.Files.FoundAs, was.Files.LeftAs)
	}
	put(t, r.repo, "账单.md", "by hand\n")
	put(t, r.repo, "mine.txt", "by hand\n")
	next := r.ends("echo three >> 账单.md", protocol.EventSessionCompleted).Files
	if next.FoundAs["账单.md"] == was.Files.LeftAs["账单.md"] || next.FoundAs["new.txt"] != was.Files.LeftAs["new.txt"] || next.FoundAs["账单.md"] == next.LeftAs["账单.md"] {
		t.Fatalf("found %v, left %v, and before %v", next.FoundAs, next.LeftAs, was.Files.LeftAs)
	}
}

// Files are committed by whoever is quicker. The device knows the commits that a
// check of Alex's has made, also when the owner has gone on from there.
func TestTheDeviceSaysWhoCommittedAFile(t *testing.T) {
	d, repo := testCheckRepo(t)
	d.grant.AcceptanceTests = ""
	git := func(args ...string) string {
		t.Helper()
		out, err := gitRun(t.Context(), repo, append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	base := git("rev-parse", "HEAD")
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go"} {
		put(t, repo, name, "package check\n")
	}
	git("add", "c.go")
	git("commit", "-qm", "his own")
	q := changeNow(t, d, repo)
	q.Paths, q.Title = []string{"a.go", "b.go"}, "把计算挪到自己的文件，不是 job_00000000000000000000000000\n第二行"
	for _, q.Step = range []string{"check", "integrate"} {
		if r := jobEnds(t, d, q); r.Status != "passed" {
			t.Fatalf("%+v", r)
		}
	}
	put(t, repo, "b.go", "package check\n\n// more\n")
	git("commit", "-qam", "more of his")
	got, err := d.lookAt(t.Context(), repo, "", base)
	if want := map[string]string{"a.go": q.ID, "b.go": "", "c.go": ""}; err != nil || !maps.Equal(got.Files.Later, want) {
		t.Fatalf("%v %v", got.Files, err)
	}
	// Before 2026-12-25 the job was in the first line and nothing else was said.
	put(t, repo, "d.go", "package check\n\n// more\n")
	const old = "job_01MAMZMAVG3GYS075XKX0F7VDC"
	git("add", "d.go")
	git("-c", "user.name=Alex", "-c", "user.email="+ownAddress, "commit", "-qm", "Apply verified project changes ("+old+")")
	if got, err = d.lookAt(t.Context(), repo, "", base); err != nil || got.Files.Later["d.go"] != old || got.Files.Later["a.go"] != q.ID {
		t.Fatalf("%v %v", got.Files, err)
	}
	recent, err := d.projectProbe(t.Context(), protocol.ProjectProbe{Repository: repo, Kind: protocol.ProbeRecent})
	if want := []string{"more of his", "把计算挪到自己的文件，不是 job_00000000000000000000000000 第二行", "his own", "baseline"}; err != nil || !slices.Equal(recent.Recent, want) {
		t.Fatalf("%q %v", recent.Recent, err)
	}
}

// A commit is the owner's, made by Alex. It says what was changed, and which job that
// was comes last. Without a name of his Alex signs for both.
func TestACommitSaysWhoseItIsAndWhatFor(t *testing.T) {
	const alex = "Alex <" + ownAddress + ">"
	for name, c := range map[string]struct {
		user, email, title string
		author, subject    string
	}{
		"他有署名":    {"Qi Fan", "qi@home.example", "按钮改大", "Qi Fan <qi@home.example>", "按钮改大"},
		"只有名字":    {"Qi Fan", "", "按钮改大", alex, "按钮改大"},
		"没有署名":    {"", "", "按钮改大", alex, "按钮改大"},
		"旧版的 Hub": {"Qi Fan", "qi@home.example", "", "Qi Fan <qi@home.example>", "Apply verified project changes"},
	} {
		t.Run(name, func(t *testing.T) {
			none := filepath.Join(t.TempDir(), "none") // what this machine is set to is not his here
			t.Setenv("GIT_CONFIG_GLOBAL", none)
			t.Setenv("GIT_CONFIG_SYSTEM", none)
			d, repo := testCheckRepo(t)
			d.grant.AcceptanceTests = ""
			for key, value := range map[string]string{"user.name": c.user, "user.email": c.email} {
				_, _ = gitRun(t.Context(), repo, "config", "--unset", key)
				if value != "" {
					sh(t, repo, "git config "+key+" '"+value+"'")
				}
			}
			put(t, repo, "a.go", "package check\n")
			q := changeNow(t, d, repo)
			q.Title = c.title
			for _, q.Step = range []string{"check", "integrate"} {
				if r := jobEnds(t, d, q); r.Status != "passed" {
					t.Fatalf("%+v", r)
				}
			}
			got, err := gitRun(t.Context(), repo, "log", "-1", "--format=%an <%ae>%n%cn <%ce>%n%B")
			if want := c.author + "\n" + alex + "\n" + c.subject + "\n\nAlex-Job: " + q.ID; err != nil || strings.TrimSpace(got) != want {
				t.Fatalf("%q, want %q (%v)", got, want, err)
			}
		})
	}
}

// Git cannot take a snapshot of every directory. Then the device passes on the
// reason, at the end of a turn and when it is asked.
func TestTheDeviceSaysWhyItCannotTell(t *testing.T) {
	t.Parallel()
	const script, want = "echo x > secret; chmod 000 secret", `open("secret"): Permission denied`
	r, _ := newHostedRig(t)
	if got := r.ends(script, protocol.EventSessionCompleted); got.Change != nil || got.Files != nil || got.Why != want {
		t.Errorf("%+v", got)
	}
	msg := r.reply(r.send(protocol.MethodProjectProbe, protocol.ProjectProbe{Repository: r.repo, Kind: protocol.ProbeChanges}))
	if msg.Error == nil || msg.Error.Message != want || msg.Error.Ours {
		t.Errorf("%+v", msg.Error)
	}
	r.begin("true", hosted(r))
	if kind, raw := r.event(protocol.EventSessionCompleted, protocol.EventSessionError); kind != protocol.EventSessionError || !strings.Contains(fmt.Sprint(raw["message"]), "这一轮没有开始，原因是「"+want+"」") {
		t.Errorf("%s %v", kind, raw)
	}
}

// Git has no way to tell of a repository inside that has no commit yet, and that is
// no reason not to tell of the rest.
func TestARepositoryInsideWithNoCommit(t *testing.T) {
	t.Parallel()
	r, _ := newHostedRig(t)
	wantReport(t, r.ends("git init -q sub; echo x > sub/x; echo y > y.txt", protocol.EventSessionCompleted), "", "y.txt", "y.txt", "")
	wantReport(t, r.ends("true", protocol.EventSessionCompleted), "y.txt", "", "y.txt", "")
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
	if err := os.Symlink("keep.go", filepath.Join(repo, "way")); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "more")
	if err := os.Remove(filepath.Join(repo, "old.go")); err != nil {
		t.Fatal(err)
	}
	put(t, repo, "keep.go", "package check\n\n// first\n")
	git("add", "keep.go")
	put(t, repo, "keep.go", "package check\n\n// first\n// second\n")

	if err := os.Symlink("result.go", filepath.Join(repo, "also.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "way")); err != nil {
		t.Fatal(err)
	}
	r := jobEnds(t, d, changeNow(t, d, repo))
	if r.Status != "review" || !slices.Equal(r.Ask, []string{"also.go", "way"}) || !r.Named || r.Summary != "also.go 是个链接，不是普通文件；way 原来或现在是链接、子仓库" {
		t.Fatalf("the links went by, or it asks about a deletion: %+v", r)
	}
	if err := os.Remove(filepath.Join(repo, "also.go")); err != nil {
		t.Fatal(err)
	}
	r = jobEnds(t, d, changeNow(t, d, repo, "way"))
	if r.Status != "review" || !slices.Equal(r.Ask, []string{"keep.go"}) {
		t.Fatalf("what is staged in part went by: %+v", r)
	}
	for _, name := range []string{".env", "prod.env"} {
		put(t, repo, name, "TOKEN=x\n")
		if r = jobEnds(t, d, changeNow(t, d, repo, "way", "keep.go", name)); r.Status != "review" || len(r.Ask) != 0 || !strings.Contains(r.Summary, name+" 可能是凭据") {
			t.Fatalf("credentials can be agreed to: %+v", r)
		}
		if err := os.Remove(filepath.Join(repo, name)); err != nil {
			t.Fatal(err)
		}
	}
	q := changeNow(t, d, repo, "way", "keep.go")
	if r = jobEnds(t, d, q); r.Status != "passed" {
		t.Fatalf("%+v", r)
	}
	q.Step = "integrate"
	if r = jobEnds(t, d, q); r.Status != "passed" || git("rev-parse", "HEAD") != r.Commit || git("status", "--porcelain") != "" {
		t.Fatalf("%+v %s", r, git("status", "--porcelain"))
	}
}

// A file goes by its name. What is only about credentials is committed like the rest.
func TestTheNamesOfCredentials(t *testing.T) {
	for _, name := range []string{".env", ".env.local", ".env.example.local", ".envrc", "prod.env", "deploy/Staging.env", "credentials", "credentials.json", "aws/credentials.csv", "client_secret_1.apps.googleusercontent.com.json",
		"id_rsa", "id_ecdsa", "id_ed25519", "ca/server.pem", "tls.key", "sign.p12", "sign.pfx", "login.ppk", "all.kdbx", ".gitmodules", ".codex/config.toml", ".claude/settings.json"} {
		if !Private(name) {
			t.Errorf("%s goes by", name)
		}
	}
	for _, name := range []string{"example.env", "deploy/app.sample.env", ".env.example", "web/.env.local.example", ".env.sample", "env.go", "environment.ts", "vite-env.d.ts", "credentials.go", "credentials_test.go", "docs/credentials.md", "credentials.yml.enc", "client_secret.go",
		"id_rsa.pub", "id_rsa.go", "tokens.json", "secrets.go", "keys.json", "monkey", "keyboard.tsx", "pem.go", ".gitignore", ".github/workflows/ci.yml", "package.json"} {
		if Private(name) {
			t.Errorf("%s is held back", name)
		}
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

// Another conversation has gone on in the same files, before the check or during it. What
// is committed is what was recorded, and the rest stays where it is. That goes for what
// the Hub knows of and for nothing else.
func TestAJobIsAboutWhatWasRecorded(t *testing.T) {
	const own, theirs, later = "package check\n\n// own\n", "package check\n\n// own\n\n// theirs\n", "package check\n\n// own\n\n// later\n"
	for _, step := range []string{"check", "integrate"} {
		t.Run(step, func(t *testing.T) {
			d, repo := testCheckRepo(t)
			d.grant.AcceptanceTests = ""
			git := func(args ...string) string {
				t.Helper()
				out, err := gitRun(t.Context(), repo, args...)
				if err != nil {
					t.Fatal(err)
				}
				return strings.TrimSpace(out)
			}
			put(t, repo, "more.go", own)
			put(t, repo, "gone.go", own)
			q := changeNow(t, d, repo)
			wrote := func(text string) (over map[string]string) {
				t.Helper()
				put(t, repo, "more.go", text)
				r, err := d.lookAt(t.Context(), repo, "", "")
				if err != nil {
					t.Fatal(err)
				}
				return map[string]string{"more.go": r.Files.LeftAs["more.go"]}
			}
			if step == "integrate" {
				if r := jobEnds(t, d, q); r.Status != "passed" {
					t.Fatalf("%+v", r)
				}
			}
			known := wrote(theirs)
			fails := func(why string, over map[string]string) {
				t.Helper()
				if step == "integrate" { // what comes to nothing is not asked twice
					return
				}
				q := q
				q.ID, q.Step, q.Over = domain.NewID("job"), step, over
				if r := jobEnds(t, d, q); r.Status != "moved" {
					t.Fatalf("%s: %+v", why, r)
				}
			}
			fails("nobody knows who that was", nil)
			fails("it is another file", map[string]string{"gone.go": known["more.go"]})
			wrote(later)
			fails("somebody has written to it once more", known)
			wrote(theirs)
			if err := os.Remove(filepath.Join(repo, "gone.go")); err != nil {
				t.Fatal(err)
			}
			fails("he has thrown a file of it away", known)
			put(t, repo, "gone.go", own)

			q.Over = known
			for _, q.Step = range []string{"check", "integrate"} {
				if r := jobEnds(t, d, q); r.Status != "passed" {
					t.Fatalf("%s: %+v", q.Step, r)
				}
			}
			if got := git("show", "HEAD:more.go") + "\n"; got != own {
				t.Errorf("committed %q", got)
			}
			if raw, err := os.ReadFile(filepath.Join(repo, "more.go")); err != nil || string(raw) != theirs || git("status", "--porcelain") != "M more.go" || git("diff", "--cached", "--name-only") != "" {
				t.Errorf("left %q: %q %v", git("status", "--porcelain"), raw, err)
			}
			now, err := d.lookAt(t.Context(), repo, "", "")
			if err != nil || now.Files.LeftAs["more.go"] != known["more.go"] || now.Files.BaseAs["more.go"] != contentIn(t, d, repo, own) {
				t.Errorf("%+v %v", now.Files, err)
			}
		})
	}
}

// contentIn is how the device calls a file with this text.
func contentIn(t *testing.T, d *Daemon, repo, text string) string {
	t.Helper()
	put(t, repo, "like.go", text)
	r, err := d.lookAt(t.Context(), repo, "", "")
	if err != nil || r.Files.BaseAs["like.go"] != "none" {
		t.Fatalf("%+v %v", r.Files, err)
	}
	return r.Files.LeftAs["like.go"]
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
