package hub

import (
	"context"
	"path/filepath"
	"sync"

	"github.com/open-alex/alex/internal/domain"
)

// WorkdirLockKey returns the canonical mutex key for a (node, directory) pair.
func WorkdirLockKey(nodeID domain.NodeID, cwd string) string {
	return string(nodeID) + "|" + filepath.Clean(cwd)
}

// ShouldUseWorktree reports whether concurrent writes to a directory should isolate
// into a git worktree (true for git repos) or serialize behind WorkdirLocker (false).
func ShouldUseWorktree(isGit bool, activeWriters int, writeIntent bool) bool {
	return isGit && activeWriters > 0 && writeIntent
}

// WorkdirLockInfo describes a currently held lock and its FIFO queue depth.
type WorkdirLockInfo struct {
	Key      string           `json:"key"`
	Holder   domain.SessionID `json:"holder"`
	RefCount int              `json:"ref_count"`
	QueueLen int              `json:"queue_len"`
}

type lockWaiter struct {
	sessionID domain.SessionID
	granted   chan struct{}
}

type workdirLockState struct {
	holder   domain.SessionID
	refCount int
	waiters  []*lockWaiter
}

// WorkdirLocker enforces FIFO single-writer mutual exclusion for non-Git directories
// where automatic git worktrees are unavailable.
type WorkdirLocker struct {
	mu    sync.Mutex
	locks map[string]*workdirLockState
}

func NewWorkdirLocker() *WorkdirLocker {
	return &WorkdirLocker{
		locks: make(map[string]*workdirLockState),
	}
}

// TryAcquire attempts to acquire the single-writer lock without blocking.
// Re-entrant acquisition by the current holder succeeds and increments refCount.
func (l *WorkdirLocker) TryAcquire(key string, sessionID domain.SessionID) (release func(), acquired bool) {
	l.mu.Lock()
	st := l.locks[key]
	if st == nil {
		l.locks[key] = &workdirLockState{holder: sessionID, refCount: 1}
		l.mu.Unlock()
		return l.makeRelease(key, sessionID), true
	}
	if st.holder == sessionID {
		st.refCount++
		l.mu.Unlock()
		return l.makeRelease(key, sessionID), true
	}
	l.mu.Unlock()
	return nil, false
}

// Acquire acquires the single-writer lock for key in FIFO order, blocking until
// granted or ctx is canceled.
func (l *WorkdirLocker) Acquire(ctx context.Context, key string, sessionID domain.SessionID) (release func(), queued bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	l.mu.Lock()
	st := l.locks[key]
	if st == nil {
		l.locks[key] = &workdirLockState{holder: sessionID, refCount: 1}
		l.mu.Unlock()
		return l.makeRelease(key, sessionID), false, nil
	}
	if st.holder == sessionID {
		st.refCount++
		l.mu.Unlock()
		return l.makeRelease(key, sessionID), false, nil
	}
	w := &lockWaiter{
		sessionID: sessionID,
		granted:   make(chan struct{}),
	}
	st.waiters = append(st.waiters, w)
	l.mu.Unlock()

	select {
	case <-w.granted:
		return l.makeRelease(key, sessionID), true, nil
	case <-ctx.Done():
		l.mu.Lock()
		cur := l.locks[key]
		wasGranted := false
		if cur != nil {
			idx := -1
			for i, item := range cur.waiters {
				if item == w {
					idx = i
					break
				}
			}
			if idx >= 0 {
				cur.waiters = append(cur.waiters[:idx], cur.waiters[idx+1:]...)
			} else {
				// Ownership was already transferred to us concurrently with ctx cancellation.
				wasGranted = true
			}
		}
		l.mu.Unlock()
		if wasGranted {
			l.Release(key, sessionID)
		}
		return nil, true, ctx.Err()
	}
}

// Release releases one hold owned by sessionID on key and hands ownership to the
// next FIFO waiter if any. Safe to call when not holding the lock (no-op).
func (l *WorkdirLocker) Release(key string, sessionID domain.SessionID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.locks[key]
	if st == nil || st.holder != sessionID {
		return
	}
	if st.refCount > 1 {
		st.refCount--
		return
	}
	if len(st.waiters) > 0 {
		next := st.waiters[0]
		st.waiters = st.waiters[1:]
		st.holder = next.sessionID
		st.refCount = 1
		close(next.granted)
		return
	}
	delete(l.locks, key)
}

// Holder returns the current lock holder for key, if any.
func (l *WorkdirLocker) Holder(key string) (domain.SessionID, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.locks[key]
	if st == nil {
		return "", false
	}
	return st.holder, true
}

// QueueLen returns the number of sessions waiting in FIFO order on key.
func (l *WorkdirLocker) QueueLen(key string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.locks[key]
	if st == nil {
		return 0
	}
	return len(st.waiters)
}

// ActiveLocks returns a snapshot of all currently held workdir locks.
func (l *WorkdirLocker) ActiveLocks() []WorkdirLockInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]WorkdirLockInfo, 0, len(l.locks))
	for k, st := range l.locks {
		out = append(out, WorkdirLockInfo{
			Key:      k,
			Holder:   st.holder,
			RefCount: st.refCount,
			QueueLen: len(st.waiters),
		})
	}
	return out
}

func (l *WorkdirLocker) makeRelease(key string, sessionID domain.SessionID) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			l.Release(key, sessionID)
		})
	}
}
