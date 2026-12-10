package domain

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// EventAdmission classifies every ingested external event into passive memory-only ingestion
// (ambient) versus authorized execution trigger (actionable) to mitigate indirect prompt injection.
type EventAdmission string

// EventAdmission values enforce strict separation between passive context and executable triggers.
const (
	EventAdmissionAmbient    EventAdmission = "ambient"
	EventAdmissionActionable EventAdmission = "actionable"
)

// EventRuleAction determines what deterministic side effect runs when an actionable rule matches.
type EventRuleAction string

// EventRuleAction values govern inbound event dispatch.
const (
	EventRuleActionObserveOnly EventRuleAction = "observe_only"
	EventRuleActionRouteThread EventRuleAction = "route_thread"
	EventRuleActionOpenMatter  EventRuleAction = "open_matter"
)

// ValidateEventAdmission verifies admission is ambient or actionable.
func ValidateEventAdmission(a EventAdmission) error {
	switch a {
	case EventAdmissionAmbient, EventAdmissionActionable:
		return nil
	default:
		return fmt.Errorf("invalid event admission %q: %w", a, ErrInvalidInput)
	}
}

// ValidateEventRuleAction verifies action is a known deterministic rule action.
func ValidateEventRuleAction(a EventRuleAction) error {
	switch a {
	case EventRuleActionObserveOnly, EventRuleActionRouteThread, EventRuleActionOpenMatter:
		return nil
	default:
		return fmt.Errorf("invalid event rule action %q: %w", a, ErrInvalidInput)
	}
}

// EventAdmissionRule deterministically classifies and routes inbound external events.
// When SenderAllowlist is non-empty, events whose sender does not match are forced to ambient
// observe_only regardless of the rule's Admission field.
type EventAdmissionRule struct {
	ID              string
	TenantID        string
	SpaceID         string
	OwnerUserID     string
	Name            string
	SourcePattern   string
	KindPattern     string
	SenderAllowlist []string
	Admission       EventAdmission
	Action          EventRuleAction
	TargetThreadID  string
	AgentID         string
	Enabled         bool
	Priority        int
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// MatchesPattern evaluates exact or trailing-wildcard ("prefix*") matching case-insensitively.
func MatchesPattern(pattern, value string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	v := strings.ToLower(strings.TrimSpace(value))
	if p == "" || p == "*" {
		return true
	}
	if strings.HasSuffix(p, "*") {
		return strings.HasPrefix(v, strings.TrimSuffix(p, "*"))
	}
	return p == v
}

// EventRuleRepo persists deterministic inbound event admission rules.
type EventRuleRepo interface {
	CreateEventRule(ctx context.Context, scope AuthScope, rule EventAdmissionRule) error
	ListEventRules(ctx context.Context, scope AuthScope) ([]EventAdmissionRule, error)
	DeleteEventRule(ctx context.Context, scope AuthScope, id string) error
}
