package node

import (
	"cmp"
	"context"
	"slices"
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
		var looked []string
		var why error
		for _, dir := range q.Dirs {
			repo := repositoryOf(ctx, dir)
			if repo == "" || slices.Contains(looked, repo) {
				continue
			}
			if err := d.mayLookIn(repo); err != nil {
				why = cmp.Or(why, say.Errorf("%s：%w", repo, err))
				continue
			}
			looked = append(looked, repo)
			commit, subject, err := commitAt(ctx, repo, q.Commit)
			if err != nil {
				continue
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
			if q.File != "" {
				out.Diff, err = gitRun(ctx, repo, "show", "--no-show-signature", "--no-ext-diff", "--no-textconv", "--no-renames", "--first-parent", "-m", "--format=", commit, "--", ":(top,literal)"+q.File)
				if len(out.Diff) > maxCommitDiff {
					out.Diff = strings.ToValidUTF8(out.Diff[:maxCommitDiff], "") + "\n"
				}
			}
			return out, err
		}
		if ctx.Err() != nil {
			return nil, say.Errorf("设备没来得及找到这个提交")
		}
		if len(looked) > 0 {
			return nil, say.Errorf("%s 里没有提交 %s", strings.Join(looked, say.T("、")), q.Commit)
		}
		return nil, cmp.Or(why, say.Errorf("%s 不在 Git 仓库里", strings.Join(q.Dirs[:min(3, len(q.Dirs))], say.T("、"))))
	}
}
