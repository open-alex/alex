package reactor

import (
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	defaultNotifyWindow      = 10 * time.Minute
	defaultNotifyMaxInWindow = 12
	defaultNotifyCooldown    = 60 * time.Second
	maxTrackedNotifyKeys     = 4096
)

// QuietHoursConfig configures local wall-clock quiet hours where non-urgent external pings are suppressed.
type QuietHoursConfig struct {
	Enabled   bool
	StartHour int // inclusive 0..23 (e.g. 23)
	EndHour   int // exclusive 0..23 (e.g. 8)
	Location  *time.Location
}

// NotificationPolicyConfig controls unified external notification presence, quiet hours, coalescing, and rate caps.
type NotificationPolicyConfig struct {
	QuietHours    QuietHoursConfig
	Window        time.Duration
	MaxPerWindow  int
	DedupCooldown time.Duration
}

// NotificationRequest describes one candidate outbound notification (e.g. gate.opened or matter.milestone).
type NotificationRequest struct {
	UserID         string
	MatterID       string
	DedupKey       string
	Priority       domain.GatePriority // urgent bypasses quiet hours and normal rate limits
	Kind           string              // "gate.opened" | "matter.milestone"
	BypassPresence bool                // true for deliverables returning directly to an originating external channel
}

// NotificationDecision is the deterministic, auditable outcome of NotificationPolicy.Evaluate.
type NotificationDecision struct {
	Deliver                bool   `json:"deliver"`
	Reason                 string `json:"reason"`
	Coalesced              bool   `json:"coalesced,omitempty"`
	SuppressedByQuietHours bool   `json:"suppressed_by_quiet_hours,omitempty"`
	RateLimited            bool   `json:"rate_limited,omitempty"`
}

// NotificationPolicy combines PresenceTracker with quiet hours, per-key coalescing cooldown,
// and sliding-window rate limits to stop external IM notification spam deterministically.
type NotificationPolicy struct {
	presence *PresenceTracker
	cfg      NotificationPolicyConfig

	mu         sync.Mutex // guards recentSent and lastByKey
	recentSent []time.Time
	lastByKey  map[string]time.Time
}

// NewNotificationPolicy constructs a unified outbound notification policy.
func NewNotificationPolicy(presence *PresenceTracker, cfg NotificationPolicyConfig) *NotificationPolicy {
	if cfg.Window <= 0 {
		cfg.Window = defaultNotifyWindow
	}
	if cfg.MaxPerWindow <= 0 {
		cfg.MaxPerWindow = defaultNotifyMaxInWindow
	}
	if cfg.DedupCooldown <= 0 {
		cfg.DedupCooldown = defaultNotifyCooldown
	}
	return &NotificationPolicy{
		presence:  presence,
		cfg:       cfg,
		lastByKey: make(map[string]time.Time),
	}
}

// Evaluate decides whether req should be pushed externally right now and records rate/coalescing state.
func (p *NotificationPolicy) Evaluate(req NotificationRequest, now time.Time) NotificationDecision {
	nowUTC := now.UTC()
	isUrgent := req.Priority == domain.GatePriorityUrgent

	// 1. Presence check (owner actively viewing Web suppresses non-urgent external pings,
	// except final deliverables returning to the external IM channel that originated the task).
	if p.presence != nil && !req.BypassPresence {
		escalate, reason := p.presence.ShouldEscalate(req.UserID, req.MatterID, req.Priority, nowUTC)
		if !escalate {
			return NotificationDecision{Deliver: false, Reason: reason}
		}
	}

	// 2. Quiet hours suppress non-urgent notifications (urgent Gates punch through).
	if !isUrgent && p.inQuietHours(nowUTC) {
		return NotificationDecision{
			Deliver:                false,
			Reason:                 "suppressed_quiet_hours",
			SuppressedByQuietHours: true,
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	// 3. Per-key coalescing cooldown prevents duplicate rapid updates on the same Matter/Gate.
	if req.DedupKey != "" {
		if last, ok := p.lastByKey[req.DedupKey]; ok && nowUTC.Sub(last) < p.cfg.DedupCooldown {
			return NotificationDecision{
				Deliver:   false,
				Reason:    "coalesced_within_cooldown",
				Coalesced: true,
			}
		}
	}

	// 4. Sliding-window rate limit for non-urgent notifications.
	cutoff := nowUTC.Add(-p.cfg.Window)
	kept := p.recentSent[:0]
	for _, ts := range p.recentSent {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	p.recentSent = kept
	if !isUrgent && len(p.recentSent) >= p.cfg.MaxPerWindow {
		return NotificationDecision{
			Deliver:     false,
			Reason:      "suppressed_rate_limit",
			RateLimited: true,
		}
	}

	p.recentSent = append(p.recentSent, nowUTC)
	if req.DedupKey != "" {
		if _, exists := p.lastByKey[req.DedupKey]; !exists && len(p.lastByKey) >= maxTrackedNotifyKeys {
			evictTimestampMap(p.lastByKey, nowUTC, p.cfg.DedupCooldown, maxTrackedNotifyKeys-1)
		}
		p.lastByKey[req.DedupKey] = nowUTC
	}
	if isUrgent {
		return NotificationDecision{Deliver: true, Reason: "urgent_priority"}
	}
	return NotificationDecision{Deliver: true, Reason: "delivered"}
}

func (p *NotificationPolicy) inQuietHours(nowUTC time.Time) bool {
	qh := p.cfg.QuietHours
	if !qh.Enabled {
		return false
	}
	loc := qh.Location
	if loc == nil {
		loc = time.UTC
	}
	h := nowUTC.In(loc).Hour()
	if qh.StartHour == qh.EndHour {
		return false
	}
	if qh.StartHour < qh.EndHour {
		return h >= qh.StartHour && h < qh.EndHour
	}
	// Overnight wrap (e.g. 23:00 -> 08:00).
	return h >= qh.StartHour || h < qh.EndHour
}

// evictTimestampMap removes expired entries first, then evicts oldest entries until len(m) <= targetMax.
func evictTimestampMap(m map[string]time.Time, now time.Time, ttl time.Duration, targetMax int) {
	for k, ts := range m {
		if now.Sub(ts) >= ttl {
			delete(m, k)
		}
	}
	if len(m) <= targetMax {
		return
	}
	for len(m) > targetMax {
		var oldestKey string
		var oldestTS time.Time
		first := true
		for k, ts := range m {
			if first || ts.Before(oldestTS) {
				oldestKey = k
				oldestTS = ts
				first = false
			}
		}
		if first {
			return
		}
		delete(m, oldestKey)
	}
}
