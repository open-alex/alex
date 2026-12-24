package node

import (
	"cmp"
	"context"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// How a commit of Alex's own is found again, and which job made it. The last line of
// it says that. Before 2026-12-25 the first and only one did.
const (
	ownName    = "Alex"
	ownAddress = "alex@local"
	jobLine    = "Alex-Job: "
	untitled   = "Apply verified project changes"
)

var jobInside = regexp.MustCompile(`job_[0-9A-HJKMNP-TV-Z]{26}`)

// gitUser is the name and the address that the owner's commits in dir carry. One that
// is not set is empty.
func gitUser(ctx context.Context, dir string) (who [2]string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for i, key := range []string{"user.name", "user.email"} {
		value, err := gitRun(ctx, dir, "config", "--get", key)
		if value = strings.TrimSpace(value); err == nil && !strings.ContainsAny(value, "\r\n") {
			who[i] = value
		}
	}
	return who
}

// commitTree makes the commit that is checked. The change is the owner's, who asked for
// it, and Alex only commits it. An older Hub does not say what it does.
func commitTree(ctx context.Context, q protocol.ProjectJob, tree, home string) (string, error) {
	who := gitUser(ctx, q.Change.Repository)
	if who[0] == "" || who[1] == "" {
		who = [2]string{ownName, ownAddress}
	}
	title := cmp.Or(oneLine(q.Title), untitled)
	child := exec.CommandContext(ctx, "git", SafeGitArgs("-C", q.Change.Repository, "commit-tree", tree, "-p", q.Change.Base, "-m", title, "-m", jobLine+q.ID)...)
	child.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_AUTHOR_NAME=" + who[0], "GIT_AUTHOR_EMAIL=" + who[1], "GIT_COMMITTER_NAME=" + ownName, "GIT_COMMITTER_EMAIL=" + ownAddress}
	b, err := child.Output()
	return strings.TrimSpace(string(b)), err
}

// committedBy says for each file that was committed since which job of Alex's did it,
// or nothing if somebody else did, or has written to it after that.
func committedBy(ctx context.Context, g gitDir, since, head string, files []string) map[string]string {
	by := map[string]string{}
	for _, name := range files[:min(maxNamedFiles, len(files))] {
		by[name] = ""
	}
	log, _ := g.run(ctx, "log", "--no-show-signature", "--max-count=50", "--committer=<"+ownAddress+">", "--format=%x00%H %B", since+".."+head)
	for entry := range strings.SplitSeq(log, "\x00") {
		commit, text, _ := strings.Cut(strings.TrimSpace(entry), " ")
		jobs := jobInside.FindAllString(text, -1)
		if len(jobs) == 0 {
			continue
		}
		made, err := names(ctx, g, commit+"^", commit)
		if err != nil {
			continue
		}
		if after, err := names(ctx, g, commit, head); err == nil {
			for _, name := range made {
				if by[name] == "" && !slices.Contains(after, name) {
					by[name] = jobs[len(jobs)-1]
				}
			}
		}
	}
	return by
}

// recentCommits is the first lines of the last commits, without those that only name a
// job.
func recentCommits(ctx context.Context, repo string) (titles []string, err error) {
	log, err := gitRun(ctx, repo, "log", "--no-show-signature", "--no-merges", "--max-count=30", "--format=%s", "HEAD")
	for line := range strings.Lines(log) {
		if line = oneLine(line); line != "" && !strings.HasPrefix(line, untitled) && len(titles) < 8 {
			titles = append(titles, line)
		}
	}
	return titles, err
}

func oneLine(text string) string {
	line := []rune(strings.Join(strings.Fields(text), " "))
	return string(line[:min(120, len(line))])
}
