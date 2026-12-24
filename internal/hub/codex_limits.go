package hub

import (
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// asksThere refuses a turn in which the owner wants Codex to ask first, on a
// device whose program would let it write and run commands without a word.
func asksThere(node domain.Node, harness domain.HarnessKind, mode domain.PermissionMode) error {
	if harness != domain.HarnessCodex || mode != domain.PermDefault || canAsk(node, harness) {
		return nil
	}
	return refusal(say.T("%s 上的 Alex 版本旧，Codex 在那里不会先问你再动手。先更新这台设备，或者在网页上换一档权限再发", node.Name))
}
