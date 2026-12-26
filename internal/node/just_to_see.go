package node

import (
	"path/filepath"
	"sync"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// justToSee is where a conversation puts what the owner only wants to look at, and what
// a turn is to be told of it. An executor that knows of no such place leaves a chart it
// drew for him, or a page it made of the README, in the directory it works in. If that
// is a repository, they are checked and committed there, or go back with the copy. A
// conversation in a directory of its own needs no other. A turn that can write nothing,
// or that nobody vouches for, gets no new one, but what is there already stays in reach.
func (d *Daemon) justToSee(p protocol.DispatchCommandParams, cwd string, inCopy *protocol.OwnCopy) (dir, tell string) {
	if p.OnlyTool != "" || filepath.Dir(cwd) == d.ownRoot() {
		return "", ""
	}
	root := filepath.Join(d.cfg.NodeDir, "work")
	if d.grant != nil { // the repository may be all there is of its work_root
		root = filepath.Join(d.grant.Scratch, "conversations")
	}
	dir = filepath.Join(root, sanitizeAttachmentSegment(string(p.ThreadID), string(p.SessionID)))
	var can protocol.Boundary
	if p.CWD = cwd; p.By == protocol.ByOwner || p.By == protocol.ByTask {
		can, _ = d.boundaryFor(p, protocol.Asked{By: p.By}, false, inCopy)
	}
	if len(can.Write) == 0 {
		if !isDir(dir) {
			return "", ""
		}
		return dir, ""
	}
	if err := d.makeOwn(dir); err != nil {
		Log.Printf("%q has no place for what %s only shows: %v", d.cfg.NodeName, p.SessionID, err)
		return "", ""
	}
	return dir, d.told.news(p.SessionID, "just to see", p.ResumeRef != "",
		"[只给用户看的] 用户只要看一眼、或者只要拿走的东西，像画的图、截的图、给他转换或导出的一份文件，连同做它用的脚本，都写到 "+dir+"，不要写在当前目录里：那里多出来的文件会算成对项目的改动。回答里用 ![名字](完整路径) 带上。他要留在项目里的，照旧写在项目里。")
}

// told is what the turns of a native conversation have heard from this device.
type told struct {
	mu   sync.Mutex
	last map[domain.SessionID]map[string]string
}

// news returns what is to be said to a turn about something, which is nothing if an
// earlier one of the same native conversation was told just that.
func (t *told) news(sid domain.SessionID, about string, goesOn bool, text string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if goesOn && t.last[sid][about] == text {
		return ""
	}
	if t.last == nil {
		t.last = map[domain.SessionID]map[string]string{}
	}
	if t.last[sid] == nil {
		t.last[sid] = map[string]string{}
	}
	t.last[sid][about] = text
	return text
}

// forget is for a conversation that was summed up: that may have left it out.
func (t *told) forget(sid domain.SessionID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.last, sid)
}
