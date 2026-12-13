package node

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

type rwWaiter struct {
	write bool
	ready chan struct{}
}

type pathLockEntry struct {
	readers int
	writer  bool
	waiters []*rwWaiter
}

// pathRWLock coordinates concurrent access to plain host directories (which lack git worktree isolation):
// multiple read-only Runs share concurrently, while read-write Runs acquire exclusive access in FIFO order
// without writer starvation, respecting context cancellation.
type pathRWLock struct {
	mu      sync.Mutex
	entries map[string]*pathLockEntry
}

func newPathRWLock() *pathRWLock {
	return &pathRWLock{entries: make(map[string]*pathLockEntry)}
}

// Acquire locks canonicalPath in shared (write=false) or exclusive (write=true) mode until release is invoked.
func (l *pathRWLock) Acquire(ctx context.Context, rawPath string, write bool) (func(), error) {
	key := filepath.Clean(strings.TrimSpace(rawPath))
	l.mu.Lock()
	ent, ok := l.entries[key]
	if !ok {
		ent = &pathLockEntry{}
		l.entries[key] = ent
	}
	canGrant := false
	if write {
		canGrant = !ent.writer && ent.readers == 0 && len(ent.waiters) == 0
	} else {
		canGrant = !ent.writer && len(ent.waiters) == 0
	}
	if canGrant {
		if write {
			ent.writer = true
		} else {
			ent.readers++
		}
		l.mu.Unlock()
		return l.makeRelease(key, write), nil
	}

	w := &rwWaiter{write: write, ready: make(chan struct{})}
	ent.waiters = append(ent.waiters, w)
	l.mu.Unlock()

	select {
	case <-w.ready:
		return l.makeRelease(key, write), nil
	case <-ctx.Done():
		l.mu.Lock()
		select {
		case <-w.ready:
			l.mu.Unlock()
			l.makeRelease(key, write)()
		default:
			if cur, exists := l.entries[key]; exists {
				if idx := slices.Index(cur.waiters, w); idx >= 0 {
					cur.waiters = slices.Delete(cur.waiters, idx, idx+1)
				}
				l.drainLocked(key, cur)
			}
			l.mu.Unlock()
		}
		return nil, ctx.Err()
	}
}

// AcquireMany deduplicates and lexicographically sorts rawPaths before acquiring each lock to prevent deadlocks.
func (l *pathRWLock) AcquireMany(ctx context.Context, rawPaths []string, write bool) (func(), error) {
	if len(rawPaths) == 0 {
		return func() {}, nil
	}
	uniq := make([]string, 0, len(rawPaths))
	for _, p := range rawPaths {
		clean := filepath.Clean(strings.TrimSpace(p))
		if clean == "" || slices.Contains(uniq, clean) {
			continue
		}
		uniq = append(uniq, clean)
	}
	slices.Sort(uniq)
	releases := make([]func(), 0, len(uniq))
	releaseAll := func() {
		for _, release := range slices.Backward(releases) {
			release()
		}
	}
	for _, p := range uniq {
		rel, err := l.Acquire(ctx, p, write)
		if err != nil {
			releaseAll()
			return nil, err
		}
		releases = append(releases, rel)
	}
	var once sync.Once
	return func() { once.Do(releaseAll) }, nil
}

func (l *pathRWLock) makeRelease(key string, write bool) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			ent, ok := l.entries[key]
			if !ok {
				return
			}
			if write {
				ent.writer = false
			} else if ent.readers > 0 {
				ent.readers--
			}
			l.drainLocked(key, ent)
		})
	}
}

func (l *pathRWLock) drainLocked(key string, ent *pathLockEntry) {
	for len(ent.waiters) > 0 {
		head := ent.waiters[0]
		if head.write {
			if ent.writer || ent.readers > 0 {
				break
			}
			ent.waiters = ent.waiters[1:]
			ent.writer = true
			close(head.ready)
			break
		}
		if ent.writer {
			break
		}
		ent.waiters = ent.waiters[1:]
		ent.readers++
		close(head.ready)
	}
	if !ent.writer && ent.readers == 0 && len(ent.waiters) == 0 {
		delete(l.entries, key)
	}
}
