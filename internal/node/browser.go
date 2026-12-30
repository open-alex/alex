package node

import (
	"github.com/open-alex/alex/internal/browser"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// browserFor is where a turn gets a browser from, or "". One that is kept to certain
// directories or may change nothing gets none: a browser leads out of them, and what is
// clicked there does change things.
func (d *Daemon) browserFor(p protocol.DispatchCommandParams, grant *protocol.WorkspaceGrant) string {
	if grant != nil || p.PermissionMode == domain.PermPlan || p.Harness != domain.HarnessCC && p.Harness != domain.HarnessCodex || !browser.Ready() {
		return ""
	}
	return d.cfg.NodeDir
}
