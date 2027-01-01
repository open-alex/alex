package node

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const maxCommitDiff = 200 << 10

// commitFacts tells what a commit changed, from the first of the directories whose
// repository has it. A merge counts as what it brought to the branch it went into.
func (d *Daemon) commitFacts(ctx context.Context) func(protocol.CommitAsk) (any, error) {
	return func(q protocol.CommitAsk) (any, error) {
		ctx, cancel := context.WithTimeout(ctx, 9*time.Second)
		defer cancel()
		if !commitID.MatchString(q.Commit) {
			return nil, say.Errorf("提交或分支无效")
		}
		repo, commit, subject, err := d.locateCommit(ctx, q.Dirs, q.Commit)
		if err != nil {
			return nil, err
		}
		out := protocol.CommitFacts{Repository: repo, Commit: commit, Subject: subject}
		lines, err := gitRun(ctx, repo, "show", "--no-show-signature", "--no-ext-diff", "--no-renames", "--first-parent", "-m", "--numstat", "-z", "--format=", commit, "--")
		if err != nil {
			return nil, err
		}
		for line := range strings.SplitSeq(lines, "\x00") {
			parts := strings.SplitN(strings.TrimLeft(line, "\n"), "\t", 3)
			if len(parts) != 3 {
				continue
			}
			f := protocol.TurnFile{Path: parts[2]}
			f.Added, _ = strconv.Atoi(parts[0]) // a dash for what has no lines
			f.Removed, _ = strconv.Atoi(parts[1])
			out.Count++
			out.Added += f.Added
			out.Removed += f.Removed
			if len(out.Files) < protocol.MostCommitFiles {
				out.Files = append(out.Files, f)
			}
		}
		out.Unpushed = onlyHere(ctx, repo, commit)
		if q.File != "" {
			out.Diff, err = gitRun(ctx, repo, "show", "--no-show-signature", "--no-ext-diff", "--no-textconv", "--no-renames", "--first-parent", "-m", "--format=", commit, "--", ":(top,literal)"+q.File)
			if len(out.Diff) > maxCommitDiff {
				out.Diff = strings.ToValidUTF8(out.Diff[:maxCommitDiff], "") + "\n"
			}
		}
		return out, err
	}
}

// onlyHere tells whether a repository that has a remote never saw the commit there. Git
// notes what it pushed. When in doubt it is not said.
func onlyHere(ctx context.Context, repo, commit string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	remotes, err := gitRun(ctx, repo, "remote")
	if err != nil || strings.TrimSpace(remotes) == "" {
		return false
	}
	there, err := gitRun(ctx, repo, "for-each-ref", "--count=1", "--contains="+commit, "--format=%(refname)", "refs/remotes/")
	return err == nil && strings.TrimSpace(there) == ""
}
