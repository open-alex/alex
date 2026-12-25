package node

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// confined lets a check go online for what the project needs. It writes nothing but its
// own things and temporary files, and does not get at what a push would need or at what
// Alex and the executors sign in with. The last rule that fits a path counts.
const confined = `(version 1)
(allow default)
(deny file-write*)
(allow file-write* (subpath "/dev") (subpath "/private/tmp") (subpath "/private/var/folders") (subpath (param "SCRATCH")) (subpath (param "OWN")))
(deny file-write* (subpath (param "WORK")))
(deny file-read-data (subpath (string-append (param "HOME") "/.ssh")) (subpath (string-append (param "HOME") "/.config")) (subpath (string-append (param "HOME") "/Library/Keychains"))
  (literal (string-append (param "HOME") "/.git-credentials")) (literal (string-append (param "HOME") "/.netrc")) (literal (string-append (param "HOME") "/.npmrc"))
  (subpath (string-append (param "HOME") "/.alex")) (subpath (string-append (param "HOME") "/.codex")) (subpath (string-append (param "HOME") "/.claude")) (literal (string-append (param "HOME") "/.claude.json"))
  (subpath (string-append (param "HOME") "/.gemini")) (subpath (string-append (param "HOME") "/.aws")))
(allow file-read-data (subpath (param "OWN")) (subpath (param "SCRATCH")))`

// ownCheck runs a command line of the owner's. What that starts may have been written by
// a model a minute ago.
func (d *Daemon) ownCheck(ctx context.Context, line, dir string) (*exec.Cmd, error) {
	const program = "/usr/bin/sandbox-exec"
	if _, err := os.Stat(program); err != nil {
		return nil, say.Errorf("自己填的检查命令现在只能在 Mac 上跑，这台设备没法限制它能改哪些文件")
	}
	own, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err == nil {
		home, err = filepath.EvalSymlinks(home)
	}
	return exec.CommandContext(ctx, program, "-p", confined, "-D", "OWN="+own, "-D", "SCRATCH="+d.grant.Scratch, "-D", "WORK="+d.grant.Work, "-D", "HOME="+home, "/bin/sh", "-c", line), err
}

func ownCheckFailed(code int, commit, log string) protocol.ProjectResult {
	said := say.T("独立检查未通过，请核对检查记录")
	if f, err := os.Open(log); err == nil {
		said = lastOutput(f)
		_ = f.Close()
	}
	if code == 126 || code == 127 { // the shell did not find a program, and no model can mend that
		return reviewJob(say.T("检查命令没能跑起来。改好命令或装好程序后，在原对话发送「重新检查」。报的是：%s", said))
	}
	return protocol.ProjectResult{Status: "failed", Commit: commit, Summary: said}
}

// examChanged names the files that the owner's check goes by and the change has touched
// too: those the command names, and what make and the package managers of JavaScript
// read. It does not know what these call in turn.
func examChanged(ctx context.Context, q protocol.ProjectJob, tree string) (names []string) {
	if !protocol.OwnCheck(q.Check) {
		return nil
	}
	words := strings.FieldsFunc(q.Check, func(r rune) bool { return strings.ContainsRune(" ;&|()<>'\"=", r) })
	runs := func(programs ...string) bool {
		return slices.ContainsFunc(programs, func(p string) bool { return slices.Contains(words, p) })
	}
	list, _ := gitDir{root: q.Change.Repository}.changed(ctx, q.Change.Base+"^{tree}", tree)
	for _, f := range list {
		named := slices.ContainsFunc(words, func(w string) bool { return filepath.Clean(w) == f.Path })
		switch strings.ToLower(filepath.Base(f.Path)) {
		case "makefile", "gnumakefile":
			named = named || runs("make")
		case "package.json":
			named = named || runs("npm", "npx", "pnpm", "yarn", "bun")
		}
		if named {
			names = append(names, f.Path)
		}
	}
	return names
}
