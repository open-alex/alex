package domain

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// GoalImportChannel identifies a tool-restricted extraction thread.
const GoalImportChannel = "goal-import"

// GoalMetric describes a measurable result with an explicit comparison direction.
type GoalMetric struct {
	Name      string  `json:"name"`
	Unit      string  `json:"unit"`
	Direction string  `json:"direction"`
	Baseline  float64 `json:"baseline"`
	Current   float64 `json:"current"`
	Target    float64 `json:"target"`
}

// GoalEntryReview classifies a shared source without accepting replacement text.
type GoalEntryReview struct {
	Plans  []TopicPlan `json:"plans,omitempty"`
	Entry  string      `json:"entry"`
	Role   string      `json:"role"`
	Reason string      `json:"reason"`
}

// GoalChange describes a proposed, version-checked goal operation.
type GoalChange struct {
	ImportRow                 int               `json:"import_row,omitzero"`
	Criterion                 int               `json:"criterion,omitzero"`
	ProjectIDs                *[]string         `json:"project_ids,omitzero"`
	RelatedThreads            *[]string         `json:"related_threads,omitzero"`
	RequiredChildren          *[]string         `json:"required_children,omitzero"`
	FollowStep                string            `json:"-"`
	Cursor                    string            `json:"cursor,omitempty"`
	SourceOrder               string            `json:"-"`
	PlanQuestionIDs           []string          `json:"-"`
	PlanSource, PlanQuestions string            `json:"-"`
	RunID, ReceiptID          string            `json:"-"`
	Reviews                   []GoalEntryReview `json:"reviews,omitempty"`
	Action                    string            `json:"action"`
	Id                        string            `json:"id"`
	Version                   int               `json:"version"`
	Name                      string            `json:"name"`
	Vision                    string            `json:"vision"`
	Parent                    string            `json:"parent"`
	Cycle                     string            `json:"cycle"`
	Due                       string            `json:"due"`
	Standard                  string            `json:"standard"`
	Next                      string            `json:"next"`
	Blocker                   string            `json:"blocker"`
	Note                      string            `json:"note"`
	Reason                    string            `json:"reason"`
	Evidence                  string            `json:"evidence"`
	Expires                   string            `json:"expires"`
	Thread                    string            `json:"thread"`
	Matter                    string            `json:"matter"`
	Turn                      string            `json:"turn"`
	Entry                     string            `json:"entry"`
	Owner                     string            `json:"owner"`
	Kind                      string            `json:"kind"`
	Metrics                   []GoalMetric      `json:"metrics"`
}

// GoalRevision describes an immutable stage snapshot.
type GoalRevision struct {
	ImportRow        int          `json:"import_row,omitzero"`
	ImportThread     string       `json:"import_thread,omitempty"`
	ImportTurn       string       `json:"import_turn,omitempty"`
	Checks           []GoalCheck  `json:"checks,omitempty"`
	Started          string       `json:"started,omitempty"`
	Topics           []string     `json:"-"`
	ProjectIDs       []string     `json:"project_ids,omitempty"`
	RelatedThreads   []string     `json:"related_threads,omitempty"`
	RequiredChildren []string     `json:"required_children,omitempty"`
	FollowStep       string       `json:"follow_step,omitempty"`
	ShareRole        string       `json:"share_role,omitempty"`
	DecisionOrder    string       `json:"decisionOrder,omitempty"`
	PreviousOrder    string       `json:"previousOrder,omitempty"`
	PlanQuestionIDs  []string     `json:"planQuestionIds,omitempty"`
	PlanSource       string       `json:"planSource,omitempty"`
	RunID            string       `json:"run_id,omitempty"`
	ReceiptID        string       `json:"receipt_id,omitempty"`
	Id               string       `json:"id"`
	Version          int          `json:"version"`
	Name             string       `json:"name"`
	Vision           string       `json:"vision"`
	Parent           string       `json:"parent"`
	Cycle            string       `json:"cycle"`
	Due              string       `json:"due"`
	Standard         string       `json:"standard"`
	Next             string       `json:"next"`
	Blocker          string       `json:"blocker"`
	Note             string       `json:"note"`
	Reason           string       `json:"reason"`
	Evidence         string       `json:"evidence"`
	Expires          string       `json:"expires"`
	Thread           string       `json:"thread"`
	Matter           string       `json:"matter"`
	Turn             string       `json:"turn"`
	Entry            string       `json:"entry"`
	Owner            string       `json:"owner"`
	Kind             string       `json:"kind"`
	Metrics          []GoalMetric `json:"metrics"`
	Phase            int          `json:"phase"`
	Status           string       `json:"status"`
	Decision         string       `json:"decision"`
	DecisionAt       string       `json:"decision_at,omitempty"`
	Previous         string       `json:"previous"`
	Rationale        string       `json:"rationale"`
	Action           string       `json:"action"`
	Recorded         string       `json:"recorded"`
	Source           string       `json:"source"`
	Pending          string       `json:"pending"`
	DecisionSource   string       `json:"decisionSource"`
	ProofSource      string       `json:"proofSource"`
}

// GoalWork projects live state separately from immutable goal revisions.
type GoalWork struct {
	ActiveRunStates                                                 []string
	OriginThread, OriginEntry, MatterThread, MatterState, GateState string
	PendingGates                                                    int
	GateAt, RunCreatedAt                                            *time.Time
	Execution                                                       *ExecutionHint
}

// GoalRepo stores append-only snapshots scoped to the current principal.
type GoalRepo interface {
	GoalImportRows(context.Context, AuthScope, string, string) (map[string][]int, error)
	GoalWork(context.Context, AuthScope, string, map[string]string, time.Time) (map[string]GoalWork, error)
	GoalDispatch(context.Context, AuthScope, string, string) (GoalRevision, error)
	GoalList(context.Context, AuthScope, string, string, int) ([]GoalRevision, error)
	SharedGoalEntries(context.Context, AuthScope, string, string, []string) ([]string, error)
	GoalDigest(context.Context, AuthScope, string, string) (string, error)
	AppendGoals(context.Context, AuthScope, string, string, string, []GoalRevision) error
}

// TransitionGoal applies one validated operation. Callers supply only scoped references.
func TransitionGoal(g GoalRevision, c GoalChange, now time.Time) (GoalRevision, error) {
	if c.Criterion != 0 && (c.Action != "progress" || c.Evidence == "") {
		return g, ErrInvalidInput
	}
	if g.Version != c.Version {
		return g, ErrConflict
	}
	var err error
	if g.Version == 0 {
		g, err = createGoal(c)
	} else {
		projectsChanged := c.ProjectIDs != nil && !slices.Equal(slices.Sorted(slices.Values(g.ProjectIDs)), slices.Sorted(slices.Values(*c.ProjectIDs)))
		if projectsChanged || c.Matter != "" && c.Matter != g.Matter {
			if c.Action == "finish" {
				return g, ErrInvalidTransition
			}
			g.clearChecks()
		}
		g, err = changeGoal(g, c, now)
	}
	if err != nil {
		return GoalRevision{}, err
	}
	if c.Thread != "" && c.Action != "adopt" && (c.Action != "progress" || c.Evidence == "") {
		g.Thread = c.Thread
		g.Turn = c.Turn
		g.Entry = c.Entry
	}
	if c.Matter != "" {
		g.Matter = c.Matter
	}
	g.ImportRow = 0
	if c.Turn != "" {
		g.ImportThread, g.ImportTurn, g.ImportRow = c.Thread, c.Turn, c.ImportRow
	}
	g.ShareRole = ""
	if c.Action == "share" {
		g.ShareRole = c.Kind
	}
	if c.Action != "result" {
		g.FollowStep = c.FollowStep
	}
	if g.Version == 0 {
		g.Started = now.UTC().Format(time.RFC3339Nano)
	}
	if c.ProjectIDs != nil {
		g.ProjectIDs = slices.Clone(*c.ProjectIDs)
	}
	if c.RelatedThreads != nil {
		g.RelatedThreads = slices.Clone(*c.RelatedThreads)
	}
	if c.RequiredChildren != nil {
		cleaned := cleanUniqueIDs(*c.RequiredChildren)
		if c.Action == "edit" && !slices.Equal(g.RequiredChildren, cleaned) {
			g.clearChecks()
		}
		g.RequiredChildren = cleaned
	}
	if (c.Action == "create" || c.Action == "edit" || c.Action == "stage" || c.Action == "adopt") && len(g.Checklist()) > 64 {
		return GoalRevision{}, ErrInvalidInput
	}
	g.Version++
	g.Action = c.Action
	g.Note = c.Note
	g.Reason = c.Reason
	g.Recorded = now.UTC().Format(time.RFC3339Nano)
	return g, validateGoal(g)
}
func validateGoal(g GoalRevision) error {
	if g.Kind != "" && g.Kind != "OKR" && g.Kind != "KPI" {
		return ErrInvalidInput
	}
	if g.Kind != "" && len(g.Metrics) == 0 {
		return ErrInvalidInput
	}
	if strings.TrimSpace(g.Name) == "" || len(g.Name) > 360 || len(g.Metrics) > 20 {
		return ErrInvalidInput
	}
	if g.Status == "vision" {
		if g.Parent != "" || g.Vision != "" {
			return ErrInvalidInput
		}
		return nil
	}
	if strings.TrimSpace(g.Standard) == "" || strings.TrimSpace(g.Next) == "" {
		return ErrInvalidInput
	}
	if g.Due == "" {
		return ErrInvalidInput
	}
	for _, d := range []string{g.Due, g.Expires} {
		if d == "" {
			continue
		}
		if _, err := time.Parse(time.DateOnly, d); err != nil {
			return fmt.Errorf("goal date: %w", ErrInvalidInput)
		}
	}
	for _, m := range g.Metrics {
		if m.Name == "" || m.Unit == "" || m.Direction != "up" && m.Direction != "down" {
			return ErrInvalidInput
		}
	}
	return nil
}

func createGoal(c GoalChange) (GoalRevision, error) {
	var g GoalRevision
	if c.Action != "create" && c.Action != "vision" {
		return g, ErrInvalidTransition
	}
	g = GoalRevision{PlanQuestionIDs: c.PlanQuestionIDs, PlanSource: c.PlanSource, Pending: c.PlanQuestions, Id: NewID(), Phase: 1, Status: "active", Name: c.Name, Vision: c.Vision, Parent: c.Parent, Kind: c.Kind, Owner: c.Owner, Metrics: c.Metrics, Cycle: c.Cycle, Standard: c.Standard, Next: c.Next, Due: c.Due, Blocker: c.Blocker, Thread: c.Thread, Matter: c.Matter, Turn: c.Turn, Entry: c.Entry, Source: c.Note}
	if c.Action == "vision" {
		g.Status = "vision"
	}
	return g, nil
}

func changeGoal(g GoalRevision, c GoalChange, now time.Time) (GoalRevision, error) {
	if g.Status == "vision" || g.Status == "done" && c.Action != "stage" {
		return g, ErrInvalidTransition
	}
	switch c.Action {
	case "adopt":
		return adoptSource(g, c)
	case "edit", "stage":
		if c.Reason == "" {
			return g, ErrInvalidInput
		}
		if c.Action == "stage" {
			if g.Status != "done" {
				return g, ErrInvalidTransition
			}
			g.Phase++
			g.Status = "active"
			g.Metrics = c.Metrics
			if len(c.Metrics) == 0 {
				g.Kind = ""
			}
		} else if c.Metrics != nil {
			g.Metrics = slices.Clone(c.Metrics)
			if len(g.Metrics) == 0 {
				g.Kind = ""
			} else if c.Kind != "" {
				g.Kind = c.Kind
			}
		}
		if g.Standard != c.Standard || g.Cycle != c.Cycle || c.Action == "stage" {
			g.clearChecks()
		}
		if c.Name != "" {
			g.Name = c.Name
			g.Owner = c.Owner
		}
		g.Standard = c.Standard
		g.Due = c.Due
		g.Next = c.Next
		g.Blocker = c.Blocker
		g.Cycle = c.Cycle
	case "decision":
		if c.Note == "" || c.Reason == "" || g.Decision == c.Note {
			return g, ErrInvalidInput
		}
		g.PreviousOrder, g.DecisionOrder = g.DecisionOrder, fmt.Sprintf("%020d:~", now.UnixNano())
		g.Previous = g.Decision
		g.Decision = c.Note
		g.DecisionAt = now.UTC().Format(time.RFC3339Nano)
		g.Rationale = c.Reason
		g.DecisionSource = c.Thread
	case "dispatch":
		if g.Status != "active" || g.Blocker != "" || g.Matter == "" || c.RunID == "" || c.ReceiptID == "" || g.Action == "dispatch" {
			return g, ErrInvalidTransition
		}
		g.RunID, g.ReceiptID = c.RunID, c.ReceiptID
	case "result":
		if g.RunID != c.RunID || c.RunID == "" || c.Note == "" {
			return g, ErrInvalidTransition
		}
		g.Blocker, g.Next = c.Blocker, c.Next
	case "progress":
		return recordGoalProgress(g, c)
	case "pause", "resume":
		if c.Reason == "" {
			return g, ErrInvalidInput
		}
		switch {
		case c.Action == "pause" && g.Status == "active":
			g.Status = "paused"
		case c.Action == "resume" && g.Status == "paused":
			g.Status = "active"
		default:
			return g, ErrInvalidTransition
		}
	case "finish":
		if g.Status != "active" || g.Blocker != "" || !g.allChecked(now) || c.Note == "" {
			return g, ErrInvalidTransition
		}
		for _, m := range g.Metrics {
			if m.Direction == "down" && m.Current > m.Target || m.Direction == "up" && m.Current < m.Target {
				return g, ErrInvalidTransition
			}
		}
		g.Status = "done"
	case "share":
		if c.Entry == "" || c.Thread == "" {
			return g, ErrInvalidInput
		}
		if c.Kind == "conclusion" {
			// Import order is independent of the original (created_at, id) order.
			if g.Decision != "" && (g.DecisionOrder == "" || c.SourceOrder <= g.DecisionOrder) {
				if c.SourceOrder > g.PreviousOrder && (g.Previous == "" || g.PreviousOrder != "") {
					g.Previous, g.PreviousOrder = c.Note, c.SourceOrder
				}
				break
			}
			g.PreviousOrder, g.DecisionOrder = g.DecisionOrder, c.SourceOrder
			g.Previous = g.Decision
			g.Decision = c.Note
			g.DecisionAt = now.UTC().Format(time.RFC3339Nano)
			g.Rationale = c.Reason
			g.DecisionSource = c.Thread
		}
		if c.Kind == "question" {
			g.Pending = strings.TrimSpace(g.Pending + "\n" + c.Note)
		}
	default:
		return g, ErrInvalidTransition
	}

	return g, nil
}

func recordGoalProgress(g GoalRevision, c GoalChange) (GoalRevision, error) {
	if c.Note == "" || c.Next == "" {
		return g, ErrInvalidInput
	}
	g.Next = c.Next
	if c.PlanQuestions != "" {
		g.PlanQuestionIDs = append(g.PlanQuestionIDs, c.PlanQuestionIDs...)
		g.Pending = strings.TrimSpace(g.Pending + "\n" + c.PlanQuestions)
	}
	g.Blocker = c.Blocker
	if len(c.Metrics) > 0 {
		if len(c.Metrics) != len(g.Metrics) {
			return g, ErrInvalidInput
		}
		for i, m := range c.Metrics {
			prior := g.Metrics[i]
			prior.Current = m.Current
			if prior.Current != g.Metrics[i].Current {
				g.clearChecks()
			}
			if prior != m {
				return g, ErrInvalidInput
			}
		}
		g.Metrics = c.Metrics
	}
	if c.Evidence != "" {
		if err := g.recordCheck(c); err != nil {
			return g, err
		}
	}

	return g, nil
}

func cleanUniqueIDs(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// TopicPlan is a reviewed reference, not an executable prompt.
type TopicPlan struct {
	QuestionBodies map[string]string `json:"-"`
	Thread         string            `json:"thread"`
	Title          string            `json:"title"`
	Next           string            `json:"next"`
	Standard       string            `json:"standard"`
	Matter         string            `json:"matter"`
	Questions      []string          `json:"questions"`
}
