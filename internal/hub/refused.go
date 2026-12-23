package hub

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/version"
)

// refuse remembers that a device came with a program that cannot talk to this one.
// The device keeps trying, so nothing has to survive a restart of the Hub.
func (nh *NodeHub) refuse(ctx context.Context, id domain.NodeID, p protocol.NodeRegisterParams) {
	nh.mu.Lock()
	last, known := nh.refused[id]
	nh.refused[id] = p.ProtocolVersion
	_, online := nh.conns[id]
	nh.mu.Unlock()
	if online || (known && last == p.ProtocolVersion) {
		return
	}
	deviceLog.Printf("node %q speaks protocol %d and this Hub %d", id, p.ProtocolVersion, version.ProtocolVersion)
	if p.Version != "" {
		_ = nh.store.SetNodeProgram(ctx, id, p.Version, p.Commit)
	}
	nh.notifyNodeChange(ctx, id, false)
}

// stranger remembers that somebody used the name of a device without its credentials.
func (nh *NodeHub) stranger(ctx context.Context, id domain.NodeID) {
	nh.mu.Lock()
	_, known := nh.strangers[id]
	nh.strangers[id] = time.Now()
	nh.mu.Unlock()
	if known {
		return
	}
	deviceLog.Printf("somebody came as node %q with credentials it was not given", id)
	ctx = context.WithoutCancel(ctx)
	nh.strangerChanged(ctx, id)
	time.AfterFunc(nh.noticeFor, func() { nh.forgetStranger(ctx, id) })
}

func (nh *NodeHub) forgetStranger(ctx context.Context, id domain.NodeID) {
	nh.mu.Lock()
	last, known := nh.strangers[id]
	left := nh.noticeFor - time.Since(last)
	if left <= 0 {
		delete(nh.strangers, id)
	}
	nh.mu.Unlock()
	if known && left <= 0 {
		nh.strangerChanged(ctx, id)
	} else if known {
		time.AfterFunc(left, func() { nh.forgetStranger(ctx, id) })
	}
}

// strangerChanged has the pages ask again. They say nothing of it on a connected device.
func (nh *NodeHub) strangerChanged(ctx context.Context, id domain.NodeID) {
	if !nh.IsOnline(id) {
		nh.notifyNodeChange(ctx, id, false)
	}
}

// whyRefused is for the owner, and nil for a device that may come in.
func (nh *NodeHub) whyRefused(id domain.NodeID) *domain.Refusal {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	if _, online := nh.conns[id]; online {
		return nil
	}
	if spoken, ok := nh.refused[id]; ok && spoken < version.ProtocolVersion {
		return &domain.Refusal{Why: say.T("这台设备上的 Alex 版本太旧，和这里连不上。在那台电脑上更新并重新启动 Alex 就能连上")}
	} else if ok {
		return &domain.Refusal{Why: say.T("这台设备上的 Alex 版本比这里新，连不上。把这里的 Alex 更新到同一版，设备会自己连回来")}
	}
	if last, ok := nh.strangers[id]; ok {
		return &domain.Refusal{Stranger: true, Why: say.T("有一台电脑用不对的凭据来连，最近一次在 %s，没有让它连上。如果那就是这台设备，点「配对设备」填同一个名字，再到那台电脑上运行给出的命令", last.Local().Format("15:04"))}
	}
	return nil
}
