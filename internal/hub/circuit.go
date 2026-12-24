package hub

import (
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

type circuitEntry struct {
	state      string // "rate_limited" | "unavailable"
	note       string
	cooldownAt time.Time
	updatedAt  time.Time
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
// neither is a model that the account does not have.
func (cb *CircuitBreaker) RecordFailure(nodeID domain.NodeID, harness domain.HarnessKind, errClass domain.ErrorClass, msg string) {
	switch errClass {
	case domain.ErrNoWorkdir, domain.ErrNotReady, domain.ErrPolicyBlocked, domain.ErrModel:
		return
	}
	now := cb.now()
	var state string
	var cooldown time.Duration
	switch errClass {
	case domain.ErrRateLimit, domain.ErrQuotaExhaust, domain.ErrNoCredit:
		state = "rate_limited"
		cooldown = 60 * time.Second
	case domain.ErrAPI5xx, domain.ErrAuthInvalid, domain.ErrProtocol:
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

// ResetNode clears all circuit breaker entries for a node (e.g. on reconnect or catalog refresh).
func (cb *CircuitBreaker) ResetNode(nodeID domain.NodeID) {
	prefix := string(nodeID) + "|"
	cb.mu.Lock()
	for k := range cb.entries {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			delete(cb.entries, k)
		}
	}
	cb.mu.Unlock()
}
