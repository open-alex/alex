// Package domain defines Alex's core entities, 8 explicit finite state machines,
// typed errors, and storage-agnostic repository interfaces.
// This package has zero internal or third-party dependencies.
package domain

import (
	"errors"
	"fmt"
)

// Sentinel errors for deterministic cross-layer error matching via errors.Is.
var (
	ErrInvalidTransition         = errors.New("invalid state transition")
	ErrNotFound                  = errors.New("resource not found")
	ErrConflict                  = errors.New("state conflict")
	ErrUnauthorized              = errors.New("unauthorized")
	ErrForbidden                 = errors.New("forbidden")
	ErrInvalidInput              = errors.New("invalid input")
	ErrCapacityFull              = errors.New("node capacity full")
	ErrNodeNotOnline             = errors.New("node not online")
	ErrActiveRunExists           = errors.New("step already has an active run")
	ErrAwaitingApproval          = errors.New("run is awaiting approval")
	ErrLoopCapReached            = errors.New("unattended loop cap reached")
	ErrBudgetExceeded            = errors.New("budget limit exceeded")
	ErrAlreadyResolved           = errors.New("gate already resolved")
	ErrNodeBoundaryLocked        = errors.New("space node boundary locked")
	ErrDisjointRepoNodes         = errors.New("repositories share no verified eligible node")
	ErrLabelConflict             = errors.New("conflicting required node label")
	ErrSingleNodeOnly            = errors.New("resource may only be bound to a single node")
	ErrNodeCapabilityUnsupported = errors.New("node does not support requested capability")
	ErrUntrustedSender           = errors.New("untrusted channel sender")
)

// TransitionError describes a rejected finite state machine transition.
type TransitionError struct {
	Entity string
	From   string
	To     string
}

func (e *TransitionError) Error() string {
	return fmt.Sprintf("%s: %s transition %q -> %q", ErrInvalidTransition, e.Entity, e.From, e.To)
}

func (e *TransitionError) Unwrap() error {
	return ErrInvalidTransition
}

// DisjointRepoNodesError wraps ErrDisjointRepoNodes with each repository's verified Node list
// so callers or the Router can split multi-repo work across separate DAG Steps.
type DisjointRepoNodesError struct {
	RepoNodes map[string][]string `json:"repo_nodes"`
}

func (e *DisjointRepoNodesError) Error() string {
	return fmt.Sprintf("%s: %v", ErrDisjointRepoNodes, e.RepoNodes)
}

func (e *DisjointRepoNodesError) Unwrap() error {
	return ErrDisjointRepoNodes
}

// LabelConflictError wraps ErrLabelConflict when merging layered required selector labels disagrees.
type LabelConflictError struct {
	Key   string `json:"key"`
	Left  string `json:"left"`
	Right string `json:"right"`
}

func (e *LabelConflictError) Error() string {
	return fmt.Sprintf("label_conflict:%s (%q vs %q)", e.Key, e.Left, e.Right)
}

func (e *LabelConflictError) Unwrap() error {
	return ErrLabelConflict
}

// SingleNodeOnlyError wraps ErrSingleNodeOnly when a caller attempts to bind a plain directory
// or a Git repository without a shareable SSH/HTTPS remote onto more than one execution Node.
type SingleNodeOnlyError struct {
	VCSType string `json:"vcs_type"`
	Reason  string `json:"reason"`
}

func (e *SingleNodeOnlyError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("%s: %s", ErrSingleNodeOnly, e.Reason)
	}
	return ErrSingleNodeOnly.Error()
}

func (e *SingleNodeOnlyError) Unwrap() error {
	return ErrSingleNodeOnly
}

// BudgetExceededError identifies the cap that rejected admission without parsing log text.
type BudgetExceededError struct {
	Tier              string
	CostUSD, LimitUSD float64
}

func (e *BudgetExceededError) Error() string {
	return fmt.Sprintf("%s cost %.4f > limit %.4f: %v", e.Tier, e.CostUSD, e.LimitUSD, ErrBudgetExceeded)
}

func (e *BudgetExceededError) Unwrap() error { return ErrBudgetExceeded }
