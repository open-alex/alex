package domain

import (
	"slices"
	"strings"
)

// The owner selects the existing goal and the fields to change. Extracted
// text cannot replace the plan, acceptance evidence or an execution binding.
func adoptSource(g GoalRevision, c GoalChange) (GoalRevision, error) {
	if c.ProjectIDs != nil || c.RelatedThreads != nil || c.Turn == "" || c.Thread == "" || c.Note == "" || c.Matter != "" || c.Vision != "" || c.Parent != "" ||
		c.Evidence != "" || c.Expires != "" || c.Blocker != "" || c.Kind != g.Kind || !strings.EqualFold(c.Name, g.Name) || c.Cycle != g.Cycle {
		return g, ErrInvalidInput
	}
	if g.Action == "dispatch" || g.FollowStep != "" {
		return g, ErrConflict
	}
	before := g
	if c.Owner != "" {
		g.Owner = c.Owner
	}
	if c.Due != "" {
		g.Due = c.Due
	}
	if c.Next != "" {
		g.Next = c.Next
	}
	if c.Standard != "" {
		g.Standard = c.Standard
	}
	if len(c.Metrics) > 0 {
		if len(g.Metrics) != len(c.Metrics) {
			return before, ErrInvalidInput
		}
		for i, m := range c.Metrics {
			original := g.Metrics[i]
			original.Current = m.Current
			if original != m {
				return before, ErrInvalidInput
			}
		}
		g.Metrics = slices.Clone(c.Metrics)
	}
	if before.Standard != g.Standard || !slices.Equal(before.Metrics, g.Metrics) {
		g.clearChecks()
	} else if before.Owner == g.Owner && before.Due == g.Due && before.Next == g.Next {
		return before, ErrConflict
	}
	return g, nil
}
