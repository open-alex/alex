package engine

import (
	"context"
	"encoding/json/v2"
	"strings"
	"time"
	"uuid"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// OutboxAgentDispatch delivers an owner's one-time text delegation.
const OutboxAgentDispatch = "agent.dispatch"

type dispatchRef struct {
	Tenant, User, Space, ID string
}

// AgentDirectory returns only registrations and receipts owned in this space.
func (s *Service) AgentDirectory(ctx context.Context, scope domain.AuthScope, space string) ([]domain.ExternalAgent, []domain.AgentReceipt, error) {
	if err := goalAccess(ctx, s.store, scope, space); err != nil {
		return nil, nil, err
	}
	return s.store.Routing().ExternalAgents(ctx, scope, space)
}

// AgentChoice is accepted only from the interactive owner session.
type AgentChoice struct {
	Action, Space, ID, RequestID, Message, Confirmation string
	Card                                                domain.ExternalAgent
}

// ApplyAgentChoice records an owner decision and queues at most one delivery.
func (s *Service) ApplyAgentChoice(ctx context.Context, scope domain.AuthScope, c AgentChoice) (domain.ExternalAgent, error) {
	var a domain.ExternalAgent
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := goalAccess(ctx, tx, scope, c.Space); err != nil {
			return err
		}
		var err error
		if c.Action == "register" {
			a = c.Card
			a.ID = domain.NewID()
			a.Enabled = false
		} else {
			a, err = tx.Routing().GetExternalAgent(ctx, scope, c.Space, c.ID)
			if err != nil {
				return err
			}
		}
		if a.Retired {
			return domain.ErrForbidden
		}
		if c.Confirmation == "" || c.Confirmation != a.Endpoint {
			return domain.ErrConflict
		}
		now := s.now()
		topic := OutboxWorkspaceChanged
		payload := []byte("{}")
		switch c.Action {
		case "enable", "disable", "register", "retire":
			if c.Action == "retire" {
				if a.Enabled {
					return domain.ErrConflict
				}
				a.Retired = true
			}
			a.Enabled = c.Action == "enable"
			if err := tx.Routing().SaveExternalAgent(ctx, scope, c.Space, a); err != nil {
				return err
			}
		case "send":
			if !a.Enabled {
				return domain.ErrForbidden
			}
			if _, err := uuid.Parse(c.RequestID); err != nil || strings.TrimSpace(c.Message) == "" || len(c.Message) > 8192 {
				return domain.ErrInvalidInput
			}
			created, err := tx.Routing().QueueDelegation(ctx, scope, c.Space, c.RequestID, a.ID, c.Message, now)
			if err != nil || !created {
				return err
			}
			topic = OutboxAgentDispatch
			payload, err = json.Marshal(dispatchRef{scope.TenantID, scope.UserID, c.Space, c.RequestID})
			if err != nil {
				return err
			}
		default:
			return domain.ErrInvalidInput
		}
		return agentEvent(ctx, tx, scope, c.Space, "agent."+c.Action, topic, payload, now)
	})
	return a, err
}

func agentEvent(ctx context.Context, tx domain.Repos, scope domain.AuthScope, space, kind, topic string, payload []byte, now time.Time) error {
	event := domain.Event{ID: domain.NewID(), SpaceID: space, Visibility: domain.VisibilityPrivate, Source: "agent", Identity: domain.IdentityOwner, ActorUserID: scope.UserID, Kind: kind, TraceID: obs.GetCorrelation(ctx).TraceID, Summary: "外部委托记录已更新", OccurredAt: now}
	if err := tx.Events().AppendEvent(ctx, scope, event); err != nil {
		return err
	}
	return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{ID: domain.NewID(), Topic: topic, PayloadJSON: payload, IdempotencyKey: kind + ":" + event.ID, TraceID: event.TraceID, RunAt: now, MaxAttempts: 3})
}

// DeliverAgent invokes the transport only after the durable claim.
// Delivery failure or a crash cannot grant a second send.
func (s *Service) DeliverAgent(ctx context.Context, task domain.OutboxTask, send func(context.Context, string, string, string) (string, string, string)) error {
	var ref dispatchRef
	if err := json.Unmarshal(task.PayloadJSON, &ref); err != nil {
		return err
	}
	if ref.Tenant != task.TenantID || ref.Space == "" || ref.User == "" {
		return domain.ErrForbidden
	}
	scope := domain.AuthScope{TenantID: ref.Tenant, UserID: ref.User}
	var card domain.ExternalAgent
	var message string
	err := s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := goalAccess(ctx, tx, scope, ref.Space); err != nil {
			return err
		}
		var err error
		card, message, err = tx.Routing().ClaimDelegation(ctx, scope, ref.Space, ref.ID, s.now())
		return err
	})
	if err != nil || card.ID == "" {
		return err
	}
	state, result, remoteID := send(ctx, card.Endpoint, ref.ID, message)
	return s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		now := s.now()
		if err := tx.Routing().RecordDelegation(ctx, scope, ref.Space, ref.ID, "unconfirmed", state, result, remoteID, now); err != nil {
			return err
		}
		return agentEvent(ctx, tx, scope, ref.Space, "agent."+state, OutboxWorkspaceChanged, []byte("{}"), now)
	})
}

// RefreshAgentTask reads a previously accepted task. It cannot submit a
// message, change the stored destination, or turn a stale read into a send.
func (s *Service) RefreshAgentTask(ctx context.Context, scope domain.AuthScope, c AgentChoice, read func(context.Context, string, string) (string, string, string)) (domain.ExternalAgent, error) {
	var empty domain.ExternalAgent
	if err := goalAccess(ctx, s.store, scope, c.Space); err != nil {
		return empty, err
	}
	card, err := s.store.Routing().GetExternalAgent(ctx, scope, c.Space, c.ID)
	if err != nil {
		return empty, err
	}
	if card.Retired || !card.Enabled || card.Endpoint != c.Confirmation {
		return empty, domain.ErrForbidden
	}
	remote, err := s.store.Routing().AgentTask(ctx, scope, c.Space, card.ID, c.RequestID)
	if err != nil {
		return empty, err
	}
	state, result, key := read(ctx, card.Endpoint, remote)
	if remote != key || state == "unknown" {
		return empty, domain.ErrConflict
	}
	err = s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		now := s.now()
		if err := tx.Routing().RecordDelegation(ctx, scope, c.Space, c.RequestID, "accepted", state, result, key, now); err != nil {
			return err
		}
		return agentEvent(ctx, tx, scope, c.Space, "agent."+state, OutboxWorkspaceChanged, []byte("{}"), now)
	})
	return card, err
}
