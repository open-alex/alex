package node

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const (
	gitHereWait  = 400 * time.Millisecond // every turn waits for this
	reposDeep    = 3                      // directories below the one it works in
	reposLook    = 600                    // directories looked into
	reposShown   = 8
	changesShown = 8
	editsKept    = 20
)

// gitSeen is what the turns of this device have to do with Git repositories.
type gitSeen struct {
	mu     sync.Mutex
	begun  map[string]string             // what a step is to change: Claude says so only before it does
	edited map[domain.SessionID][]string // files the executor has changed
	told   map[domain.SessionID]string
}

// edits takes note of a file that an executor changes.
func (g *gitSeen) edits(ev protocol.AdapterEvent) {
	if ev.ToolKind != "file" || slices.Contains([]string{"Read", "Glob", "Grep", "LS"}, ev.ToolName) {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.edited == nil {
		g.begun, g.edited = map[string]string{}, map[domain.SessionID][]string{}
	}
	step, path := string(ev.SessionID)+"/"+ev.ToolCallID, ev.ToolTarget
	if ev.Kind == "tool_started" {
		if filepath.IsAbs(path) {
			g.begun[step] = path
		}
		return
	}
	path = cmp.Or(path, g.begun[step])
	delete(g.begun, step)
	if ev.ToolStatus != "ok" && ev.ToolStatus != "" || !filepath.IsAbs(path) {
		return
	}
	list := append(slices.DeleteFunc(g.edited[ev.SessionID], func(p string) bool { return p == path }), path)
	g.edited[ev.SessionID] = list[max(0, len(list)-editsKept):]
}

// news returns what is to be said to a turn, which is nothing if an earlier one of
// the same native conversation was told just that.
func (g *gitSeen) news(sid domain.SessionID, goesOn bool, text string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if goesOn && g.told[sid] == text {
		return ""
	}
	if g.told == nil {
		g.told = map[domain.SessionID]string{}
	}
	g.told[sid] = text
	return text
}

// gitHere names the repositories a turn has to do with that it does not begin in.
// An executor that looks at its own directory alone would say that there is none,
// although what it has just changed is in one. How things stand is told only of those
// that it has changed something in: Git takes a while over each.
func (d *Daemon) gitHere(ctx context.Context, p protocol.DispatchCommandParams, cwd string) string {
	own, isGit := ProbeGitRoot(ctx, cwd)
	if ctx.Err() != nil {
		return "" // it is not known where it begins
	}
	d.git.mu.Lock()
	edited := slices.Clone(d.git.edited[p.SessionID])
	d.git.mu.Unlock()
	var repos []string
	for _, path := range slices.Backward(edited) {
		root := repoOf(path)
		if g := d.limits(p); g != nil && inside(g.Work, root) == "" {
			root = ""
		}
		if root != "" && !same(root, own) && !slices.Contains(repos, root) {
			repos = append(repos, root)
		}
	}
	changed := len(repos)
	for _, root := range reposBelow(ctx, cwd) {
		if !slices.ContainsFunc(repos, func(r string) bool { return same(r, root) }) {
			repos = append(repos, root)
		}
	}
	if len(repos) == 0 {
		return d.git.news(p.SessionID, p.ResumeRef != "", "")
	}
	var lines []string
	for i, root := range repos[:min(len(repos), reposShown)] {
		name := root
		if rel, err := filepath.Rel(cwd, root); err == nil && filepath.IsLocal(rel) {
			name = rel
		}
		if strings.ContainsAny(name, "<>\r\n") {
			continue
		}
		if i < changed {
			name += "（你在这条对话里改过它里面的文件）" + gitStands(ctx, root)
		}
		lines = append(lines, name)
	}
	text := "[Git] "
	if !isGit {
		text += "当前目录本身不在 Git 仓库里。"
	}
	text += "这些是 Git 仓库：" + strings.Join(lines, "；")
	if more := len(repos) - reposShown; more > 0 {
		text += "；另外还有 " + strconv.Itoa(more) + " 个"
	}
	return d.git.news(p.SessionID, p.ResumeRef != "", text+"。说到提交、分支或改动时，看文件所在的那个仓库，别只看当前目录。")
}

func same(a, b string) bool {
	if a == b {
		return true
	}
	x, err := os.Stat(a)
	y, e := os.Stat(b)
	return err == nil && e == nil && os.SameFile(x, y)
}

// repoOf finds the repository a file is in.
func repoOf(path string) string {
	for at := filepath.Dir(path); ; at = filepath.Dir(at) {
		if _, err := os.Lstat(filepath.Join(at, ".git")); err == nil {
			return at
		}
		if at == filepath.Dir(at) {
			return ""
		}
	}
}

// reposBelow lists the repositories in a directory, the nearest first. It does not
// go through a whole home folder: that is no place of work, and macOS would ask
// the owner about parts of it.
func reposBelow(ctx context.Context, dir string) (found []string) {
	if home, err := os.UserHomeDir(); err != nil || inside(dir, home) != "" {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		return nil
	}
	level, looked := []string{dir}, 0
	for range reposDeep {
		var next []string
		for _, at := range level {
			if looked++; looked > reposLook || ctx.Err() != nil {
				return found
			}
			entries, _ := os.ReadDir(at)
			for _, e := range entries {
				path := filepath.Join(at, e.Name())
				if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" {
					continue
				}
				if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil {
					found = append(found, path)
				} else {
					next = append(next, path)
				}
			}
		}
		level = next
	}
	return found
}

// gitStands says which branch a repository is on and what is not committed there.
func gitStands(ctx context.Context, root string) string {
	out, err := gitRun(ctx, root, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--branch")
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	branch, _, _ := strings.Cut(strings.TrimPrefix(parts[0], "## "), "...")
	branch = strings.TrimPrefix(branch, "No commits yet on ")
	var files []string
	n := 0
	for i := 1; i < len(parts); i++ {
		if len(parts[i]) < 4 {
			continue
		}
		if parts[i][0] == 'R' || parts[i][0] == 'C' {
			i++ // where it came from
			if n++; len(files) < changesShown {
				files = append(files, parts[i-1][3:])
			}
			continue
		}
		if n++; len(files) < changesShown {
			files = append(files, parts[i][3:])
		}
	}
	text := "（分支 " + branch
	switch {
	case strings.ContainsAny(branch+strings.Join(files, ""), "<>\r\n"):
		return ""
	case n == 0:
		return text + "，都提交了）"
	case n > len(files):
		return text + "，没提交的改动有 " + strconv.Itoa(n) + " 处，比如 " + strings.Join(files, "、") + "）"
	}
	return text + "，没提交的改动：" + strings.Join(files, "、") + "）"
}
