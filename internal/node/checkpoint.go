package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A continuation is a new command, never a replay of the first prompt.
// Only read-only turns or confined local file operations with no network
// can offer a checkpoint. The node rechecks the same path and checkout
// before handing the CLI its resume reference.
func (d *Daemon) checkpoint(ctx context.Context, p protocol.DispatchCommandParams, cwd string) string {
	if d.chatNetwork(p) || (p.Harness != domain.HarnessCC && p.Harness != domain.HarnessCodex) {
		return ""
	}
	readOnly := p.PermissionMode == domain.PermPlan
	if !readOnly && (d.grant == nil || d.grant.Loopback || p.PermissionMode == domain.PermBypass) {
		return ""
	}
	if !readOnly && p.Harness == domain.HarnessCC && (d.grant.Checkout != cwd || p.ObserveRepo != cwd || d.grant.Verification == "") {
		return ""
	}
	if p.WorktreeMode == "auto" || len(p.Attachments) > 0 {
		return ""
	}
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return ""
	}
	repo := real
	if d.grant != nil && d.grant.Checkout != "" && (real == d.grant.Work || filepath.Dir(real) == d.ownRoot()) {
		repo = d.grant.Checkout
	}
	root, git := ProbeGitRoot(ctx, repo)
	if !git {
		if !readOnly {
			return ""
		}
		info, e := os.Stat(real)
		if e != nil || !info.IsDir() {
			return ""
		}
		return domain.ComputeHash(real, info.ModTime().UTC().String())
	}
	head, e := gitRun(ctx, root, "rev-parse", "--verify", "HEAD")
	if e != nil {
		return ""
	}
	status, e := gitRun(ctx, root, "--no-optional-locks", "status", "--porcelain=v1", "--untracked-files=normal")
	if e != nil || strings.TrimSpace(status) != "" {
		return ""
	}
	scopes, _ := json.Marshal(p.ScopeRoots)
	return domain.ComputeHash(real, root, head, string(p.Harness), string(p.PermissionMode), string(scopes))
}

func (j *Journal) recordCheckpoint(ctx context.Context, p protocol.DispatchCommandParams, key string) error {
	b, _ := json.Marshal(map[string]string{"checkpoint": key})
	_, err := j.db.ExecContext(ctx, "UPDATE inbound_commands SET result_json=? WHERE command_id=? AND session_id=?", string(b), p.CommandID, p.SessionID)
	return err
}

func (j *Journal) matchesCheckpoint(ctx context.Context, p protocol.DispatchCommandParams, key string) bool {
	if p.PriorCommandID == "" || key == "" || p.ResumeRef == "" || p.PriorCommandID == p.CommandID {
		return false
	}
	var recorded string
	err := j.db.QueryRowContext(ctx, `SELECT json_extract(result_json,'$.checkpoint') FROM inbound_commands WHERE command_id=? AND session_id=? AND kind=?`, p.PriorCommandID, p.SessionID, protocol.MethodDispatchCommand).Scan(&recorded)
	return err == nil && recorded == key
}
