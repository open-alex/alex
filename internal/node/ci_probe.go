package node

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// A conversation can wait for the CI of the commit it works on, whether Alex looks after
// a project there or not. The one question asked is built in and only reads. It goes
// through the GitHub CLI of this device, so Alex needs no credentials of its own.

var (
	// Where gh is looked for besides PATH, which a service has little of.
	toolDirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}

	hostName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	repoPart = regexp.MustCompile(`^[a-zA-Z0-9_.][a-zA-Z0-9_.-]*$`)
)

// The rollup is the mark that GitHub shows next to a commit. Jobs that wait for others are
// not in it until they begin, so the runs of the workflows are asked for as well.
const ciQuestion = `query($owner:String!,$name:String!,$commit:GitObjectID!,$flows:String!){repository(owner:$owner,name:$name){` +
	`commit:object(oid:$commit){...on Commit{statusCheckRollup{state} checkSuites(first:100){nodes{status conclusion workflowRun{event}}}}}` +
	`flows:object(expression:$flows){...on Tree{entries{name}}}}}`

type ciAnswer struct {
	Data struct {
		Repository *struct {
			Commit *struct {
				StatusCheckRollup *struct{ State string }
				CheckSuites       struct {
					Nodes []struct {
						Status, Conclusion string
						WorkflowRun        *struct{ Event string }
					}
				}
			}
			Flows *struct{ Entries []struct{ Name string } }
		}
	}
}

type ciLook struct {
	protocol.ProbeResult
	pushed bool // the host has the commit
	comes  bool // there is a check, or something that starts one
}

// hostedAt reads where a repository is hosted from the address of its remote.
func hostedAt(remote string) (host, owner, name string, ok bool) {
	path := ""
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if at, rest, scp := strings.Cut(remote, ":"); scp && !strings.Contains(at, "/") && !strings.HasPrefix(rest, "//") { // git@host:owner/name
		host, path = at[strings.LastIndex(at, "@")+1:], rest
	}
	if host = strings.ToLower(host); host == "ssh.github.com" || host == "www.github.com" {
		host = "github.com"
	}
	owner, name, _ = strings.Cut(strings.TrimSuffix(strings.Trim(path, "/"), ".git"), "/")
	return host, owner, name, hostName.MatchString(host) && repoPart.MatchString(owner) && repoPart.MatchString(name)
}

func findTool(name string) string {
	if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
		return path
	}
	for _, dir := range toolDirs {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return filepath.Join(dir, name)
		}
	}
	return ""
}

// ghCommand asks nothing back. The address of a remote is in the hands of whoever writes
// to the repository, so a token that gh would send to any host at all is left out.
func ghCommand(ctx context.Context, gh string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, gh, args...)
	adapter.StopWithTree(ctx, cmd)
	cmd.Dir = string(filepath.Separator)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return slices.Contains([]string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST", "GH_REPO", "GH_DEBUG", "DEBUG"}, key)
	})
	cmd.Env = append(cmd.Env, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
	return cmd
}

// lookAtCI asks the host of a repository how the CI of a commit went.
func (d *Daemon) lookAtCI(ctx context.Context, repo, commit string) (look ciLook, err error) {
	if !d.mayAskRemote() {
		return look, say.Errorf("这台设备的设置不让 Alex 连网，查不了 CI")
	}
	remote, err := gitRun(ctx, repo, "remote", "get-url", "origin")
	if err != nil {
		return look, say.Errorf("%s 没有名为 origin 的远端，查不了 CI", repo)
	}
	host, owner, name, ok := hostedAt(strings.TrimSpace(remote))
	if !ok {
		return look, say.Errorf("%s 的远端不是代码托管网站上的仓库，查不了 CI", repo)
	}
	gh := findTool("gh")
	if gh == "" {
		return look, say.Errorf("这台设备没有安装 GitHub CLI（gh），查不了 CI。装好并运行 gh auth login 以后再登记")
	}
	notIn := say.Errorf("这台设备上的 gh 没有登录 %s，查不了 CI。在设备上运行 gh auth login 以后再登记", host)
	if err := ghCommand(ctx, gh, "auth", "token", "--hostname", host).Run(); err != nil { // what it prints is dropped
		if ctx.Err() != nil {
			return look, ctx.Err()
		}
		return look, notIn
	}
	var said strings.Builder
	cmd := ghCommand(ctx, gh, "api", "graphql", "--hostname", host, "-f", "query="+ciQuestion,
		"-f", "owner="+owner, "-f", "name="+name, "-f", "commit="+commit, "-f", "flows="+commit+":.github/workflows")
	cmd.Stderr = &said
	raw, err := cmd.Output()
	var got ciAnswer
	bad := json.Unmarshal(raw, &got)
	at := owner + "/" + name
	switch {
	case ctx.Err() != nil:
		return look, ctx.Err()
	case strings.Contains(said.String(), "HTTP 401"):
		return look, notIn
	case strings.Contains(string(raw), `"NOT_FOUND"`):
		return look, say.Errorf("%s 上没有仓库 %s，或者 gh 登录的账号看不到它", host, at)
	case err != nil || bad != nil || got.Data.Repository == nil:
		Log.Printf("cannot read the CI of %s: %v %s", at, cmp.Or(err, bad), boundNodeField(said.String(), 300))
		return look, say.Errorf("没能从 %s 查到 %s 的 CI", host, at)
	}
	look.read(got, at, commit[:9])
	return look, nil
}

func (l *ciLook) read(got ciAnswer, at, short string) {
	there := got.Data.Repository.Commit
	if l.pushed = there != nil; !l.pushed {
		l.Detail = say.T("%s 上还没有提交 %s", at, short)
		return
	}
	state, runs, broke := "", false, false
	if there.StatusCheckRollup != nil {
		state = there.StatusCheckRollup.State
	}
	for _, s := range there.CheckSuites.Nodes {
		// An app may never finish the suite it is given, and a schedule runs on whatever
		// commit is the last one.
		if s.WorkflowRun == nil || !slices.Contains([]string{"push", "pull_request", "pull_request_target", "merge_group"}, s.WorkflowRun.Event) {
			continue
		}
		runs = runs || s.Status != "COMPLETED"
		broke = broke || s.Conclusion == "STARTUP_FAILURE" // it has no jobs to show for it
	}
	l.comes = state != "" || runs || broke || got.Data.Repository.Flows != nil && len(got.Data.Repository.Flows.Entries) > 0
	switch {
	case state == "FAILURE" || state == "ERROR" || broke:
		l.Failed, l.Detail = true, say.T("%s 的 CI 没有通过 · %s", at, short)
	case state == "SUCCESS" && !runs:
		l.Ready, l.Detail = true, say.T("%s 的 CI 已通过 · %s", at, short)
	case state == "" && !runs:
		l.Idle, l.Detail = true, say.T("%s 的 CI 还没有开始 · %s", at, short)
	default:
		l.Detail = say.T("%s 的 CI 还在运行 · %s", at, short)
	}
}

// findCI finds the commit whose CI is waited for: what is checked out in the first of the
// directories that is in a repository. It refuses what would be waited for in vain.
func (d *Daemon) findCI(ctx context.Context) func(protocol.CIQuery) (any, error) {
	return func(q protocol.CIQuery) (any, error) {
		ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
		defer cancel()
		for _, dir := range q.Dirs {
			repo := repositoryOf(ctx, dir)
			if repo == "" {
				continue
			}
			if err := d.mayLookIn(repo); err != nil { // the next one would be about something else
				return nil, say.Errorf("%s：%w", repo, err)
			}
			if d.grant != nil && repo == d.grant.Checkout && len(d.grant.Probes[protocol.CheckCI]) > 0 {
				return protocol.CIPlace{Repository: repo}, nil
			}
			commit, subject, err := commitAt(ctx, inHome(dir), "HEAD")
			if err != nil || !gitID.MatchString(commit) {
				return nil, say.Errorf("%s 还没有提交，没有 CI 可等", repo)
			}
			look, err := d.lookAtCI(ctx, repo, commit)
			switch {
			case errors.Is(err, context.DeadlineExceeded):
				return nil, say.Errorf("设备没来得及查到 CI")
			case err != nil:
				return nil, err
			case !look.pushed:
				return nil, say.Errorf("%s。先推上去再登记", look.Detail)
			case look.Failed:
				return nil, say.Errorf("%s。修好并推上去，或者重跑以后再登记", look.Detail)
			case !look.comes:
				return nil, say.Errorf("%s 的提交 %s 没有任何 CI 检查，仓库里也没有 GitHub Actions 配置", repo, commit[:9])
			}
			return protocol.CIPlace{Repository: repo, Commit: commit, Subject: subject}, nil
		}
		if ctx.Err() != nil {
			return nil, say.Errorf("设备没来得及查到 CI")
		}
		return nil, say.Errorf("%s 不在 Git 仓库里", strings.Join(q.Dirs[:min(3, len(q.Dirs))], say.T("、")))
	}
}
