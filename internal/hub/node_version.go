package hub

import (
	"errors"

	"github.com/open-alex/alex/internal/capability"
	"github.com/open-alex/alex/internal/collab"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A device that does not report its version also ignores requests it does not
// know, so these would only end in a timeout. They were added after 3.0.0 and
// the owner can repeat them after an update. Requests a conversation depends on
// are left out: many of these devices do answer them.
var refusedForOldDevice = []string{
	protocol.MethodRepositoryMap, protocol.MethodRepoScan, protocol.MethodSkillSource, capability.Method, collab.ModelMethod,
}

// Shown to the owner as it is.
var errOldDevice = errors.New("这台设备上的 Alex 版本太旧，更新后再试")

func (nh *NodeHub) outdated(id domain.NodeID) bool {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	c := nh.conns[id]
	return c != nil && c.registered && c.version == ""
}

// reasonOr names an old device and otherwise keeps the caller's own text.
func reasonOr(err error, text string) string {
	if errors.Is(err, errOldDevice) {
		return err.Error()
	}
	return text
}
