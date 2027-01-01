package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// A CLI may list models the account cannot use: behind a gateway it lists all
// the gateway knows, and nothing tells them apart. So what one was refused with
// is kept, by device and executor, until the model works or the owner has the
// list read again. An empty name is the one the executor uses by itself.
func refusedModels(ctx context.Context, h *Hub, node domain.NodeID, runs domain.HarnessKind) []string {
	raw, _ := h.store.GetSystemState(ctx, refusedKey(node, runs))
	return refusals{circuitKey(node, runs): raw}.of(node, runs)
}

const refusedPrefix = "refused-models:"

func refusedKey(node domain.NodeID, runs domain.HarnessKind) string {
	return refusedPrefix + circuitKey(node, runs)
}

// refusals is the same for every device and executor.
type refusals map[string]string

func (r refusals) of(node domain.NodeID, runs domain.HarnessKind) (list []string) {
	_ = json.Unmarshal([]byte(r[circuitKey(node, runs)]), &list)
	return list
}

// tierFor is the tier a turn goes by. Said again in a conversation whose model
// was refused, "go on" would only fail once more, so the tier picks another one.
func tierFor(ctx context.Context, h *Hub, req SendRequest, runs domain.HarnessKind, last *domain.Session) string {
	tier := strings.TrimSpace(req.Tier)
	// An explicit "auto" asks for any usable executor, including one
	// outside the configured chain. Omitting it inherits the daily choice.
	if last == nil && tier == "" && req.Harness == "" && req.Model == "" && (req.Channel == "cli" || req.Channel == "web") {
		cfg := h.GetRuntimeConfig(ctx)
		if cfg.DefaultHarness == "" && cfg.DefaultModel == "" && cfg.DefaultEffort == "" {
			return "default"
		}
	}
	if last != nil && req.feishuRoute != nil && runs == "" && req.Model == "" && !slices.Contains(refusedModels(ctx, h, last.NodeID, last.Harness), last.Model) {
		// An inherited model survives a settings edit. If its executor has
		// actually failed and no longer reports its catalog, is gone from the
		// device or would not ask first although it has to, let the original
		// tier find a working fallback, just as for a refused model.
		if n, err := h.store.GetNode(ctx, last.NodeID); err == nil && (last.Status == domain.SessionFailed && unlisted(n, last.Harness) ||
			!IsHarnessReady(n, last.Harness) || req.PermissionMode != domain.PermBypass && notThere(n, last.Harness, req.PermissionMode) != nil) {
			return cmp.Or(last.Tier, tier)
		}
		return ""
	}
	if tier != "" || last == nil || runs != "" || strings.TrimSpace(req.Model) != "" || !slices.Contains(refusedModels(ctx, h, last.NodeID, last.Harness), last.Model) {
		return tier
	}
	if last.Tier != "" {
		return last.Tier
	}
	tiers := h.GetModelTiers(ctx)
	return tiers[max(0, slices.IndexFunc(tiers, func(t domain.ModelTier) bool { return t.IsDefault }))].ID
}

// noteModel keeps whether the model of a turn was refused. Only a turn that got
// an answer says that it was not, so a turn that broke otherwise changes nothing.
func noteModel(ctx context.Context, h *Hub, sess domain.Session, refused bool) {
	list := refusedModels(ctx, h, sess.NodeID, sess.Harness)
	if slices.Contains(list, sess.Model) == refused {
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
