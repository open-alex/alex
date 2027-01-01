package hub

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/open-alex/alex/internal/domain"
)

// selectNow and resolveNow pick for a turn that is to go out now. If nothing but
// what a device last said about an executor is in the way, the device looks again
// first: the owner may have signed in or repaired it since.
func selectNow(ctx context.Context, h *Hub, device domain.NodeID, runs domain.HarnessKind, labels map[string]string, among spots) (domain.Node, error) {
	n, err := h.nodes.SelectNode(ctx, device, runs, labels, among)
	if errors.As(err, new(unfit)) {
		lookAgain(ctx, h, device, runs, among)
		return h.nodes.SelectNode(ctx, device, runs, labels, among)
	}
	return n, err
}

func resolveNow(ctx context.Context, h *Hub, tier, device string, runs domain.HarnessKind, model modelPick, labels map[string]string, stay domain.Session, among spots) (domain.Node, domain.ModelCandidate, bool, error) {
	n, c, fell, err := h.resolveTierModel(ctx, tier, device, runs, model, labels, stay, among)
	if errors.As(err, new(unfit)) {
		lookAgain(ctx, h, domain.NodeID(device), runs, among)
		return h.resolveTierModel(ctx, tier, device, runs, model, labels, stay, among)
	}
	return n, c, fell, err
}

// lookAgain has every device in question look at the executors that are in the way.
func lookAgain(ctx context.Context, h *Hub, device domain.NodeID, runs domain.HarnessKind, among spots) {
	defer during(ctx, tookDevice)()
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return
	}
	var asked sync.WaitGroup
	for _, n := range nodes {
		named := device == "" || device == n.ID || device == domain.NodeID(n.Name)
		if !named || !among.has(n.ID) || !h.nodes.IsOnline(n.ID) || ctx.Value(nodeReadLoopKey{}) == n.ID {
			continue
		}
		if slices.ContainsFunc(n.Harnesses, func(x domain.NodeHarness) bool {
			return (runs == "" || x.Harness == runs) && !IsHarnessReady(n, x.Harness)
		}) {
			asked.Go(func() { _, _ = h.nodes.RequestRefreshCatalog(ctx, n.ID) })
		}
	}
	asked.Wait()
}
