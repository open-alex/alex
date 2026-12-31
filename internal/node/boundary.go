package node

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// boundaryFor is the one place that decides what a turn may touch: nothing of
// the owner's for somebody else, the grant of this device for a task, everything
// for the owner himself where the grant leaves his own conversations out of it
// (ownerChat), or leaves Claude out of it (limits). Whoever is not known counts as
// somebody else. inCopy is where Alex made a copy of the repository for this
// conversation.
func (d *Daemon) boundaryFor(p protocol.DispatchCommandParams, asked protocol.Asked, ownerChat bool, inCopy *protocol.OwnCopy) (protocol.Boundary, error) {
	if asked.By != protocol.ByOwner && asked.By != protocol.ByTask {
		return d.outsiderBoundary(p, asked)
	}
	p.By = asked.By
	if d.limits(p) == nil || ownerChat && asked.By == protocol.ByOwner && p.ObserveRepo == "" && domain.NormalizePermissionMode(p.PermissionMode) != domain.PermBypass {
		return ownBoundary(p, asked.By)
	}
	return d.grantBoundary(p, asked.By, inCopy)
}

// Autonomous steps never use a native shell or an unrestricted runtime.
// An isolated Claude has only the grant's file tools. A general-purpose
// shell, even without network, could remove the owner's files.
func (d *Daemon) mayContinue(p protocol.DispatchCommandParams) bool {
	if p.By != protocol.ByTask || domain.NormalizePermissionMode(p.PermissionMode) == domain.PermBypass || p.OnlyTool != "" ||
		p.ChatNetwork || (p.SkillDigest != "" || len(p.Skills) > 0) && p.SkillDigest != protocol.SkillDigest(p.Skills) {
		return false
	}
	if p.Harness == domain.HarnessFake {
		return true
	}
	if p.Harness != domain.HarnessCC || d.grant == nil || p.SkillDigest == "" {
		return false
	}
	_, err := skillInstructions(p.Skills)
	return err == nil
}

// limits is the grant that a turn of the owner's goes by, or none. He may have said
// in it that it does not hold Claude when that works for him, or nobody in full access.
// The Hub has to vouch for him, and to know of it: if it wants the turn in a home of its
// own, the conversation is there too. Only full access also exempts the starting
// directory, see checkTurnWorkspace.
func (d *Daemon) limits(p protocol.DispatchCommandParams) *protocol.WorkspaceGrant {
	if d.unheld(p, p.CWD, p.ScopeRoots) {
		return nil
	}
	if p.BoundedWork || d.grant == nil || p.SkillDigest != "" || p.By != protocol.ByOwner && p.By != protocol.ByTask {
		return d.grant
	}
	free := d.grant.ClaudeUnrestricted && p.Harness == domain.HarnessCC
	if domain.NormalizePermissionMode(p.PermissionMode) == domain.PermBypass {
		free = d.grant.FullAccess && p.OnlyTool == ""
	}
	if free {
		return nil
	}
	return d.grant
}

func ownBoundary(p protocol.DispatchCommandParams, by string) (protocol.Boundary, error) {
	mode := domain.NormalizePermissionMode(p.PermissionMode)
	b := protocol.Boundary{
		By: by, Own: true, Mode: mode, Read: []string{"/"}, Write: []string{"/"}, Network: protocol.NetworkOpen,
		Commands: true, Tools: []string{"*"}, Alex: []string{"*"}, Env: ownEnv(),
	}
	switch p.Harness {
	case domain.HarnessCC, domain.HarnessFake:
		b.Asks = mode == domain.PermDefault || mode == domain.PermAuto
	case domain.HarnessCodex:
		// Under PermAuto its own reviewer answers, and the owner where a Codex has none.
		b.Asks = mode != domain.PermBypass
		if b.Asks && (mode != domain.PermAuto || !(&Daemon{}).chatNetwork(p)) {
			b.Network = ""
		}
	case domain.HarnessAgy:
		b.Alex = nil
	case domain.HarnessPi: // only talks
		return protocol.Boundary{By: by, Own: true, Mode: mode, Env: b.Env}, nil
	default:
		return protocol.Boundary{}, fmt.Errorf("unsupported harness %q", p.Harness)
	}
	if mode == domain.PermPlan {
		b.Write = nil
	}
	return b, nil
}

func (d *Daemon) grantBoundary(p protocol.DispatchCommandParams, by string, inCopy *protocol.OwnCopy) (protocol.Boundary, error) {
	g, mode := d.grant, domain.NormalizePermissionMode(p.PermissionMode)
	if err := noFullAccess(g, mode); err != nil {
		return protocol.Boundary{}, err
	}
	b := protocol.Boundary{By: by, Grant: g, Mode: mode, Env: slices.DeleteFunc(ownEnv(), func(name string) bool {
		return name == "HOME" || strings.HasPrefix(name, "XDG_") || strings.HasPrefix(name, "CODEX_") || strings.HasPrefix(name, "CLAUDE_") || slices.Contains(buildDirs, name)
	})}
	switch p.Harness {
	case domain.HarnessCC, domain.HarnessFake:
		// The mode stays the one that was asked for, also where it can only read: from
		// that Claude knows that this is the device's limit and nobody's plan mode.
		b.Read, b.Tools = []string{g.Work}, []string{"Read", "Glob", "Grep"}
		at := p.CWD
		if inCopy != nil {
			b.Read = append(b.Read, inCopy.Dir)
			if at == inCopy.Dir {
				at = inCopy.Of
			}
		}
		if dir := g.ClaudeEdits(); dir != "" && at == dir && mode != domain.PermPlan {
			b.Mode, b.Write, b.Tools = domain.PermAuto, []string{p.CWD}, append(b.Tools, "Edit", "Write")
		}
	case domain.HarnessCodex:
		b.Read = append([]string{g.Work, g.Scratch}, g.ReadOnly...)
		b.Commands, b.Tools, b.Alex, b.Asks = true, []string{"*"}, []string{"*"}, true
		if inCopy != nil {
			b.Read = append(b.Read, inCopy.Dir)
		}
		if mode == domain.PermPlan {
			break
		}
		b.Write = []string{g.Work, g.Scratch}
		if inCopy != nil {
			b.Write, b.Except = append(b.Write, inCopy.Dir), []string{inCopy.Of}
		}
		if d.chatNetwork(p) {
			b.Network = protocol.NetworkOpen
		} else if g.Loopback {
			b.Network = protocol.NetworkLoopback
		}
	case domain.HarnessPi: // only talks
	default:
		return protocol.Boundary{}, say.Errorf("当前 agy 不支持设备要求的目录隔离，请使用可限制工作区的执行器。")
	}
	var err error
	if b.Home, b.Config, err = managedState(d.cfg.NodeDir, p.SessionID, p.SkillDigest, p.Harness); err != nil {
		return protocol.Boundary{}, err
	}
	return b, nil
}

var toolName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// outsiderBoundary is a room of its own for every conversation. Nothing there can
// be written to, no command runs, and nothing waits for the owner: whatever is
// not in the profile is refused on the spot.
func (d *Daemon) outsiderBoundary(p protocol.DispatchCommandParams, asked protocol.Asked) (protocol.Boundary, error) {
	none := protocol.Boundary{}
	b := protocol.Boundary{By: protocol.ByOutsider, Mode: domain.PermPlan}
	config := string(p.Harness)
	switch p.Harness {
	case domain.HarnessCC, domain.HarnessFake:
		b.Tools = []string{"Read", "Glob", "Grep"}
		b.Env = []string{"ANTHROPIC_*", "CLAUDE_CODE_OAUTH_TOKEN"}
	case domain.HarnessCodex:
		b.Env = []string{"OPENAI_*", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN"}
	default:
		return none, say.Errorf("这个执行器没法和你自己的环境隔开，不能用来回答别人的提问")
	}
	b.Env = append(b.Env, "PATH", "TERM", "LANG", "LC_*", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR")
	if p.ThreadID == "" {
		return none, fmt.Errorf("a turn for an outsider needs its conversation")
	}
	var err error
	if b.Home, err = roomOf(p.ThreadID); err != nil {
		return none, err
	}
	b.Config, b.Work = filepath.Join(b.Home, config), filepath.Join(b.Home, "work")
	b.Grant = &protocol.WorkspaceGrant{Work: b.Work, Scratch: filepath.Join(b.Home, "tmp")}
	b.Read = []string{b.Work}
	if asked.By != protocol.ByOutsider { // not known, so its lists are not either
		return b, nil
	}
	for _, name := range asked.Tools {
		if !toolName.MatchString(name) {
			return none, fmt.Errorf("invalid tool name %q", name)
		}
	}
	b.Alex = slices.Clone(asked.Tools)
	if len(asked.Repos) > 0 && p.Harness == domain.HarnessCodex {
		return none, say.Errorf("Codex 要靠运行命令才能读文件，而别人的提问不能运行命令。要看仓库的请用 Claude")
	}
	for i, repo := range asked.Repos {
		real, err := filepath.EvalSymlinks(repo)
		if err != nil || !filepath.IsAbs(repo) || !isDir(real) {
			return none, say.Errorf("这台设备上没有 profile 里写的仓库")
		}
		// A checkout Alex made for itself lies elsewhere. What it is a checkout of
		// has to be inside all the same, see copyRepo.
		if !allWithin(d.grantRoots(), real) && !d.madeForWork(real) {
			return none, errOutsideGrant()
		}
		// The number keeps two repositories of the same name apart.
		b.Read = append(b.Read, filepath.Join(b.Home, "repos", fmt.Sprint(i+1), filepath.Base(real)))
	}
	b.Grant.ReadOnly = b.Read[1:]
	return b, nil
}

// grantRoots are the directories this device is kept to, none if it is not.
func (d *Daemon) grantRoots() []string {
	if d.grant == nil {
		return nil
	}
	return append([]string{d.grant.Work}, d.grant.ReadOnly...)
}

// madeForWork tells the checkouts that execDispatch makes.
func (d *Daemon) madeForWork(dir string) bool {
	made, err := filepath.EvalSymlinks(filepath.Join(d.cfg.NodeDir, "worktrees"))
	return err == nil && filepath.Dir(dir) == made
}

func ownEnv() []string {
	names := slices.Sorted(maps.Keys(allowedExact))
	for _, prefix := range allowedPrefixes {
		names = append(names, prefix+"*")
	}
	return names
}

// environ is what remains of base inside the boundary, and what comes on top.
func environ(b protocol.Boundary, base []string, set ...string) []string {
	out := slices.DeleteFunc(BuildCleanEnv(base, nil), func(pair string) bool {
		key, _, _ := strings.Cut(pair, "=")
		return !slices.ContainsFunc(b.Env, func(name string) bool {
			prefix, wild := strings.CutSuffix(name, "*")
			return key == name || wild && strings.HasPrefix(key, prefix)
		})
	})
	return append(out, set...)
}

// roomsDir is outside the owner's home, whose path would tell his name. The
// system clears it of what nobody has used for days.
func roomsDir() (string, error) {
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", err
	}
	return filepath.Join(tmp, "alex-rooms"), nil
}

func roomOf(thread domain.ThreadID) (string, error) {
	rooms, err := roomsDir()
	return filepath.Join(rooms, domain.ComputeHash(string(thread))[:16]), err
}
