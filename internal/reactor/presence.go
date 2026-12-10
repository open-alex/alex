package reactor

import (
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const defaultIdleThreshold = 2 * time.Minute

type presenceEntry struct {
	ActiveMatterID string
	LastSeen       time.Time
}

// PresenceTracker tracks active Web/CLI client heartbeats to suppress redundant mobile/IM
// notifications while the owner is actively viewing a Matter.
type PresenceTracker struct {
	idleThreshold time.Duration

	mu      sync.RWMutex // guards entries
	entries map[string]presenceEntry
}

// NewPresenceTracker constructs a PresenceTracker with the given idle window.
func NewPresenceTracker(idleThreshold time.Duration) *PresenceTracker {
	if idleThreshold <= 0 {
		idleThreshold = defaultIdleThreshold
	}
	return &PresenceTracker{
		idleThreshold: idleThreshold,
		entries:       make(map[string]presenceEntry),
	}
}

// RecordHeartbeat marks userID as actively viewing activeMatterID at now.
func (p *PresenceTracker) RecordHeartbeat(userID, activeMatterID string, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.entries[userID] = presenceEntry{
		ActiveMatterID: activeMatterID,
		LastSeen:       now.UTC(),
	}
}

// ShouldEscalate decides whether a newly opened Gate should push to external channels (e.g. IM),
// returning (escalate, auditReason) for Decision Audit logging.
func (p *PresenceTracker) ShouldEscalate(userID, matterID string, priority domain.GatePriority, now time.Time) (bool, string) {
	if priority == domain.GatePriorityUrgent {
		return true, "urgent_priority"
	}
	p.mu.RLock()
	entry, ok := p.entries[userID]
	p.mu.RUnlock()
	if !ok {
		return true, "no_recent_presence"
	}
	age := now.UTC().Sub(entry.LastSeen)
	if age > p.idleThreshold {
		return true, "owner_idle"
	}
	if matterID != "" && entry.ActiveMatterID == matterID {
		return false, "suppressed_owner_viewing_matter"
	}
	return false, "suppressed_owner_active_on_web"
}
