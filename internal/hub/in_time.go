package hub

import "time"

type pending[T any] struct {
	done chan struct{}
	got  T
}

// inTime puts a question that a round of checks waits for only so long. Whoever comes
// with the same key later gets the same answer, until the key is deleted from placing.
func inTime[T any](h *Hub, key any, wait time.Duration, ask func() T) (got T, ok bool) {
	p := &pending[T]{done: make(chan struct{})}
	if was, there := h.placing.LoadOrStore(key, p); there {
		p = was.(*pending[T])
	} else {
		go func() {
			defer close(p.done)
			p.got = ask()
		}()
	}
	select {
	case <-p.done:
		return p.got, true
	case <-time.After(wait):
		return got, false
	}
}
