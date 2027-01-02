package hub

import (
	"context"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// spentModels are models that have no allowance left, as far as single questions found
// out. The CircuitBreaker is for a whole executor. Behind one executor there may be
// several accounts, and the others still answer.
type spentModels struct {
	mu   sync.Mutex
	rest map[string]spentRest
}

type spentRest struct {
	until time.Time
	pause time.Duration
}

const (
	shortestRest = time.Minute // it may only have been asked too often
	longestRest  = time.Hour
)

func spentKey(node domain.NodeID, c domain.ModelCandidate) string {
	return string(node) + "|" + string(c.Harness) + "|" + c.Model
}

// hear learns from an answer, or from why there is none. Each time it has nothing left
// again it rests twice as long, unless it says until when.
func (s *spentModels) hear(key string, got protocol.AskOnceResult, err error, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.rest, key)
		return
	}
	if !got.Class.Limited() {
		return
	}
	r := s.rest[key]
	r.pause = min(max(2*r.pause, shortestRest), longestRest)
	r.until = now.Add(r.pause)
	if at := time.Unix(believable(got.ResetsAt, now), 0); at.After(now) {
		r.until = at
	}
	if s.rest == nil {
		s.rest = map[string]spentRest{}
	}
	s.rest[key] = r
}

func (s *spentModels) rests(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rest[key].until.After(now)
}

// askSmall asks the first of the tier for small work, and the next one of it when that
// has nothing left. It tells who was asked last.
func askSmall(ctx context.Context, h *Hub, node *domain.NodeID, c *ClassifierCandidate, purpose domain.SessionID, prompt string, patience time.Duration) (protocol.AskOnceResult, error) {
	return askInTurn(ctx, h, node, c, purpose, prompt, patience, func() (ClassifierCandidate, domain.NodeID, bool) { return titleCandidate(ctx, h) })
}

// askInTurn goes on to the next one only when the one before had nothing left. After
// any other failure the question may have been read, and is not handed to somebody else.
func askInTurn(ctx context.Context, h *Hub, node *domain.NodeID, c *ClassifierCandidate, purpose domain.SessionID, prompt string, patience time.Duration, other func() (ClassifierCandidate, domain.NodeID, bool)) (protocol.AskOnceResult, error) {
	for {
		got, err := askExecutor(ctx, h, *node, *c, purpose, prompt, patience)
		if err == nil || !got.Class.Limited() {
			return got, err
		}
		next, on, ok := other()
		if !ok {
			return got, err
		}
		*c, *node = next, on
	}
}
