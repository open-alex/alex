package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// readOpenRoots reads the directories of the owner's where this device's grant
// does not hold. He writes the list on the device; nothing the Hub, a chat or a
// project sends can add to it. It is a file of its own so that an older node,
// which refuses a grant with fields it does not know, simply passes it by.
func readOpenRoots(nodeDir string) ([]string, error) {
	b, err := os.ReadFile(filepath.Join(nodeDir, "open-roots.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var listed []string
	if err := json.Unmarshal(b, &listed); err != nil {
		return nil, fmt.Errorf("invalid open-roots.json")
	}
	node, err := filepath.EvalSymlinks(nodeDir)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	for i, root := range listed {
		real, err := filepath.EvalSymlinks(root)
		if err != nil || !filepath.IsAbs(root) || real == "/" || !isDir(real) ||
			protocol.IsWithinScopeRoots(node, []string{real}) || protocol.IsWithinScopeRoots(home, []string{real}) {
			return nil, fmt.Errorf("invalid open-roots.json directory %q", root)
		}
		listed[i] = real
	}
	return listed, nil
}

// inOpenRoots is whether all of these are spelled out in full and lie in an open directory.
func (d *Daemon) inOpenRoots(dirs ...string) bool {
	for _, dir := range dirs {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil || !filepath.IsAbs(dir) || filepath.Clean(dir) != real || !protocol.IsWithinScopeRoots(real, d.openRoots) {
			return false
		}
	}
	return len(dirs) > 0 && len(d.openRoots) > 0
}

// unheld is a turn short of full access that works in open directories alone. It
// goes as on a device without a grant, also where it carries words that are not
// the owner's own. Somebody in a group never comes this way, see outsiderBoundary,
// and full access keeps asking for his own word.
func (d *Daemon) unheld(p protocol.DispatchCommandParams, cwd string, scopes []string) bool {
	if d.grant == nil || p.BoundedWork || p.SkillDigest != "" || p.OnlyTool != "" || p.ObserveRepo != "" ||
		p.By == protocol.ByOutsider || domain.NormalizePermissionMode(p.PermissionMode) == domain.PermBypass {
		return false
	}
	dirs := []string{cwd}
	for _, scope := range scopes {
		if scope = strings.TrimSpace(scope); scope != "" && scope != "." {
			dirs = append(dirs, scope)
		}
	}
	return d.inOpenRoots(dirs...)
}
