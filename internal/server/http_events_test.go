package server

import (
	"testing"

	"github.com/open-alex/alex/internal/obs"
)

func TestSSEBrokerCloseAllTerminatesAndRejectsSubscribers(t *testing.T) {
	t.Parallel()
	b := newSSEBroker(obs.NewMetrics())
	_, done1, unsub1 := b.Subscribe("default", "sess-1", "tok-1")
	defer unsub1()

	select {
	case <-done1:
		t.Fatal("subscriber done channel closed prematurely")
	default:
	}

	b.CloseAll()

	select {
	case <-done1:
	default:
		t.Fatal("expected active subscriber done channel to close on CloseAll")
	}

	_, done2, unsub2 := b.Subscribe("default", "sess-2", "tok-2")
	defer unsub2()
	select {
	case <-done2:
	default:
		t.Fatal("expected post-CloseAll Subscribe to return an already-closed done channel")
	}
}
