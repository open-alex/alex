package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// unrestricted tells whether nothing on this device keeps a turn to certain files, so
// that its files say nothing about what it has done. It goes on after a restart all the
// same: the executor is told to look what became of its last steps first.
func (d *Daemon) unrestricted(p protocol.DispatchCommandParams) bool {
	return d.limits(p) == nil && p.PermissionMode != domain.PermPlan && p.OnlyTool == "" && !p.BoundedWork
}

// A continuation is a new command, never a replay of the first prompt.
// Of the turns that a device restricts, only those that read or do confined local
// file operations with no network can offer a checkpoint. The node rechecks the
// same path and checkout before handing the CLI its resume reference.
func (d *Daemon) checkpoint(ctx context.Context, p protocol.DispatchCommandParams, cwd string) string {
	if d.unrestricted(p) {
		return "unrestricted:" + domain.ComputeHash(cwd)
	}
	if d.chatNetwork(p) || (p.Harness != domain.HarnessCC && p.Harness != domain.HarnessCodex) {
		return ""
	}
	readOnly := p.PermissionMode == domain.PermPlan
	if g := d.limits(p); !readOnly && (g == nil || g.Loopback || p.PermissionMode == domain.PermBypass) {
		return ""
	}
	if !readOnly && p.Harness == domain.HarnessCC && (d.grant.ClaudeEdits() != cwd || p.ObserveRepo != cwd) {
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
	status, e := gitRun(ctx, root, "status", "--porcelain=v1", "--untracked-files=normal")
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

// endLeftBehind is for a device program that was killed: its executors may work on, and
// two of them must not write to one conversation. It comes before the Hub is told that
// nothing runs here.
func (d *Daemon) endLeftBehind(ctx context.Context) {
	known := map[string]bool{}
	rows, err := d.journal.db.QueryContext(ctx, `SELECT DISTINCT session_id FROM inbound_commands WHERE kind=?`, protocol.MethodDispatchCommand)
	if err != nil {
		return
	}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			known[id] = true
		}
	}
	if _ = rows.Close(); rows.Err() != nil || len(known) == 0 {
		return
	}
	ended, err := adapter.EndLeftBehind(ctx, func(id string) bool { return known[id] })
	if err != nil {
		Log.Printf("%q cannot tell whether executors were left behind: %v", d.cfg.NodeName, err)
	}
	if len(ended) > 0 {
		Log.Printf("%q ended what an earlier run had left behind: %s", d.cfg.NodeName, strings.Join(ended, ", "))
	}
}
