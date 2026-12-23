package hub

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/open-alex/alex/internal/domain"
)

// A CLI may list models the account cannot use: behind a gateway it lists all
// the gateway knows, and nothing tells them apart. So what one was refused with
// is kept, by device and executor, until the model works or the owner has the
// list read again.
func refusedModels(ctx context.Context, h *Hub, node domain.NodeID, runs domain.HarnessKind) (list []string) {
	if raw, err := h.store.GetSystemState(ctx, refusedKey(node, runs)); err == nil {
		_ = json.Unmarshal([]byte(raw), &list)
	}
	return list
}

func refusedKey(node domain.NodeID, runs domain.HarnessKind) string {
	return "refused-models:" + circuitKey(node, runs)
}

// noteModel keeps whether the model of a turn was refused. Only a turn that got
// an answer says that it was not, so a turn that broke otherwise changes nothing.
func noteModel(ctx context.Context, h *Hub, sess domain.Session, refused bool) {
	list := refusedModels(ctx, h, sess.NodeID, sess.Harness)
	if sess.Model == "" || slices.Contains(list, sess.Model) == refused {
		return
	}
	if refused {
		list = append(list, sess.Model)
	} else {
		list = slices.DeleteFunc(list, func(m string) bool { return m == sess.Model })
	}
	raw, _ := json.Marshal(list)
	_ = h.store.SetSystemState(ctx, refusedKey(sess.NodeID, sess.Harness), string(raw))
	h.bus.Publish("node.updated", map[string]any{"node_id": sess.NodeID})
}

func forgetRefusedModels(ctx context.Context, h *Hub, n domain.Node) {
	for _, x := range n.Harnesses {
		_ = h.store.SetSystemState(ctx, refusedKey(n.ID, x.Harness), "")
	}
}
