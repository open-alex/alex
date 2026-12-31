package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"mvdan.cc/sh/v3/syntax"
)

// A staging grant lives on the node, outside the checkout. It cannot be
// supplied by a chat, a project file, or a remote Hub. Read it once per
// daemon lifetime so a warm CLI never straddles two policies.
func readGrant(nodeDir string) (*protocol.WorkspaceGrant, error) {
	file := filepath.Join(nodeDir, "workspace-grant.json")
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var g protocol.WorkspaceGrant
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&g) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("invalid workspace-grant.json")
	}
	node, err := filepath.EvalSymlinks(nodeDir)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	paths := append([]string{g.Work, g.Scratch}, g.ReadOnly...)
	for i, root := range paths {
		canonical, err := filepath.EvalSymlinks(root)
		if err != nil || !filepath.IsAbs(root) || canonical == "/" || strings.ContainsAny(canonical, "*?[]\r\n") {
			return nil, fmt.Errorf("invalid workspace-grant.json directory %q", root)
		}
		if st, err := os.Stat(canonical); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("workspace grant requires directories")
		}
		paths[i] = canonical
		if protocol.IsWithinScopeRoots(node, []string{canonical}) || protocol.IsWithinScopeRoots(home, []string{canonical}) {
			return nil, fmt.Errorf("workspace grant cannot include node state or the whole home directory")
		}
	}
	g.Work, g.Scratch, g.ReadOnly = paths[0], paths[1], paths[2:]
	if g.Checkout != "" {
		resolved, err := resolvePathWithinScopes(g.Checkout, []string{g.Work}, true)
		if err != nil || resolved != g.Checkout {
			return nil, fmt.Errorf("checkout must stay inside work_root")
		}
	}
	if withinProjectRoot([]string{g.Work}, g.Scratch) != "" || withinProjectRoot([]string{g.Scratch}, g.Work) != "" {
		return nil, fmt.Errorf("scratch and work must be separate")
	}
	for _, p := range g.ReadOnly {
		if withinProjectRoot([]string{p}, g.Work) != "" || withinProjectRoot([]string{p}, g.Scratch) != "" ||
			withinProjectRoot(paths[:2], p) != "" {
			return nil, fmt.Errorf("read-only and writable roots must not overlap")
		}
	}
	return &g, nil
}

// The Hub identifies the owner. A local grant remains the upper bound.
func (d *Daemon) chatNetwork(p protocol.DispatchCommandParams) bool {
	return p.ChatNetwork && p.Harness == domain.HarnessCodex &&
		(p.PermissionMode == domain.PermDefault || p.PermissionMode == domain.PermAuto) &&
		p.CWD == "." && len(p.ScopeRoots) == 1 && p.ScopeRoots[0] == "." && p.ObserveRepo == "" && p.WorktreeMode != "auto" &&
		(d.grant == nil || d.grant.ChatNetwork)
}

// noFullAccess turns full access down for a turn that these limits hold.
func noFullAccess(limits *protocol.WorkspaceGrant, mode domain.PermissionMode) error {
	if limits == nil || domain.NormalizePermissionMode(mode) != domain.PermBypass {
		return nil
	}
	return say.Errorf("这台设备限定了目录，不能用「完全放开」。换成「询问」或「自动」，或者换一台设备")
}

// Only the independently granted full-access tier can start outside Work.
// Claude's separate exemption does not change its allowed starting directory.
func (d *Daemon) checkTurnWorkspace(p protocol.DispatchCommandParams, cwd string, scopes []string) error {
	if domain.NormalizePermissionMode(p.PermissionMode) == domain.PermBypass {
		return noFullAccess(d.limits(p), p.PermissionMode)
	}
	if d.unheld(p, cwd, scopes) {
		return nil
	}
	return checkWorkspace(d.grant, cwd, scopes)
}

func checkWorkspace(g *protocol.WorkspaceGrant, cwd string, scopes []string) error {
	if g == nil {
		return nil
	}
	for _, p := range append([]string{cwd}, scopes...) {
		real, err := filepath.EvalSymlinks(p)
		if err != nil || !filepath.IsAbs(p) || strings.Contains(p, "/../") || strings.HasSuffix(p, "/..") ||
			!protocol.IsWithinScopeRoots(real, []string{g.Work}) || filepath.Clean(p) != real {
			return say.Errorf("这个目录不在这台设备限定的范围里：%s", p)
		}
	}
	return nil
}

// Agy cannot isolate directories. A managed device can only offer it
// for verified full-access turns, checked again by execDispatch.
func (d *Daemon) availableHarnesses(list []domain.NodeHarness) []domain.NodeHarness {
	out := make([]domain.NodeHarness, 0, len(list))
	for _, candidate := range list {
		switch candidate.Harness {
		case domain.HarnessAgy:
			if d.grant != nil && !d.grant.FullAccess {
				continue
			}
		case domain.HarnessCC:
			// Under a grant Claude cannot ask the owner, and changes files in
			// one directory at most. A device that says nothing predates asking.
			// Where the owner does not restrict it, that still holds for everybody
			// else, and "edits" also tells that the device is a limited one.
			caps := map[string]any{"asks": d.grant == nil || d.grant.ClaudeUnrestricted}
			if d.grant != nil {
				caps["edits"] = d.grant.ClaudeEdits()
				if d.grant.ClaudeUnrestricted {
					caps["unrestricted"] = true
				}
			}
			// He should know of it before somebody else asks, see enterRoom.
			own, err := natives[domain.HarnessCC].own()
			if err == nil {
				_, err = adapter.ClaudeLoginForOthers(BuildCleanEnv(os.Environ(), nil), own)
			}
			if err != nil {
				caps["his_alone"] = true
			}
			maps.Copy(caps, candidate.Capabilities)
			candidate.Capabilities = caps
		case domain.HarnessCodex: // under PermDefault, see adapter.TranslatePermission
			// Under a grant it asks for what is outside, and changes files inside
			// without a word.
			caps := map[string]any{"asks": true}
			if d.grant != nil {
				caps["edits"] = d.grant.Work
			}
			maps.Copy(caps, candidate.Capabilities)
			candidate.Capabilities = caps
		}
		if d.grant != nil {
			// Only the local grant may opt in, never a model catalog.
			caps := map[string]any{}
			maps.Copy(caps, candidate.Capabilities)
			caps["full_access"] = d.grant.FullAccess
			if len(d.openRoots) > 0 {
				caps["open_roots"] = d.openRoots // the Hub sets up no home for a turn there
			}
			candidate.Capabilities = caps
		}
		out = append(out, candidate)
	}
	return out
}

// Only ordinary command approvals are candidates. Never infer a grant from
// display text, commandActions, proposed policy amendments or MCP arguments.
func approvedInspection(g *protocol.WorkspaceGrant, ev protocol.AdapterEvent) bool {
	if g == nil || ev.ApprovalMethod != "item/commandExecution/requestApproval" || ev.ApprovalKind != domain.ApprovalToolPerm {
		return false
	}
	var p struct {
		Command, Cwd, Kind                                        string
		AdditionalPermissions, NetworkApprovalContext, ApprovalID any
	}
	if json.Unmarshal([]byte(ev.ApprovalBody), &p) != nil || p.Kind != "command" || p.AdditionalPermissions != nil || p.NetworkApprovalContext != nil || p.ApprovalID != nil || len(p.Command) > 8192 {
		return false
	}
	roots := []string{g.Work, g.Scratch}
	cwd, err := filepath.EvalSymlinks(p.Cwd)
	if err != nil || p.Cwd != cwd || !protocol.IsWithinScopeRoots(cwd, roots) {
		return false
	}
	return inspectScript(p.Command, cwd, roots, true)
}

// Parse the actual shell grammar. The elevated allow list deliberately
// contains no build tools, interpreters, scripts, user binaries or writes.
// Tests and builds run in the native sandbox with the workspace grant.
func inspectScript(script, cwd string, roots []string, wrapper bool) bool {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangPOSIX)).Parse(strings.NewReader(script), "")
	if err != nil || len(file.Stmts) == 0 || len(file.Stmts) > 32 {
		return false
	}
	var check func(*syntax.Stmt) bool
	check = func(s *syntax.Stmt) bool {
		if s.Negated || s.Background || s.Coprocess {
			return false
		}
		for _, r := range s.Redirs {
			if r.Op != syntax.DplOut || r.N == nil || r.N.Value != "2" || r.Word.Lit() != "1" {
				return false
			}
		}
		if bin, ok := s.Cmd.(*syntax.BinaryCmd); ok {
			return (bin.Op == syntax.AndStmt || bin.Op == syntax.Pipe) && check(bin.X) && check(bin.Y)
		}
		call, ok := s.Cmd.(*syntax.CallExpr)
		if !ok || len(call.Assigns) != 0 || len(call.Args) == 0 {
			return false
		}
		if wrapper && len(call.Args) == 3 && len(file.Stmts) == 1 && s == file.Stmts[0] && len(s.Redirs) == 0 {
			switch call.Args[0].Lit() {
			case "/bin/sh", "/bin/bash", "/bin/zsh":
				flag := call.Args[1].Lit()
				body, ok := call.Args[2].Parts[0].(*syntax.SglQuoted)
				return (flag == "-c" || flag == "-lc") && len(call.Args[2].Parts) == 1 && ok && !body.Dollar && inspectScript(body.Value, cwd, roots, false)
			}
		}
		name := call.Args[0].Lit()
		switch name {
		case "pwd", "/bin/pwd":
			return len(call.Args) == 1
		case "/bin/cat", "/usr/bin/wc", "/usr/bin/head", "/usr/bin/tail":
		default:
			return false
		}
		if len(call.Args) == 1 {
			return false
		}
		for _, w := range call.Args[1:] {
			v := w.Lit()
			if v == "" || strings.HasPrefix(v, "-") || strings.ContainsAny(v, "~*?[]{}=\\$!#") || strings.Contains(v, "..") {
				return false
			}
			if !filepath.IsAbs(v) {
				v = filepath.Join(cwd, v)
			}
			real, err := resolvePathWithinScopes(v, roots, true)
			if err != nil || real != v {
				return false
			}
			if st, err := os.Stat(real); err != nil || !st.Mode().IsRegular() {
				return false
			}
		}
		return true
	}
	for _, s := range file.Stmts {
		if !check(s) {
			return false
		}
	}
	return true
}

// Record the decision before answering the CLI. A journal failure leaves
// the approval on the normal owner path. The command itself is not a log field.
func (d *Daemon) approveInspection(ctx context.Context, ev protocol.AdapterEvent) bool {
	if d.grant == nil || ev.ApprovalID == "" {
		return false
	}
	d.mu.Lock()
	a, ok := d.access[ev.SessionID]
	ad := d.cfg.Adapters[a.harness]
	d.mu.Unlock()
	if !ok || a.readOnly || a.harness != domain.HarnessCodex || ad == nil || !approvedInspection(d.grant, ev) {
		return false
	}
	duplicate, err := d.journal.TryRecordInboundCommand(ctx, "grant:"+string(ev.ApprovalID), string(ev.SessionID), "workspace_inspection")
	if err != nil || duplicate {
		return false
	}
	return ad.ResolveApproval(ctx, ev.SessionID, ev.ApprovalID, true) == nil
}
