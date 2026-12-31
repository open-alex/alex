package store

import (
	"errors"
	"github.com/open-alex/alex/internal/domain"
	"testing"
)

func TestGroupMessageHasOneVoice(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	claim := func(bot string) error {
		_, err := s.TakeAsk(ctx, domain.GroupAsk{Shared: "tenant-room-om_1", ChatID: "oc_room", MessageID: "om_1", Bot: bot, Key: bot + "-om_1", State: domain.AskWaiting})
		return err
	}
	done := make(chan error, 2)
	for _, bot := range []string{"first", "second"} {
		go func() { done <- claim(bot) }()
	}
	a, b := <-done, <-done
	oneClaim := a == nil && errors.Is(b, ErrAskTaken) || b == nil && errors.Is(a, ErrAskTaken)
	if !oneClaim {
		t.Fatalf("two bots took one message: %v, %v", a, b)
	}
}
