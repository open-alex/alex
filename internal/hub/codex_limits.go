package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const chatNetworkKey = "chat-network:"

// codexLimits tells whether Codex may go online by itself in a turn of session
// to. changed is why the prior session cannot go on with it: a native process
// retains its startup profile across turns and steering.
func codexLimits(ctx context.Context, h *Hub, req SendRequest, prior *domain.Session, to domain.Session, ownTalk bool) (network bool, changed string, err error) {
	if to.Harness != domain.HarnessCodex {
		return false, "", nil
	}
	// A channel name, prompt or client-supplied flag cannot opt into networking.
	// Where Codex has to ask first, the device lets it ask for that as well.
	network = ownTalk &&
		(to.PermissionMode == domain.PermDefault || to.PermissionMode == domain.PermAuto) &&
		req.missionItemID == "" && !req.coordinator && to.CWD == "." && len(req.ScopeRoots) == 0
	if prior != nil && prior.Harness == domain.HarnessCodex {
		was, err := h.store.GetSystemState(ctx, chatNetworkKey+string(prior.ID))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, "", err
		}
		if (was == "1") != network {
			changed = say.T("联网权限变了")
		}
	}
	return network, changed, nil
}

// asksThere tells why an executor is not the one for a turn in which the owner
// wants to be asked first: it would write and run commands there without a word.
func asksThere(node domain.Node, harness domain.HarnessKind, mode domain.PermissionMode) error {
	switch {
	case mode != domain.PermDefault:
	case harness == domain.HarnessAgy:
		return refusal(say.T("Antigravity 动手之前不会问你，所以选「询问」时不交给它。换一个执行器，或者在网页上换一档权限再发"))
	case harness == domain.HarnessCodex && !canAsk(node, harness):
		return refusal(say.T("%s 上的 Alex 版本旧，Codex 在那里不会先问你再动手。先更新这台设备，或者在网页上换一档权限再发", node.Name))
	}
	return nil
}

// onToOneThatAsks has a conversation go on with somebody else whose executor
// would not ask where the owner wants that now. The page names the executor and
// the device it has with every sentence, so these are no choice of the owner's.
// If nobody asks there, it goes to a device that has the same directory.
func onToOneThatAsks(ctx context.Context, h *Hub, req *SendRequest, last *domain.Session) (why string) {
	tier := strings.TrimSpace(req.Tier)
	if last == nil || last.Harness != domain.HarnessAgy || req.Harness != "" && (req.Harness != last.Harness || tier != "") || asksThere(domain.Node{}, last.Harness, req.PermissionMode) == nil {
		return ""
	}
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
				return say.T("Antigravity 动手之前不会问你，换到 %s 接着做", n.Name)
			}
		}
	}
	return say.T("Antigravity 动手之前不会问你，换了别的执行器接着做")
}

// willing leaves out who would not ask where the owner wants to be asked.
func willing(n domain.Node, mode domain.PermissionMode) (list []domain.NodeHarness) {
	for _, on := range n.Harnesses {
		if asksThere(n, on.Harness, mode) == nil {
			list = append(list, on)
		}
	}
	return list
}

// whereAsked leaves out the devices on which nobody would ask, unless that is
// all of them. It matters only if neither a device nor an executor was named.
func whereAsked(ctx context.Context, h *Hub, among spots, mode domain.PermissionMode) spots {
	nodes, err := h.nodes.byLoad(ctx)
	if mode != domain.PermDefault || err != nil {
		return among
	}
	left := spots{}
	for _, n := range nodes {
		if among.has(n.ID) && h.nodes.IsOnline(n.ID) && chooseDefaultHarness(willing(n, mode)) != "" {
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
	var refused refusal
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
