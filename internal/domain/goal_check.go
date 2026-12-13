package domain

import (
	"slices"
	"strings"
	"time"
)

// GoalCheck records the owner's evidence for one line of the completion
// standard. Version identifies the immutable revision that supplied it.
type GoalCheck struct {
	Criterion string `json:"criterion"`
	Evidence  string `json:"evidence"`
	Thread    string `json:"thread"`
	Expires   string `json:"expires"`
	Version   int    `json:"version"`
}

// Checklist returns a copy, so editing one item cannot rewrite history.
func (g GoalRevision) Checklist() []GoalCheck {
	if g.Status == "vision" {
		return nil
	}
	if len(g.Checks) > 0 {
		return slices.Clone(g.Checks)
	}
	// Already accepted stages retain their original undivided evidence.
	if g.Status == "done" && g.Evidence != "" {
		return []GoalCheck{{Criterion: g.Standard, Evidence: g.Evidence, Thread: g.ProofSource, Expires: g.Expires}}
	}
	var checks []GoalCheck
	for line := range strings.SplitSeq(g.Standard, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			checks = append(checks, GoalCheck{Criterion: line})
		}
	}
	// An undivided observation cannot prove multiple independent outcomes.
	if len(checks) == 1 && g.Evidence != "" {
		checks[0].Evidence, checks[0].Thread, checks[0].Expires = g.Evidence, g.ProofSource, g.Expires
	}
	return checks
}

// ValidOn checks owner-recorded evidence against the UTC date of review.
func (c GoalCheck) ValidOn(now time.Time) bool {
	return strings.TrimSpace(c.Evidence) != "" && (c.Expires == "" || c.Expires >= now.UTC().Format(time.DateOnly))
}

// MissingCriteria lists only requirements that still need owner verification.
func (g GoalRevision) MissingCriteria(now time.Time) []string {
	var missing []string
	for _, c := range g.Checklist() {
		if !c.ValidOn(now) {
			missing = append(missing, c.Criterion)
		}
	}
	return missing
}

func (g GoalRevision) allChecked(now time.Time) bool {
	checks := g.Checklist()
	return len(checks) > 0 && !slices.ContainsFunc(checks, func(c GoalCheck) bool { return !c.ValidOn(now) })
}

func (g *GoalRevision) clearChecks() {
	g.Checks = nil
	g.Evidence, g.Expires, g.ProofSource = "", "", ""
}

func (g *GoalRevision) recordCheck(c GoalChange) error {
	checks := g.Checklist()
	n := c.Criterion
	if n == 0 && len(checks) == 1 {
		n = 1
	}
	if n < 1 || n > len(checks) || strings.TrimSpace(c.Evidence) == "" {
		return ErrInvalidInput
	}
	check := &checks[n-1]
	check.Evidence, check.Expires, check.Thread, check.Version = c.Evidence, c.Expires, c.Thread, g.Version+1
	g.Checks = checks
	g.Evidence, g.Expires, g.ProofSource = c.Evidence, c.Expires, c.Thread
	return nil
}
