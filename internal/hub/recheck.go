package hub

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/open-alex/alex/internal/domain"
)

// selectNow and resolveNow pick for a turn that is to go out now. If nothing but
// what a device last said about an executor is in the way, the device looks again
// first: the owner may have signed in or repaired it since.
func selectNow(ctx context.Context, h *Hub, device domain.NodeID, runs domain.HarnessKind, labels map[string]string, among spots) (domain.Node, error) {
	n, err := h.nodes.SelectNode(ctx, device, runs, labels, among)
	if lookAgain(ctx, h, err, device, runs, among) {
		return h.nodes.SelectNode(ctx, device, runs, labels, among)
	}
	return n, err
}

func resolveNow(ctx context.Context, h *Hub, tier, device string, runs domain.HarnessKind, labels map[string]string, stay domain.Session, among spots) (domain.Node, domain.ModelCandidate, bool, error) {
	n, c, fell, err := h.resolveTierCandidate(ctx, tier, device, runs, labels, stay, among)
	if lookAgain(ctx, h, err, domain.NodeID(device), runs, among) {
		return h.resolveTierCandidate(ctx, tier, device, runs, labels, stay, among)
	}
	return n, c, fell, err
}

// lookAgain tells whether another try may go better now.
func lookAgain(ctx context.Context, h *Hub, refused error, device domain.NodeID, runs domain.HarnessKind, among spots) bool {
	var none unfit
	if !errors.As(refused, &none) {
		return false
	}
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		return false
	}
	var back atomic.Bool
	var asked sync.WaitGroup
	for _, n := range nodes {
		named := device == "" || device == n.ID || device == domain.NodeID(n.Name)
		if !named || !among.has(n.ID) || !h.nodes.IsOnline(n.ID) || ctx.Value(nodeReadLoopKey{}) == n.ID {
			continue
		}
		off := func(hs []domain.NodeHarness) int {
			return len(slices.DeleteFunc(slices.Clone(hs), func(x domain.NodeHarness) bool {
				return runs != "" && x.Harness != runs || IsHarnessReady(domain.Node{Harnesses: hs}, x.Harness)
			}))
		}
		if before := off(n.Harnesses); before > 0 {
			asked.Go(func() {
				if hs, err := h.nodes.RequestRefreshCatalog(ctx, n.ID); err == nil && off(hs) < before {
					back.Store(true)
				}
			})
		}
	}
	asked.Wait()
	return back.Load()
}
