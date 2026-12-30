package node

import (
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// A conversation can wait until a commit is in a branch. It counts what the remote of
// the repository has that the commit was made in, for others push there as well. That
// can be any repository on this device, not only the one it looks after.

const (
	originFresh = 30 * time.Second // several waits look at the same branch
	originTime  = 5 * time.Minute
	originKept  = 7 * 24 * time.Hour
)

var (
	errStillAsking = say.Errorf("还在向远端核对，下次检查再看")
	errNoBranchYet = say.Errorf("远端还没有这个分支")
)

// originLook is one look at a branch of a remote, which can take longer than the
// question that it was begun for.
type originLook struct {
	began time.Time
	done  chan struct{}
	err   error
}

func (l *originLook) over() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// repositoryOf is where the repository of a directory is. A worktree that belongs to it
// may be gone by the time the commit gets where it is waited for.
func repositoryOf(ctx context.Context, dir string) string {
	shared, err := gitRun(ctx, inHome(dir), "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return ""
	}
	at := strings.TrimSpace(shared)
	if filepath.Base(at) == ".git" {
		at = filepath.Dir(at)
	}
	if at, err = filepath.EvalSymlinks(at); err != nil {
		return ""
	}
	return at
}

// mayLookIn keeps a look for a commit within the directories this device was opened for.
// A grant that leaves turns in full access anywhere does not hold this back either.
func (d *Daemon) mayLookIn(repo string) error {
	switch g := d.grant; {
	case g == nil:
	case repo == g.Checkout:
		return nil
	case !g.FullAccess && withinProjectRoot(append(d.grantRoots(), g.Scratch), repo) == "":
		return errNotOpened
	}
	return d.opened(repo)
}

// mayAskRemote is for a grant that keeps turns off the network: what they write into a
// repository must not have the device go there for them.
func (d *Daemon) mayAskRemote() bool {
	return d.grant == nil || !validStage(d.grant) && (d.grant.FullAccess || d.grant.ChatNetwork)
}

// onRemote is where a branch is that somebody else can push to.
func onRemote(ref string) (remote, branch string) {
	if rest, ok := strings.CutPrefix(ref, "refs/remotes/"); ok {
		remote, branch, _ = strings.Cut(rest, "/")
		return remote, branch
	}
	return "origin", strings.TrimPrefix(ref, "refs/heads/")
}

func validWait(ctx context.Context, commit, branch string) error {
	if !commitID.MatchString(commit) || !strings.HasPrefix(branch, "refs/") {
		return say.Errorf("提交或分支无效")
	}
	if _, err := gitRun(ctx, string(filepath.Separator), "check-ref-format", branch); err != nil {
		return say.Errorf("分支无效")
	}
	return nil
}

func commitAt(ctx context.Context, repo, id string) (commit, subject string, err error) {
	if commit, err = gitRun(ctx, repo, "rev-parse", "--verify", id+"^{commit}"); err != nil {
		return "", "", err
	}
	commit = strings.TrimSpace(commit)
	subject, _ = gitRun(ctx, repo, "show", "-s", "--no-show-signature", "--format=%s", commit, "--")
	return commit, boundNodeField(strings.TrimSpace(subject), 384), nil
}

// locateCommit checks each allowed repository once, in the order the directories
// were supplied. A wait and a request for the diff must choose the same one.
func (d *Daemon) locateCommit(ctx context.Context, dirs []string, id string) (repo, commit, subject string, err error) {
	var looked []string
	var why error
	for _, dir := range dirs {
		repo := repositoryOf(ctx, dir)
		if repo == "" || slices.Contains(looked, repo) {
			continue
		}
		if err := d.mayLookIn(repo); err != nil {
			why = cmp.Or(why, say.Errorf("%s：%w", repo, err))
			continue
		}
		looked = append(looked, repo)
		if commit, subject, err := commitAt(ctx, repo, id); err == nil {
			return repo, commit, subject, nil
		}
	}
	if ctx.Err() != nil {
		return "", "", "", say.Errorf("设备没来得及找到这个提交")
	}
	if len(looked) > 0 {
		return "", "", "", say.Errorf("%s 里没有提交 %s", strings.Join(looked, say.T("、")), id)
	}
	return "", "", "", cmp.Or(why, say.Errorf("%s 不在 Git 仓库里", strings.Join(dirs[:min(3, len(dirs))], say.T("、"))))
}

// findCommit finds the repository to look at among the directories somebody worked in:
// the first that has the commit. It refuses what would be waited for in vain.
func (d *Daemon) findCommit(ctx context.Context) func(protocol.CommitQuery) (any, error) {
	return func(q protocol.CommitQuery) (any, error) {
		ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
		defer cancel()
		if err := validWait(ctx, q.Commit, q.Branch); err != nil {
			return nil, err
		}
		repo, _, subject, err := d.locateCommit(ctx, q.Dirs, q.Commit)
		if err != nil {
			return nil, err
		}
		if err := d.canArrive(ctx, repo, q.Branch); err != nil {
			return nil, err
		}
		return protocol.CommitPlace{Repository: repo, Subject: subject}, nil
	}
}

// canArrive refuses a branch that a commit is never seen in: there is no remote to look
// at, or this device does not get through to it. One that is not there yet may be pushed.
func (d *Daemon) canArrive(ctx context.Context, repo, ref string) error {
	if _, err := rev(ctx, repo, ref); err == nil && strings.HasPrefix(ref, "refs/heads/") {
		return nil
	}
	remote, branch := onRemote(ref)
	url, err := gitRun(ctx, repo, "remote", "get-url", remote)
	if err != nil {
		return say.Errorf("%s 没有名为 %s 的远端，本地也没有分支 %s", repo, remote, branch)
	}
	if !d.mayAskRemote() {
		return nil
	}
	_, err = d.askRemote(ctx, repo, strings.TrimSpace(url), branch, 6*time.Second)
	if err != nil && !errors.Is(err, errNoBranchYet) && !errors.Is(err, errStillAsking) {
		return say.Errorf("%s 的 %s：%w", repo, remote, err)
	}
	return nil
}

// commitIn tells whether a commit is in a branch, there or on the remote.
func (d *Daemon) commitIn(ctx context.Context, repo string, q protocol.ProjectProbe) (out protocol.ProbeResult, err error) {
	// A published batch is an immutable commit, never a moving branch.
	// Stay local, under the usual projectProbe grant. Only compare patches after
	// a conclusive ancestry check against complete local history.
	if commitID.MatchString(q.Branch) && commitID.MatchString(q.Commit) {
		if q.Name != "" {
			url, err := gitRun(ctx, repo, "remote", "get-url", "origin")
			if err != nil || !strings.EqualFold(remoteIdentity(url), q.Name) {
				return out, errors.New("release repository does not match")
			}
		}
		git := func(args ...string) (string, error) {
			return gitRun(ctx, repo, append([]string{"--no-lazy-fetch", "--no-replace-objects"}, args...)...)
		}
		resolve := func(id string) (string, error) {
			full, err := git("rev-parse", "--verify", id+"^{commit}")
			full = strings.TrimSpace(full)
			if err != nil || !strings.HasPrefix(full, strings.ToLower(id)) {
				return "", errors.New("commit unavailable")
			}
			return full, nil
		}
		commit, err := resolve(q.Commit)
		if err != nil {
			return out, err
		}
		tip, err := resolve(q.Branch)
		if err != nil {
			return out, err
		}
		_, err = git("merge-base", "--is-ancestor", commit, tip)
		if err == nil {
			out.Ready = true
			return out, nil
		}
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
			return out, err
		}
		shallow, err := git("rev-parse", "--is-shallow-repository")
		if err != nil || strings.TrimSpace(shallow) != "false" {
			return out, errors.New("incomplete commit history")
		}
		out.Ready, err = publishedPatch(ctx, repo, commit, tip)
		out.PatchChecked = err == nil
		return out, err
	}
	if err := validWait(ctx, q.Commit, q.Branch); err != nil {
		return out, err
	}
	commit, subject, err := commitAt(ctx, repo, q.Commit)
	if err != nil {
		return protocol.ProbeResult{Detail: say.T("本地尚未看到指定提交")}, nil
	}
	out.Subject = subject
	remote, branch := onRemote(q.Branch)
	url, noRemote := gitRun(ctx, repo, "remote", "get-url", remote)
	url = strings.TrimSpace(url)
	// A push by fixed path does not refresh refs/remotes/origin.
	// Only inspect the separately authorized local staging destination.
	if strings.HasPrefix(q.Branch, "refs/remotes/origin/") && d.grant != nil && validStage(d.grant) {
		if target := filepath.Join(d.grant.StagingRoot, "integration.git"); noRemote == nil && url == target {
			if real, e := filepath.EvalSymlinks(target); e != nil || real != target {
				return out, say.Errorf("演练分支位置已变化")
			}
			tip, e := rev(ctx, target, "refs/heads/"+branch)
			if e != nil {
				out.Detail = say.T("本地尚未看到指定分支")
				return out, nil
			}
			_, e = gitRun(ctx, repo, "merge-base", "--is-ancestor", commit, tip)
			out.Ready = e == nil
			return out, nil
		}
	}
	tip, err := rev(ctx, repo, q.Branch)
	if err == nil {
		if _, e := gitRun(ctx, repo, "merge-base", "--is-ancestor", commit, tip); e == nil {
			out.Ready = true
			return out, nil
		}
	}
	if noRemote != nil || !d.mayAskRemote() {
		if err != nil {
			out.Detail = say.T("本地尚未看到指定分支")
		}
		return out, nil
	}
	seen, err := d.askRemote(ctx, repo, url, branch, 2*time.Second)
	if out.Ready = seen.has(ctx, commit); err != nil && !out.Ready { // an earlier look may have brought it
		out.Detail = err.Error()
	}
	return out, nil
}

// publishedPatch runs within projectProbe's deadline. Git's cherry comparison
// also marks matches for ancestors of commit and ignores whitespace (even
// inside string literals). Recheck just the marked release-side patches
// against this exact commit, preserving whitespace. Empty commits have no ID.
func publishedPatch(ctx context.Context, repo, commit, tip string) (bool, error) {
	local := []string{"--no-lazy-fetch", "--no-replace-objects"}
	marked, err := gitRun(ctx, repo, append(local, "rev-list", "--left-only", "--cherry-mark", "--no-merges", tip+"..."+commit)...)
	if err != nil {
		return false, err
	}
	var candidates []string
	for line := range strings.Lines(marked) {
		if id, ok := strings.CutPrefix(line, "="); ok {
			candidates = append(candidates, strings.TrimSpace(id))
		}
	}
	if len(candidates) == 0 {
		return false, nil
	}
	// Stream the diffs so a large binary change doesn't have to fit in memory.
	diff := exec.CommandContext(ctx, "git", SafeGitArgs(append(local, "diff-tree", "--stdin", "--root", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", "--binary", "-p")...)...)
	diff.Dir = repo
	diff.Stdin = strings.NewReader(commit + "\n" + strings.Join(candidates, "\n") + "\n")
	pipe, err := diff.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err := diff.Start(); err != nil {
		return false, err
	}
	ids := exec.CommandContext(ctx, "git", SafeGitArgs("patch-id", "--verbatim")...)
	ids.Dir, ids.Stdin = repo, pipe
	raw, err := ids.Output()
	_ = pipe.Close()
	if err = errors.Join(err, diff.Wait()); err != nil {
		return false, err
	}
	var original string
	for line := range strings.Lines(string(raw)) {
		id, sha, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || id == "" {
			return false, errors.New("invalid patch ID")
		}
		if sha == commit {
			original = id
		} else if id == original && slices.Contains(candidates, sha) {
			return true, nil
		}
	}
	return false, nil
}

// remoteCopy is what this device knows of one branch of a remote. It is kept apart from
// the repository, which borrows it only the history: nothing the owner has there moves,
// above all not refs/remotes, which a push with --force-with-lease relies on. Nor does Git
// follow what the repository is set up with, as that can name programs to run.
type remoteCopy struct {
	dir, repo string
	objects   string // of the repository
}

const remoteTip = "refs/alex/tip"

func (r remoteCopy) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", SafeGitArgs(append([]string{"-c", "gc.auto=0", "-c", "maintenance.auto=false", "--git-dir=" + r.dir}, args...)...)...)
	adapter.StopWithTree(ctx, cmd)
	cmd.Dir = r.repo // a remote can be a path as seen from there
	cmd.Env = append(os.Environ(), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never")
	if os.Getenv("GIT_ALLOW_PROTOCOL") == "" {
		cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=file:git:http:https:ssh")
	}
	if r.objects != "" {
		cmd.Env = append(cmd.Env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+r.objects)
	}
	return cmd
}

func (r remoteCopy) has(ctx context.Context, commit string) bool {
	return r.dir != "" && r.command(ctx, "merge-base", "--is-ancestor", commit, remoteTip).Run() == nil
}

func (r remoteCopy) fetch(ctx context.Context, url, branch string) error {
	if err := os.MkdirAll(filepath.Dir(r.dir), 0o700); err != nil {
		return err
	}
	if out, err := r.command(ctx, "init", "-q", "--bare").CombinedOutput(); err != nil {
		return failed("init", err, out)
	}
	now := time.Now()
	_ = os.Chtimes(r.dir, now, now)
	args := []string{"fetch", "-q", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules"}
	if r.objects == "" {
		args = append(args, "--depth=1000")
	}
	out, err := r.command(ctx, append(args, "--", url, "+refs/heads/"+branch+":"+remoteTip)...).CombinedOutput()
	switch {
	case err == nil:
		return nil
	case strings.Contains(string(out), "couldn't find remote ref"):
		return errNoBranchYet
	}
	_ = os.RemoveAll(r.dir) // or a copy that broke would stay so
	Log.Printf("cannot fetch %s for %s: %v", branch, r.repo, strings.ReplaceAll(failed("fetch", err, out).Error(), url, "the remote"))
	return say.Errorf("连不上远端，拿不到分支 %s", branch)
}

// askRemote brings what a branch of a remote is at, and waits for that no longer than it
// may. A look goes on by itself, so the next question has its result.
func (d *Daemon) askRemote(ctx context.Context, repo, url, branch string, wait time.Duration) (remoteCopy, error) {
	key := domain.ComputeHash(repo, url, branch)[:32]
	copies := filepath.Join(d.cfg.NodeDir, "remotes")
	r := remoteCopy{dir: filepath.Join(copies, key), repo: repo}
	if shallow, err := gitRun(ctx, repo, "rev-parse", "--is-shallow-repository"); err != nil || strings.TrimSpace(shallow) != "true" { // whose history has holes
		objects, err := gitRun(ctx, repo, "rev-parse", "--path-format=absolute", "--git-path", "objects")
		if err != nil {
			return remoteCopy{}, err
		}
		r.objects = strings.TrimSpace(objects)
	}
	d.originsMu.Lock()
	look := d.origins[key]
	if look == nil || look.over() && time.Since(look.began) > originFresh {
		if d.origins == nil {
			d.origins = map[string]*originLook{}
			dropOldCopies(copies)
		}
		look = &originLook{began: time.Now(), done: make(chan struct{})}
		d.origins[key] = look
		go func(ctx context.Context) {
			ctx, cancel := context.WithTimeout(ctx, originTime)
			defer cancel()
			defer close(look.done)
			look.err = r.fetch(ctx, url, branch)
		}(context.WithoutCancel(ctx))
	}
	d.originsMu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-look.done:
		return r, look.err
	case <-timer.C:
	case <-ctx.Done():
	}
	return r, errStillAsking
}

// dropOldCopies clears away what no wait has looked at for days.
func dropOldCopies(dir string) {
	list, _ := os.ReadDir(dir)
	for _, one := range list {
		if info, err := one.Info(); err == nil && time.Since(info.ModTime()) > originKept {
			_ = os.RemoveAll(filepath.Join(dir, one.Name()))
		}
	}
}
