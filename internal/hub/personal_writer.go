package hub

import (
	"context"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// draftTier writes drafts from the personal archive when nothing else was picked.
const draftTier = "fast"

// draftWriter tells the owner who gets a message as things are now.
type draftWriter struct {
	Node    domain.NodeID
	Harness domain.HarnessKind
	Model   string
}

// pickWriter finds who drafts: the first of the tier that has a device, like for
// any other single question. A delegation may keep to one device, and a profile
// to its own devices and models. Nobody outside of that is ever asked.
func pickWriter(ctx context.Context, h *Hub, rule store.PersonalRule, p domain.Profile) (ClassifierCandidate, domain.NodeID, bool) {
	from := readChoices(ctx, h)
	from.nodes = slices.DeleteFunc(slices.Clone(from.nodes), func(n domain.Node) bool {
		return rule.Executor != "" && n.ID != rule.Executor || !profileHas(p, n.ID)
	})
	for _, c := range from.writers(rule.Tier, p) {
		if id, err := from.questionDevice(h, c, true); err == nil {
			return ClassifierCandidate{ModelCandidate: c}, id, true
		}
	}
	return ClassifierCandidate{}, "", false
}

func (from choices) writers(tier string, p domain.Profile) (list []domain.ModelCandidate) {
	for _, m := range p.Models {
		list = append(list, domain.ModelCandidate{Harness: domain.HarnessKind(m.Harness), Model: m.Model})
	}
	if tier == "" {
		tier = draftTier
	}
	if i := slices.IndexFunc(from.tiers, func(t domain.ModelTier) bool { return t.ID == tier }); i >= 0 && len(list) == 0 {
		list = slices.Clone(from.tiers[i].Candidates)
	}
	list = slices.DeleteFunc(list, func(c domain.ModelCandidate) bool {
		_, answers := askOverhead[c.Harness]
		return !answers
	})
	if tier == draftTier && len(p.Models) == 0 {
		// As for titles: who adds thousands of words to each question comes last.
		slices.SortStableFunc(list, func(a, b domain.ModelCandidate) int {
			return max(askOverhead[a.Harness], titleOverhead) - max(askOverhead[b.Harness], titleOverhead)
		})
	}
	return list
}

func profileHas(p domain.Profile, id domain.NodeID) bool {
	return len(p.Devices) == 0 || slices.ContainsFunc(p.Devices, func(d domain.ProfileItem) bool { return d.ID == string(id) })
}

func writerNow(ctx context.Context, h *Hub, rule store.PersonalRule, p domain.Profile) *draftWriter {
	c, node, ok := pickWriter(ctx, h, rule, p)
	if !ok {
		return nil
	}
	return &draftWriter{Node: node, Harness: c.Harness, Model: c.Model}
}
