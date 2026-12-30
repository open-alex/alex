package hub

import (
	"context"
	"database/sql"
	"errors"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func forkPointKey(reply domain.MessageID) string { return "fork-point:" + string(reply) }

// noteForkPoint keeps what the executor calls the turn that ended with an answer.
func noteForkPoint(ctx context.Context, h *Hub, reply domain.MessageID, turn string) error {
	if reply == "" || turn == "" {
		return nil
	}
	return h.store.SetSystemState(ctx, forkPointKey(reply), turn)
}

// forkAfter is how a session begins that knows what the one before knew when it had
// given this answer, and nothing later. It is nil if that is not on record, as for
// answers from before 2026-12-30, those that broke off, and executors that cannot fork.
// Whether the next turn may know all that is up to the caller, and so is the note.
func forkAfter(ctx context.Context, h *Hub, reply domain.MessageID) (*protocol.Fork, domain.Session, error) {
	turn, err := h.store.GetSystemState(ctx, forkPointKey(reply))
	if errors.Is(err, sql.ErrNoRows) || err == nil && turn == "" {
		return nil, domain.Session{}, nil
	}
	if err != nil {
		return nil, domain.Session{}, err
	}
	found, err := h.store.Words(ctx, []domain.MessageID{reply}, 1)
	msg, there := found[reply]
	if err != nil || !there {
		return nil, domain.Session{}, err
	}
	from, err := h.store.GetSession(ctx, msg.SessionID)
	if err != nil || msg.Recalled || from.CLISessionRef == "" || !h.nodes.forks(from.NodeID) {
		return nil, from, err
	}
	return &protocol.Fork{Session: from.ID, Ref: from.CLISessionRef, At: turn}, from, nil
}
