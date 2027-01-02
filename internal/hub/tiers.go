package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

const modelTiersKey = "model_tiers"

// What the tier said it is for before, kept with the tiers he changed. The first
// promised sorting and summaries, which nothing ever gave it.
var (
	fastDescription     = say.Later("巡检、整理这类轻活；新建的定时任务默认用它；新对话会用它起标题")
	oldFastDescriptions = []string{"巡检、整理这类轻活；新建的定时任务默认用它；新对话会用它起标题，第一句和回答的开头会发给其中单次花费小的那个", "消息分流、会话标题摘要、WorkingStateLedger 压缩", "巡检、整理这类轻活；新建的定时任务默认用它"}
)

var validTierIDs = []string{"frontier", "workhorse", "review", "fast"}

// DefaultModelTiers returns the 4 canonical Alex model tiers.
// Model strings default to "" so each CLI uses its own probed default until customized by the owner.
func DefaultModelTiers() []domain.ModelTier {
	return []domain.ModelTier{
		{
			ID:          "frontier",
			Name:        say.Later("最强推理"),
			Description: say.Later("复杂架构设计、长程 Mission 拆解、疑难问题排查"),
			IsDefault:   false,
			Candidates: []domain.ModelCandidate{
				{Harness: domain.HarnessCodex, Model: "", Effort: "high"},
				{Harness: domain.HarnessCC, Model: "", Effort: "xhigh"},
			},
		},
		{
			ID:          "workhorse",
			References:  true,
			Name:        say.Later("日常主力"),
			Description: say.Later("日常对话、代码修改与测试主链路，质量与速度平衡"),
			IsDefault:   true,
			Candidates: []domain.ModelCandidate{
				{Harness: domain.HarnessCodex, Model: "", Effort: "medium"},
				{Harness: domain.HarnessCC, Model: "", Effort: "medium"},
			},
		},
		{
			ID:          "review",
			Name:        say.Later("独立把关"),
			Description: say.Later("换异构模型做代码复核与验收，避免同一模型的盲区"),
			IsDefault:   false,
			Candidates: []domain.ModelCandidate{
				{Harness: domain.HarnessCC, Model: "", Effort: "high"},
				{Harness: domain.HarnessCodex, Model: "", Effort: "high"},
			},
		},
		{
			ID:          "fast",
			Name:        say.Later("便宜快速"),
			Description: fastDescription,
			IsDefault:   false,
			Candidates: []domain.ModelCandidate{
				{Harness: domain.HarnessCodex, Follow: "default", Effort: "low"},
				{Harness: domain.HarnessCC, Model: "", Effort: "low"},
			},
		},
	}
}

// spoken puts the names the tiers came with into the owner's language. What he
// wrote himself stays. They are stored in Chinese whatever the language.
func spoken(tiers []domain.ModelTier) []domain.ModelTier {
	for _, def := range DefaultModelTiers() {
		for i := range tiers {
			if t := &tiers[i]; t.ID == def.ID {
				if t.Name == def.Name {
					t.Name = say.T(def.Name)
				}
				if t.Description == def.Description {
					t.Description = say.T(def.Description)
				}
			}
		}
	}
	return tiers
}

func (h *Hub) GetModelTiers(ctx context.Context) []domain.ModelTier {
	return resolvedModels(savedModels(ctx, h))
}

// Missing tiers never had a choice. Keep every saved candidate, even a blank
// model (old versions also used blank for an explicit device default).
func savedModels(ctx context.Context, h *Hub) []domain.ModelTier {
	defaults := DefaultModelTiers()
	raw, err := h.store.GetSystemState(ctx, modelTiersKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return defaults
	}
	var saved []domain.ModelTier
	if err := json.Unmarshal([]byte(raw), &saved); err != nil || len(saved) == 0 {
		return defaults
	}
	byID := make(map[string]domain.ModelTier, len(saved))
	for _, t := range saved {
		byID[t.ID] = t
	}
	out := make([]domain.ModelTier, 0, len(defaults))
	hasDefault := false
	for _, def := range defaults {
		if got, ok := byID[def.ID]; ok && len(got.Candidates) > 0 {
			if strings.TrimSpace(got.Name) == "" {
				got.Name = def.Name
			}
			if slices.Contains(oldFastDescriptions, got.Description) {
				got.Description = fastDescription
			}
			if got.IsDefault {
				hasDefault = true
			}
			out = append(out, got)
		} else {
			def.IsDefault = false
			out = append(out, def)
		}
	}
	if !hasDefault {
		for i := range out {
			if out[i].ID == "workhorse" {
				out[i].IsDefault = true
				break
			}
		}
	}
	return out
}

func (h *Hub) UpdateModelTier(ctx context.Context, tierID string, patch domain.ModelTier) ([]domain.ModelTier, error) {
	defer meetTurn(h, modelTiersKey)()
	if !slices.Contains(validTierIDs, tierID) {
		return nil, fmt.Errorf("unknown tier id %q (must be one of: %s)", tierID, strings.Join(validTierIDs, ", "))
	}
	if len(patch.Candidates) == 0 {
		return nil, fmt.Errorf("tier %q must have at least one candidate", tierID)
	}
	cleanCands := make([]domain.ModelCandidate, 0, len(patch.Candidates))
	for _, c := range patch.Candidates {
		hk := domain.HarnessKind(strings.TrimSpace(string(c.Harness)))
		if hk == "" {
			return nil, fmt.Errorf("candidate harness required")
		}
		model := strings.TrimSpace(c.Model)
		if strings.EqualFold(model, "default") {
			model = ""
		}
		effort := strings.TrimSpace(c.Effort)
		if strings.EqualFold(effort, "default") {
			effort = ""
		}
		switch c.Follow {
		case "default", "executor":
			model = ""
			c.Listed = false
		case "":
		default:
			return nil, fmt.Errorf("unknown model reference %q", c.Follow)
		}
		cleanCands = append(cleanCands, domain.ModelCandidate{
			Follow:         c.Follow,
			Listed:         c.Listed,
			Harness:        hk,
			Model:          model,
			Effort:         effort,
			AllowedNodeIDs: c.AllowedNodeIDs,
		})
	}

	// The page sends back the names it was shown.
	for _, def := range DefaultModelTiers() {
		if def.ID == tierID && say.Is(strings.TrimSpace(patch.Name), def.Name) {
			patch.Name = def.Name
		}
		if def.ID == tierID && say.Is(strings.TrimSpace(patch.Description), def.Description) {
			patch.Description = def.Description
		}
	}
	tiers := savedModels(ctx, h)
	for i := range tiers {
		if tiers[i].ID == tierID {
			if name := strings.TrimSpace(patch.Name); name != "" {
				tiers[i].Name = name
			}
			tiers[i].Description = strings.TrimSpace(patch.Description)
			if tierID == "workhorse" {
				if patch.ExecutorModels != nil {
					tiers[i].ExecutorModels = patch.ExecutorModels
				}
				if patch.DeskTier != "" {
					if patch.DeskTier != "default" && !slices.Contains(validTierIDs, patch.DeskTier) {
						return nil, fmt.Errorf("unknown desk tier")
					}
					tiers[i].DeskTier = patch.DeskTier
				}
			}
			tiers[i].Candidates = cleanCands
			if patch.IsDefault {
				tiers[i].IsDefault = true
			}
		} else if patch.IsDefault {
			tiers[i].Daily = nil
			tiers[i].IsDefault = false
		}
	}
	return persistModels(ctx, h, tiers, tierID)
}

func persistModels(ctx context.Context, h *Hub, tiers []domain.ModelTier, tierID string) ([]domain.ModelTier, error) {
	for i := range tiers {
		if tiers[i].ID == "workhorse" {
			tiers[i].References = true
		}
	}
	if primaryTier(tiers).Candidates[0].Follow == "default" {
		return nil, fmt.Errorf("a default model cannot follow itself")
	}
	b, err := json.Marshal(tiers)
	if err != nil {
		return nil, err
	}
	if err := h.store.SetSystemState(ctx, modelTiersKey, string(b)); err != nil {
		return nil, err
	}
	h.bus.Publish("tiers.updated", map[string]any{"tier_id": tierID})
	return resolvedModels(tiers), nil
}

// choices is what a device and a model are picked by, read once for all that is picked
// together: a page that shows who each tier would go to, or a turn that tries again.
type choices struct {
	tiers     []domain.ModelTier
	config    domain.RuntimeConfig
	nodes     []domain.Node // see byLoad
	available availability
	refused   refusals
	err       error // without the devices or what he removed, nothing may be picked
}

func readChoices(ctx context.Context, h *Hub) (c choices) {
	c.tiers, c.config = h.GetModelTiers(ctx), h.GetRuntimeConfig(ctx)
	c.refused, _ = h.store.SystemStates(ctx, refusedPrefix)
	if c.nodes, c.err = h.nodes.byLoad(ctx); c.err == nil {
		c.available, c.err = h.nodes.availability(ctx)
	}
	return c
}

// resolveTierCandidate finds who runs a turn. stay is the session it had so far,
// as much of it as counts, with the permission that the turn is to run in.
func (h *Hub) resolveTierCandidate(
	ctx context.Context, tierID, overrideNode string, overrideHarness domain.HarnessKind,
	reqLabels map[string]string, stay domain.Session, among spots,
) (domain.Node, domain.ModelCandidate, bool, error) {
	return h.resolveTierModel(ctx, tierID, overrideNode, overrideHarness, modelPick{}, reqLabels, stay, among)
}

type modelPick struct{ model, effort string }

func (h *Hub) resolveTierModel(ctx context.Context, tierID, overrideNode string, overrideHarness domain.HarnessKind, model modelPick, reqLabels map[string]string, stay domain.Session, among spots) (domain.Node, domain.ModelCandidate, bool, error) {
	return pickFor(h, readChoices(ctx, h), tierID, overrideNode, overrideHarness, model, reqLabels, stay, among)
}

func pickFor(h *Hub, from choices, tierID, overrideNode string, overrideHarness domain.HarnessKind, model modelPick, reqLabels map[string]string, stay domain.Session, among spots) (domain.Node, domain.ModelCandidate, bool, error) {
	// A tier selects a model, not a different default workstation. Give
	// an existing session, explicit target and placement labels priority.
	if stay.NodeID == "" && overrideNode == "" && len(reqLabels) == 0 {
		stay.NodeID = from.defaultNode(h, stay.CWD, "", among)
	}
	return pickExcluding(h, from, tierID, overrideNode, overrideHarness, model, reqLabels, nil, stay, among)
}

func pickExcluding(
	h *Hub,
	from choices,
	tierID string,
	overrideNode string,
	overrideHarness domain.HarnessKind,
	pick modelPick,
	reqLabels map[string]string,
	fits func(domain.ModelCandidate, domain.Node) bool,
	stay domain.Session,
	among spots,
) (domain.Node, domain.ModelCandidate, bool, error) {
	if from.err != nil {
		return domain.Node{}, domain.ModelCandidate{}, false, from.err
	}
	tiers, nodes, available := from.tiers, from.nodes, from.available
	var tier *domain.ModelTier
	if tierID == "" || tierID == "default" {
		daily := primaryTier(tiers)
		tier = &daily
	} else {
		for i := range tiers {
			if tiers[i].ID == tierID {
				tier = &tiers[i]
				break
			}
		}
	}
	if tier == nil {
		return domain.Node{}, domain.ModelCandidate{}, false, fmt.Errorf("unknown model tier %q", tierID)
	}

	// Build effective candidate list. When overrideHarness is set, never reuse another harness's model ID.
	candidates := slices.Clone(tier.Candidates) // what is asked for is written into them
	if overrideHarness != "" {
		matched := make([]domain.ModelCandidate, 0, len(tier.Candidates))
		for _, cand := range tier.Candidates {
			if cand.Harness == overrideHarness {
				matched = append(matched, cand)
			}
		}
		if len(matched) > 0 {
			candidates = matched
		} else {
			firstEffort := ""
			if len(tier.Candidates) > 0 {
				firstEffort = tier.Candidates[0].Effort
			}
			candidates = []domain.ModelCandidate{
				{Harness: overrideHarness, Model: sharedModels(tiers).ExecutorModels[overrideHarness], Effort: firstEffort},
			}
		}
	}

	// Apply exclusions to what will actually be sent, including an
	// explicit replacement for a removed model in the saved tier.
	if pick.effort != "" {
		for i := range candidates {
			candidates[i].Effort = canonicalEffort(pick.effort)
		}
	}
	if overrideModel := pick.model; overrideModel != "" {
		for i := range candidates {
			candidates[i].Listed = false
			candidates[i].Model = overrideModel
			if strings.EqualFold(overrideModel, "default") {
				candidates[i].Model = ""
			}
		}
	}
	support := catalogSupport(nodes, candidates)
	var excluded error
	// Pass 0: the executor a conversation is on, even in cooldown. No other knows what was said there.
	// Pass 1: healthy / half_open (skip active cooldown circuit-broken pairs).
	// Pass 2: also one that did not list its models. It may be slow, or broken.
	// Pass 3: allow even blocked pairs as last resort so requests don't silently dead-end.
	passes := 4
	if fits != nil {
		passes = 3 // nobody asked for this one, so it does not go where it would not run
	}
	for pass := range passes {
		for idx, cand := range candidates {
			wantHarness := cand.Harness
			if pass == 0 && (wantHarness != stay.Harness || !sameModel(cand.Model, stay.Model)) {
				continue
			}
			eligible := make([]domain.Node, 0, len(nodes))
			for _, n := range nodes {
				if !allowed(cand, n) || notThere(n, wantHarness, stay.PermissionMode) != nil {
					continue
				}
				if support[idx][n.ID] == unsupported {
					if among.has(n.ID) && (overrideNode == "" || overrideNode == n.Name || overrideNode == string(n.ID)) {
						excluded = feishu.RefusalError(say.T("%s 不支持所选型号或思考强度，请更换模型或选择其他设备", n.Name))
					}
					continue
				}
				if _, why := available.model(n, wantHarness, cand.Model); why != nil {
					excluded = why
					continue
				}
				if fits != nil && !fits(cand, n) {
					continue
				}
				refused := pass < 3 && slices.Contains(from.refused.of(n.ID, wantHarness), nameOn(n, wantHarness, cand.Model))
				switch {
				case refused,
					pass == 0 && (n.ID != stay.NodeID || effortOn(n, wantHarness, cand.Model, cand.Effort) != stay.Effort || stay.Status == domain.SessionFailed && unlisted(n, wantHarness)),
					pass == 1 && (unlisted(n, wantHarness) || support[idx][n.ID] == unconfirmed),
					(pass == 1 || pass == 2) && h.circuit != nil && h.circuit.IsBlocked(n.ID, wantHarness):
					continue
				}
				if n.ID == stay.NodeID {
					n.ActiveSlots = -1
				}
				eligible = append(eligible, n)
			}
			n, err := SelectNodeForTask(eligible, h.nodes.IsOnline, SelectionRequest{PreferredNode: domain.NodeID(overrideNode), Harness: wantHarness, Labels: reqLabels, Among: among})
			if err == nil {
				if cand.Model = nameOn(n, wantHarness, cand.Model); pass == 0 {
					cand.Model = stay.Model // there may be more than one way to it
				}
				return n, cand, idx > 0, nil
			}
		}
	}
	if mode := stay.PermissionMode; mode != "" {
		stay.PermissionMode = ""
		if n, c, _, err := pickExcluding(h, from, tierID, overrideNode, overrideHarness, pick, reqLabels, fits, stay, among); err == nil {
			why := notThere(n, c.Harness, mode)
			if why != nil && overrideHarness == "" {
				why = feishu.RefusalError(say.T("现在没有别的执行器能用。%s", why.Error()))
			}
			return domain.Node{}, domain.ModelCandidate{}, false, why
		}
	}
	if excluded != nil {
		return domain.Node{}, domain.ModelCandidate{}, false, excluded
	}
	var runs []domain.HarnessKind
	may := spots{}
	for _, c := range candidates {
		runs = append(runs, c.Harness)
		for _, n := range nodes {
			if among.has(n.ID) && allowed(c, n) {
				may[n.ID] = spot{}
			}
		}
	}
	return domain.Node{}, domain.ModelCandidate{}, false, missing(nodes, h.nodes.IsOnline, SelectionRequest{
		PreferredNode: domain.NodeID(overrideNode), Labels: reqLabels, Isolation: reqLabels["isolation"], Among: may}, runs...)
}

func allowed(c domain.ModelCandidate, n domain.Node) bool {
	within := func(ids []domain.NodeID) bool {
		return len(ids) == 0 || slices.Contains(ids, n.ID) || slices.Contains(ids, domain.NodeID(n.Name))
	}
	return within(c.AllowedNodeIDs) && within(c.InheritedNodeIDs)
}

func canonicalEffort(raw string) string {
	if norm := adapter.NormalizeCanonicalEffort(raw); norm != "default" {
		return norm
	}
	return ""
}

func (h *Hub) enrichNode(ctx context.Context, n *domain.Node) {
	if h.nodes.IsOnline(n.ID) {
		n.Status = domain.NodeOnline
	} else {
		n.Status = domain.NodeOffline
	}
	n.Refused = h.nodes.whyRefused(n.ID)
	n.Upgrade, n.Follow = h.upgradeOf(ctx, n.ID), keepOf(ctx, h, n.ID).Follow
	h.nodes.describe(n)
	tellMore(ctx, h, n.Doing)
	h.slots.describe(n)
	if since, err := h.store.GetNodeSince(ctx, n.ID); err == nil {
		n.StartedAt, n.BootedAt = since.Program, since.Computer
	}
	for i := range n.Harnesses {
		if refused := refusedModels(ctx, h, n.ID, n.Harnesses[i].Harness); len(refused) > 0 {
			more := map[string]any{"refused_models": refused}
			maps.Copy(more, n.Harnesses[i].Capabilities)
			n.Harnesses[i].Capabilities = more
		}
		switch n.Harnesses[i].Status {
		case "needs_auth":
			n.Harnesses[i].Health = &domain.HarnessHealth{
				State:     domain.HealthNeedsAuth,
				Note:      "sign in required on node",
				UpdatedAt: h.now(),
			}
		case "degraded":
			n.Harnesses[i].Health = &domain.HarnessHealth{
				State:     domain.HealthDegraded,
				Note:      "harness probe degraded (fallback catalog)",
				UpdatedAt: h.now(),
			}
		default:
			st := h.circuit.State(n.ID, n.Harnesses[i].Harness)
			n.Harnesses[i].Health = &st
		}
	}
}
