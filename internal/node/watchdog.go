package node

import (
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

type Clock interface {
	Now() time.Time
}

type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now().UTC() }

type watchedSession struct {
	status      domain.SessionStatus
	lastActive  time.Time
	idleTimeout time.Duration
	paused      bool
	heard       bool
}

// Watchdog finds the running turns whose CLI has not said a word since it was
// started. One that spoke may stay silent for as long as its commands take, and
// one that waits for the owner or for its quota is paused.
type Watchdog struct {
	mu       sync.Mutex
	clock    Clock
	sessions map[domain.SessionID]*watchedSession
}

func NewWatchdog(clock Clock) *Watchdog {
	if clock == nil {
		clock = RealClock{}
	}
	return &Watchdog{
		clock:    clock,
		sessions: make(map[domain.SessionID]*watchedSession),
	}
}

func (w *Watchdog) Track(id domain.SessionID, idleTimeout time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sessions[id] = &watchedSession{
		status:      domain.SessionRunning,
		lastActive:  w.clock.Now(),
		idleTimeout: idleTimeout,
	}
}

func (w *Watchdog) Heartbeat(id domain.SessionID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ws, ok := w.sessions[id]; ok {
		ws.heard = true
	}
}

func (w *Watchdog) SetStatus(id domain.SessionID, st domain.SessionStatus) {
	w.mu.Lock()
	defer w.mu.Unlock()
	ws, ok := w.sessions[id]
	if !ok {
		return
	}
	ws.status = st
	switch st {
	case domain.SessionWaitingApproval, domain.SessionPausedQuota:
		ws.paused = true
	case domain.SessionRunning:
		ws.paused = false
		ws.lastActive = w.clock.Now()
	default:
		delete(w.sessions, id)
	}
}

func (w *Watchdog) Untrack(id domain.SessionID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.sessions, id)
}

// PollExpired returns the turns that have been silent for their idleTimeout.
func (w *Watchdog) PollExpired() []domain.SessionID {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.clock.Now()
	var expired []domain.SessionID
	for id, ws := range w.sessions {
		if ws.paused || ws.heard || ws.idleTimeout <= 0 {
			continue
		}
		if now.Sub(ws.lastActive) >= ws.idleTimeout {
			expired = append(expired, id)
		}
	}
	return expired
}
