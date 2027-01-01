package hub

import (
	"context"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

func primaryTier(tiers []domain.ModelTier) domain.ModelTier {
	t := tiers[slices.IndexFunc(tiers, func(t domain.ModelTier) bool { return t.IsDefault })]
	if t.Daily != nil {
		t.Candidates = slices.Clone(t.Candidates)
		t.Candidates[0] = *t.Daily
	}
	return t
}

func sharedModels(tiers []domain.ModelTier) domain.ModelTier {
	return tiers[slices.IndexFunc(tiers, func(t domain.ModelTier) bool { return t.ID == "workhorse" })]
}

// Resolve only on read. Old binaries still see the same array and valid
// executors. No device report, preview or restart writes preferences.
func resolvedModels(tiers []domain.ModelTier) []domain.ModelTier {
	models := sharedModels(tiers).ExecutorModels
	for _, t := range tiers {
		if t.Daily != nil && t.Daily.Follow == "executor" {
			t.Daily.Model = models[t.Daily.Harness]
		}
		for i, c := range t.Candidates {
			if c.Follow == "executor" {
				t.Candidates[i].Model = models[c.Harness]
			}
		}
	}
	main := primaryTier(tiers).Candidates[0]
	for _, t := range tiers {
		for i, c := range t.Candidates {
			if c.Follow != "default" {
				continue
			}
			c.Harness, c.Model, c.Listed = main.Harness, main.Model, main.Listed
			c.InheritedNodeIDs = main.AllowedNodeIDs
			if c.Effort == "" {
				c.Effort = main.Effort
			}
			t.Candidates[i] = c
		}
	}
	return tiers
}

type modelSupport int

const (
	supported modelSupport = iota
	unconfirmed
	unsupported
)

// An unlisted custom ID can still be tried. Once an ID is known, a device
// with a real catalog that omits it must not receive it. A failed probe is
// never evidence of support, even when the adapter supplied a fallback list.
func catalogSupport(nodes []domain.Node, candidates []domain.ModelCandidate) []map[domain.NodeID]modelSupport {
	out := make([]map[domain.NodeID]modelSupport, len(candidates))
	for i, c := range candidates {
		state := make(map[domain.NodeID]modelSupport)
		out[i] = state
		if implicitModel(c.Harness, c.Model) {
			continue
		}
		known := c.Listed
		var missing []domain.NodeID
		for _, n := range nodes {
			cat := catalogOf(n, c.Harness)
			if unlisted(n, c.Harness) || len(cat.Models) == 0 || strings.Contains(cat.Source, "fallback") {
				state[n.ID] = unconfirmed
				continue
			}
			ids := make([]string, len(cat.Models))
			for j, m := range cat.Models {
				ids[j] = m.ID
			}
			at := nameAmong(ids, cat.DefaultModel, c.Model)
			if at < 0 {
				missing = append(missing, n.ID)
				continue
			}
			known = true
			efforts := cat.Models[at].SupportedEfforts
			if efforts == nil {
				efforts = cat.SupportedEfforts
			}
			if effort := effortOn(n, c.Harness, c.Model, c.Effort); effort != "" && len(efforts) > 0 && !slices.Contains(efforts, effort) {
				state[n.ID] = unsupported
			}
		}
		if !known {
			// No catalog knows a custom name. Keep the owner's order.
			clear(state)
		} else {
			for _, id := range missing {
				state[id] = unsupported
			}
		}
	}
	return out
}

// A preview has no project or directory. All remaining checks, including
// cooldown, refusal, device restrictions and load, run in the real selector.
func previewModels(h *Hub, from choices) map[string]any {
	out, tiers, mode := map[string]any{}, from.tiers, domain.PermissionMode(ownerDefaults(from.config).DefaultPermission)
	if primaryTier(tiers).Daily != nil {
		tiers = append(slices.Clone(tiers), domain.ModelTier{ID: "default"})
	}
	for _, tier := range tiers {
		n, c, fell, err := pickFor(h, from, tier.ID, "", "", modelPick{}, nil, domain.Session{PermissionMode: mode}, nil)
		if err != nil && mode == domain.PermBypass {
			n, c, fell, err = pickFor(h, from, tier.ID, "", "", modelPick{}, nil, domain.Session{PermissionMode: domain.PermAuto}, nil)
		}
		if err != nil {
			out[tier.ID] = map[string]any{"reason": err.Error()}
			continue
		}
		out[tier.ID] = map[string]any{"node": n.ID, "candidate": c, "fallback": fell}
	}
	return out
}

// Only sessions known to have inherited the primary get a switch offer.
// A tier name on its own is insufficient: old clients also sent it with
// hand-picked models. Never infer consent from matching model strings.
func followsDefault(ctx context.Context, h *Hub, id domain.SessionID) bool {
	v, _ := h.store.GetSystemState(ctx, "inherits-model:"+string(id))
	return v == "1"
}

func rememberModel(ctx context.Context, h *Hub, req SendRequest, prior *domain.Session, s domain.Session, fallback bool) error {
	if prior != nil && s.ID == prior.ID {
		return nil
	}
	inherited := req.UseDefault
	if prior != nil && prior.Harness == s.Harness && prior.Model == s.Model {
		inherited = followsDefault(ctx, h, prior.ID)
	} else if prior == nil && !fallback && req.Model == "" && req.Harness == "" && s.Tier != "" {
		main := primaryTier(h.GetModelTiers(ctx))
		inherited = s.Tier == "default" || main.Daily == nil && s.Tier == main.ID
	}
	if !inherited {
		return nil
	}
	return h.store.SetSystemState(ctx, "inherits-model:"+string(s.ID), "1")
}

// The button commits to the model shown, on the current device unless the
// owner picked another. Recheck after placement, including for queued words.
func checkDefaultSwitch(ctx context.Context, h *Hub, req SendRequest, last *domain.Session, n domain.Node, runs domain.HarnessKind, model string) error {
	main := primaryTier(h.GetModelTiers(ctx)).Candidates[0]
	if last == nil || !followsDefault(ctx, h, last.ID) || main.Harness != runs || !sameModel(main.Model, model) {
		return say.Errorf("默认模型或对话已变，请刷新后重新选择")
	}
	if (req.NodeName == "" && last.NodeID != n.ID) || (req.NodeName != "" && req.NodeName != n.Name && req.NodeName != string(n.ID)) || !allowed(main, n) {
		return say.Errorf("请先选择支持默认模型的设备")
	}
	nodes, err := h.nodes.byLoad(ctx)
	if err != nil {
		return err
	}
	if catalogSupport(nodes, []domain.ModelCandidate{main})[0][n.ID] == unsupported || slices.Contains(refusedModels(ctx, h, n.ID, runs), nameOn(n, runs, model)) {
		return say.Errorf("请先选择支持默认模型的设备")
	}
	return nil
}
