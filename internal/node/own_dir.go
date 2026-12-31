package node

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// workDir is where a turn works. A conversation about no directory in particular
// works where Alex was started, if somebody chose that place. A service starts in
// "/", among Alex's own data or at the top of what it was granted: nobody chose
// those. There each conversation has a directory of its own, or two of them would
// write one index.html.
func (d *Daemon) workDir(ctx context.Context, p protocol.DispatchCommandParams) (string, error) {
	if p.CWD != "" && p.CWD != "." {
		return filepath.Abs(p.CWD)
	}
	own := filepath.Join(d.ownRoot(), sanitizeAttachmentSegment(string(p.ThreadID), string(p.SessionID)))
	if p.OwnDir && p.ResumeRef == "" {
		return own, d.makeOwn(own)
	}
	at, err := os.Getwd()
	// It stays where it was, whatever goes on with it: its files are there. And an
	// executor finds its own conversation by the directory that was in.
	before := p.EarlierSession
	if p.ResumeRef != "" {
		before = p.SessionID
	}
	was := d.journal.dirs(ctx, before)
	switch {
	case len(was) > 0 && filepath.Dir(was[0]) == d.ownRoot():
		return was[0], keep(was[0])
	case len(was) > 0 && (p.ResumeRef != "" || isDir(was[0])):
		return was[0], nil
	case p.ResumeRef != "", err == nil && d.chosen(at), err == nil && before != "" && d.grant != nil:
		return at, err // an older Alex did not note where, and always worked here
	}
	return own, d.makeOwn(own)
}

// chosen is whether somebody started Alex in this directory to work there.
func (d *Daemon) chosen(at string) bool {
	if d.grant != nil {
		below := inside(d.grant.Work, at)
		return below != "" && below != "."
	}
	return at != "/" && inside(d.alexHome(), at) == ""
}

// ownRoot holds the directories of conversations.
func (d *Daemon) ownRoot() string {
	if d.grant != nil {
		return filepath.Join(d.grant.Work, "conversations")
	}
	return filepath.Join(d.cfg.NodeDir, "work")
}

// makeOwn makes a conversation's directory if it is not there, and removes those that
// nobody used.
func (d *Daemon) makeOwn(dir string) error {
	if !isDir(dir) {
		d.dropUnused(filepath.Dir(dir))
	}
	return keep(dir)
}

// keep makes a conversation's directory, or marks it as still used.
func keep(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chtimes(dir, time.Now(), time.Now())
}

// dropUnused removes the directories of conversations that made nothing, or there
// would be one more for every question. Others may have put something there too.
func (d *Daemon) dropUnused(root string) {
	list, _ := os.ReadDir(root)
	real := realPath(root)
	for _, e := range list {
		info, err := e.Info()
		if err != nil || !info.IsDir() || !strings.HasPrefix(e.Name(), "thr_") || time.Since(info.ModTime()) < unusedAfter {
			continue
		}
		dir := filepath.Join(root, e.Name())
		d.mu.Lock()
		busy := false
		for _, a := range d.access {
			busy = busy || slices.Contains(a.roots, dir) || slices.Contains(a.roots, filepath.Join(real, e.Name()))
		}
		d.mu.Unlock()
		if !busy {
			_ = os.Remove(dir) // refused if there is anything in it
		}
	}
}

const unusedAfter = 24 * time.Hour

// aboutOwnDir tells an executor that starts afresh where it is.
func (d *Daemon) aboutOwnDir(p protocol.DispatchCommandParams, cwd string) string {
	if p.ResumeRef != "" || p.PermissionMode == domain.PermPlan || filepath.Dir(cwd) != d.ownRoot() {
		return ""
	}
	text := "[这条对话的目录] 用户没有指定目录。当前目录 " + cwd + " 只归这条对话用"
	if p.Harness == domain.HarnessCC && d.limits(p) != nil { // it can change nothing, and look nowhere else
		return text + "。"
	}
	text += "，做出来的文件放在这里。告诉用户文件在哪时写完整路径。"
	if d.grant != nil {
		text += "这台设备上的仓库和别的资料在 " + d.grant.Work + " 下面。"
	}
	return text
}

// alexHome holds all of Alex's data on this device: <home>/nodes/<name>, and the
// Hub's database and keys if it runs here too.
func (d *Daemon) alexHome() string {
	if nodes := filepath.Dir(d.cfg.NodeDir); filepath.Base(nodes) == "nodes" {
		return filepath.Dir(nodes)
	}
	return d.cfg.NodeDir
}
