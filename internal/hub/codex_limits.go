package hub

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// codexOnline tells whether Codex may use the network in one of the owner's own
// turns. A channel name, prompt or client-supplied flag cannot opt into it. Where
// Codex has to ask first, the device lets it ask for that as well.
func codexOnline(ctx context.Context, h *Hub, req SendRequest, th domain.Thread, to domain.Session) bool {
	return to.Harness == domain.HarnessCodex && (to.PermissionMode == domain.PermDefault || to.PermissionMode == domain.PermAuto) &&
		onlyChat(ctx, h, th) && to.CWD == "." && len(req.ScopeRoots) == 0
}

// notThere tells why an executor is not the one for a turn in this tier. Where the
// owner wants to be asked first, it would write and run commands without a word. And
// a device that is limited to certain directories may turn full access down.
func notThere(node domain.Node, harness domain.HarnessKind, mode domain.PermissionMode) error {
	switch {
	case mode == domain.PermBypass && !takesFull(node, harness):
		return fullAccessRefusal(node)
	case harness == domain.HarnessAgy && mode != domain.PermBypass && limited(node):
		return feishu.RefusalError(say.T("当前 agy 不支持设备要求的目录隔离，请使用可限制工作区的执行器。"))
	case mode != domain.PermDefault:
	case harness == domain.HarnessAgy:
		return feishu.RefusalError(say.T("Antigravity 动手之前不会问你，所以选「询问」时不交给它。换一个执行器，或者在网页上换一档权限再发"))
	case harness == domain.HarnessCodex && !canAsk(node, harness):
		return feishu.RefusalError(say.T("%s 上的 Alex 版本旧，Codex 在那里不会先问你再动手。先更新这台设备，或者在网页上换一档权限再发", node.Name))
	}
	return nil
}

// onToOneThatAsks switches away from Antigravity when it cannot ask first
// or keep to the directories required now. The page names the executor and
// the device it has with every sentence, so these are no choice of the owner's.
// If nobody asks there, it goes to a device that has the same directory.
func onToOneThatAsks(ctx context.Context, h *Hub, req *SendRequest, last *domain.Session) (why string) {
	tier := strings.TrimSpace(req.Tier)
	if last == nil || last.Harness != domain.HarnessAgy || req.Harness != "" && (req.Harness != last.Harness || tier != "") || req.PermissionMode == domain.PermBypass {
		return ""
	}
	previous, _ := h.store.GetNode(ctx, last.NodeID)
	if notThere(previous, last.Harness, req.PermissionMode) == nil {
		return ""
	}
	limitedAgy := limited(previous)
	if tier == "" {
		req.Tier, req.Harness, req.Model, req.Effort = cmp.Or(last.Tier, "default"), "", "", ""
	}
	if req.NodeName == "" || deviceCalled(ctx, h, req.NodeName) == last.NodeID {
		who := domain.Session{NodeID: last.NodeID, PermissionMode: req.PermissionMode}
		if _, _, _, nobody := h.resolveTierCandidate(ctx, req.Tier, string(last.NodeID), "", req.Labels, who, nil); nobody != nil {
			req.NodeName = string(last.NodeID) // where it says why, unless there is another one
			among, err := successors(ctx, h, *last)
			if n, _, _, e := h.resolveTierCandidate(ctx, req.Tier, "", "", req.Labels, who, among); err == nil && e == nil && n.ID != last.NodeID {
				req.NodeName, req.CWD = string(n.ID), cmp.Or(among[n.ID].dir, req.CWD)
				if limitedAgy {
					return say.T("Antigravity 不能限制工作目录，换到 %s 接着做", n.Name)
				}
				return say.T("Antigravity 动手之前不会问你，换到 %s 接着做", n.Name)
			}
		}
	}
	if limitedAgy {
		return say.T("Antigravity 不能限制工作目录，换了别的执行器接着做")
	}
	return say.T("Antigravity 动手之前不会问你，换了别的执行器接着做")
}

// A grant applies to the entire device. Older devices reported just the
// directories Claude and Codex can edit. The opt-in is per executor.
func limited(n domain.Node) bool {
	return slices.ContainsFunc(n.Harnesses, func(on domain.NodeHarness) bool {
		_, told := on.Capabilities["edits"]
		_, opted := on.Capabilities["full_access"]
		return told || opted
	})
}

// takesFull tells whether an executor works in full access on a device. Where the device
// is limited to certain directories the owner has to have said there that it may.
func takesFull(n domain.Node, kind domain.HarnessKind) bool {
	return !limited(n) || offersFull(n, kind)
}

func offersFull(n domain.Node, kind domain.HarnessKind) bool {
	return slices.ContainsFunc(n.Harnesses, func(on domain.NodeHarness) bool { return on.Harness == kind && fullHere(on) })
}

func fullHere(on domain.NodeHarness) bool { return on.Capabilities["full_access"] == true }

// A managed device needs both its own opt-in and a verified origin. Check
// again on dispatch because its grant may have changed while a turn waited.
func (h *Hub) acceptsFull(n domain.Node, kind domain.HarnessKind, by string) bool {
	managed, live := h.nodes.managedFull(n.ID, kind)
	if !managed && !limited(n) {
		return true
	}
	return live && offersFull(n, kind) && (by == protocol.ByOwner || by == protocol.ByTask)
}

func fullAccessRefusal(node domain.Node) error {
	return feishu.RefusalError(say.T("%s 限定了目录，不能用「完全放开」。换一台设备，或者改用「询问」或「自动」", node.Name))
}

// willing leaves out who is not the one for a turn in this tier.
func willing(n domain.Node, mode domain.PermissionMode) (list []domain.NodeHarness) {
	for _, on := range n.Harnesses {
		if notThere(n, on.Harness, mode) == nil {
			list = append(list, on)
		}
	}
	return list
}

// whereWilling leaves out the devices on which nobody is, or not the executor that
// was named, unless that is all of them. It matters only if no device was named.
func whereWilling(ctx context.Context, h *Hub, among spots, runs domain.HarnessKind, mode domain.PermissionMode, labels map[string]string) spots {
	nodes, err := h.nodes.byLoad(ctx)
	if mode != domain.PermDefault && mode != domain.PermBypass && runs != domain.HarnessAgy || err != nil {
		return among
	}
	left := spots{}
	// A willing executor on an unrelated device must not mask why none of
	// the devices with the requested labels can take the turn.
	isolation := strings.ToUpper(strings.TrimSpace(labels["isolation"]))
	for _, n := range nodes {
		if !labelsMatch(n.Labels, labels) || isolation != "" && EffectiveNodeIsolation(n) != isolation {
			continue
		}
		on := willing(n, mode)
		if runs != "" {
			on = slices.DeleteFunc(on, func(x domain.NodeHarness) bool { return x.Harness != runs })
		}
		if among.has(n.ID) && h.nodes.IsOnline(n.ID) && chooseDefaultHarness(on) != "" {
			left[n.ID] = among[n.ID]
		}
	}
	if len(left) == 0 {
		return among
	}
	return left
}

// nobodyWouldAsk tells whether a step of a mission was turned down because no
// device has anyone in its tier who would ask first. No device that comes back
// changes that, so the step has to fail and say why instead of waiting for good.
func nobodyWouldAsk(ctx context.Context, h *Hub, step store.MissionMailboxItem, mode domain.PermissionMode, err error) bool {
	var refused feishu.RefusalError
	nodes, unread := h.nodes.byLoad(ctx)
	if !errors.As(err, &refused) || unread != nil {
		return false
	}
	for _, t := range h.GetModelTiers(ctx) {
		if t.ID != step.Tier && (step.Tier != "default" || !t.IsDefault) {
			continue
		}
		for _, c := range t.Candidates {
			for _, n := range nodes {
				if (step.Harness == "" || step.Harness == string(c.Harness)) && allowed(c, n) && slices.ContainsFunc(willing(n, mode), func(on domain.NodeHarness) bool { return on.Harness == c.Harness }) {
					return false
				}
			}
		}
	}
	return true
}
