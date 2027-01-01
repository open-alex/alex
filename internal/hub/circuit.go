package hub

import (
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

type circuitEntry struct {
	state      string // "rate_limited" | "unavailable"
	note       string
	cooldownAt time.Time
	updatedAt  time.Time
	told       bool // the executor said until when, and a connection that breaks changes nothing about it
}

// CircuitBreaker tracks runtime availability per (NodeID, HarnessKind).
type CircuitBreaker struct {
	mu      sync.RWMutex
	entries map[string]circuitEntry
	nowFn   func() time.Time
}

func NewCircuitBreaker() *CircuitBreaker {
	return &CircuitBreaker{
		entries: make(map[string]circuitEntry),
		nowFn:   time.Now,
	}
}

func circuitKey(nodeID domain.NodeID, harness domain.HarnessKind) string {
	return string(nodeID) + "|" + string(harness)
}

func (cb *CircuitBreaker) now() time.Time {
	if cb.nowFn != nil {
		return cb.nowFn().UTC()
	}
	return time.Now().UTC()
}

// RecordSuccess clears any active failure/cooldown state for (nodeID, harness).
// Returns true if a non-healthy entry transitioned back to healthy.
func (cb *CircuitBreaker) RecordSuccess(nodeID domain.NodeID, harness domain.HarnessKind) bool {
	key := circuitKey(nodeID, harness)
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if _, existed := cb.entries[key]; existed {
		delete(cb.entries, key)
		return true
	}
	return false
}

// RecordFailure places (nodeID, harness) into cooldown according to error classification.
// What went wrong before the executor had any part in it is no reason to rest, and
// neither is a model that the account does not have or a conversation that got too large.
func (cb *CircuitBreaker) RecordFailure(nodeID domain.NodeID, harness domain.HarnessKind, errClass domain.ErrorClass, msg string) {
	switch errClass {
	case domain.ErrNoWorkdir, domain.ErrNotReady, domain.ErrPolicyBlocked, domain.ErrModel, domain.ErrTooLarge, domain.ErrImageTooLarge:
		return
	}
	now := cb.now()
	var state string
	var cooldown time.Duration
	switch errClass {
	case domain.ErrRateLimit, domain.ErrQuotaExhaust, domain.ErrNoCredit:
		state = "rate_limited"
		cooldown = 60 * time.Second
	case domain.ErrAuthInvalid, domain.ErrUnreachable:
		// It does not get better by itself in a moment. Meanwhile the others go first. It
		// still runs for whoever names it, and one success ends this.
		state = "unavailable"
		cooldown = 10 * time.Minute
	case domain.ErrAPI5xx, domain.ErrProtocol:
		state = "unavailable"
		cooldown = 30 * time.Second
	default:
		// Non-transient or unknown errors still get a brief cooldown so backup chains can respond.
		state = "unavailable"
		cooldown = 20 * time.Second
	}
	note := msg
	if len(note) > 120 {
		note = note[:120] + "…"
	}
	if note == "" {
		note = string(errClass)
	}
	cb.mu.Lock()
	cb.entries[circuitKey(nodeID, harness)] = circuitEntry{
		state:      state,
		note:       note,
		cooldownAt: now.Add(cooldown),
		updatedAt:  now,
	}
	cb.mu.Unlock()
}

// RestsUntil keeps (nodeID, harness) in the cooldown it is in until its quota is back.
func (cb *CircuitBreaker) RestsUntil(nodeID domain.NodeID, harness domain.HarnessKind, back time.Time) {
	key := circuitKey(nodeID, harness)
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if ent, ok := cb.entries[key]; ok && ent.state == "rate_limited" && back.After(cb.now()) {
		ent.cooldownAt, ent.told = back.UTC(), true
		cb.entries[key] = ent
	}
}

// State returns the current HarnessHealth for (nodeID, harness).
func (cb *CircuitBreaker) State(nodeID domain.NodeID, harness domain.HarnessKind) domain.HarnessHealth {
	now := cb.now()
	cb.mu.RLock()
	ent, ok := cb.entries[circuitKey(nodeID, harness)]
	cb.mu.RUnlock()
	if !ok {
		return domain.HarnessHealth{State: "healthy", UpdatedAt: now}
	}
	cd := ent.cooldownAt
	if now.After(ent.cooldownAt) || now.Equal(ent.cooldownAt) {
		return domain.HarnessHealth{
			State:      "half_open",
			Note:       ent.note,
			CooldownAt: &cd,
			UpdatedAt:  ent.updatedAt,
		}
	}
	return domain.HarnessHealth{
		State:      ent.state,
		Note:       ent.note,
		CooldownAt: &cd,
		UpdatedAt:  ent.updatedAt,
	}
}

// IsBlocked returns true only while (nodeID, harness) is inside an active cooldown window.
func (cb *CircuitBreaker) IsBlocked(nodeID domain.NodeID, harness domain.HarnessKind) bool {
	st := cb.State(nodeID, harness)
	return st.State == "rate_limited" || st.State == "unavailable"
}

// ResetNode clears all circuit breaker entries for a node (e.g. on catalog refresh).
func (cb *CircuitBreaker) ResetNode(nodeID domain.NodeID) {
	cb.forget(nodeID, func(circuitEntry) bool { return true })
}

// Reconnected clears those that a new connection may have changed.
func (cb *CircuitBreaker) Reconnected(nodeID domain.NodeID) {
	cb.forget(nodeID, func(ent circuitEntry) bool { return !ent.told })
}

func (cb *CircuitBreaker) forget(nodeID domain.NodeID, which func(circuitEntry) bool) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	maps.DeleteFunc(cb.entries, func(k string, ent circuitEntry) bool {
		return strings.HasPrefix(k, string(nodeID)+"|") && which(ent)
	})
}
