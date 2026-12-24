package node

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
)

// workDir is where a turn works. One that is about no directory in particular
// works where Alex was started, if somebody chose that place. A service starts in
// "/" or among Alex's own data: nothing can be written there, or nothing handed
// out, so such a turn gets a directory for what it makes.
func (d *Daemon) workDir(ctx context.Context, p protocol.DispatchCommandParams) (string, error) {
	if p.CWD != "" && p.CWD != "." {
		return filepath.Abs(p.CWD)
	}
	if p.ResumeRef != "" { // an executor finds its own conversation by the directory it was in
		if dirs := d.journal.dirs(ctx, cmp.Or(p.HomeSession, p.SessionID)); len(dirs) > 0 {
			return dirs[0], nil
		}
	}
	at, err := os.Getwd()
	if err == nil && (d.grant != nil || p.ResumeRef != "" || at != "/" && !strings.Contains(at, "/.") && inside(d.alexHome(), at) == "") {
		return at, nil
	}
	own := filepath.Join(d.cfg.NodeDir, "work")
	return own, os.MkdirAll(own, 0o700)
}

// alexHome holds all of Alex's data on this device: <home>/nodes/<name>, and the
// Hub's database and keys if it runs here too.
func (d *Daemon) alexHome() string {
	if nodes := filepath.Dir(d.cfg.NodeDir); filepath.Base(nodes) == "nodes" {
		return filepath.Dir(nodes)
	}
	return d.cfg.NodeDir
}
