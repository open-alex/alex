package hub

import (
	"path/filepath"

	"github.com/open-alex/alex/internal/domain"
)

// WorkdirLockKey returns the canonical mutex key for a (node, directory) pair.
func WorkdirLockKey(nodeID domain.NodeID, cwd string) string {
	return string(nodeID) + "|" + filepath.Clean(cwd)
}
