package hub

import (
	"context"
	"slices"

	"github.com/open-alex/alex/internal/domain"
)

// draftTier reads the personal archive for the owner.
const draftTier = "fast"

// draftWriter tells the owner who gets a message as things are now.
type draftWriter struct {
	Node    domain.NodeID
	Harness domain.HarnessKind
	Model   string
}

// pickWriter finds who reads: the first of the tier that has a device, like for
// any other single question.
func pickWriter(ctx context.Context, h *Hub) (ClassifierCandidate, domain.NodeID, bool) {
	from := readChoices(ctx, h)
	for _, c := range from.writers() {
		if id, err := from.questionDevice(h, c, true); err == nil {
			return ClassifierCandidate{ModelCandidate: c}, id, true
		}
	}
	return ClassifierCandidate{}, "", false
}

func (from choices) writers() (list []domain.ModelCandidate) {
	if i := slices.IndexFunc(from.tiers, func(t domain.ModelTier) bool { return t.ID == draftTier }); i >= 0 {
		list = slices.Clone(from.tiers[i].Candidates)
	}
	list = slices.DeleteFunc(list, func(c domain.ModelCandidate) bool {
		_, answers := askOverhead[c.Harness]
		return !answers
	})
	// As for titles: who adds thousands of words to each question comes last.
	slices.SortStableFunc(list, func(a, b domain.ModelCandidate) int {
		return max(askOverhead[a.Harness], titleOverhead) - max(askOverhead[b.Harness], titleOverhead)
	})
	return list
}

func writerNow(ctx context.Context, h *Hub) *draftWriter {
	c, node, ok := pickWriter(ctx, h)
	if !ok {
		return nil
	}
	return &draftWriter{Node: node, Harness: c.Harness, Model: c.Model}
}
