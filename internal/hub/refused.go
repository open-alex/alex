package hub

import (
	"context"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/version"
)

// strange stands for a device whose credentials are not the ones it was given.
const strange = -1

// refuse remembers that a device came with credentials that do not fit it, or with
// a program that cannot talk to this one. The device keeps trying, so nothing has
// to survive a restart of the Hub.
func (nh *NodeHub) refuse(ctx context.Context, id domain.NodeID, p protocol.NodeRegisterParams) {
	nh.mu.Lock()
	last, known := nh.refused[id]
	nh.refused[id] = p.ProtocolVersion
	_, online := nh.conns[id]
	nh.mu.Unlock()
	if online || (known && last == p.ProtocolVersion) {
		return
	}
	if p.ProtocolVersion == strange {
		deviceLog.Printf("node %q came with credentials it was not given", id)
	} else {
		deviceLog.Printf("node %q speaks protocol %d and this Hub %d", id, p.ProtocolVersion, version.ProtocolVersion)
	}
	if p.Version != "" {
		_ = nh.store.SetNodeProgram(ctx, id, p.Version, p.Commit)
	}
	nh.notifyNodeChange(ctx, id, false)
}

// whyRefused is the text for the owner, or empty for a device that may come in.
func (nh *NodeHub) whyRefused(id domain.NodeID) string {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	spoken, ok := nh.refused[id]
	if _, online := nh.conns[id]; online || !ok {
		return ""
	}
	if spoken == strange {
		return say.T("Alex 不认这台设备带来的凭据，连不上。点「配对设备」填同一个名字，再到那台电脑上运行给出的命令")
	}
	if spoken < version.ProtocolVersion {
		return say.T("这台设备上的 Alex 版本太旧，和这里连不上。在那台电脑上更新并重新启动 Alex 就能连上")
	}
	return say.T("这台设备上的 Alex 版本比这里新，连不上。把这里的 Alex 更新到同一版，设备会自己连回来")
}
