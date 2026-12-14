package engine

import (
	"context"
	"fmt"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// OutboxInboxChanged invalidates only the display of the inbox.
const OutboxInboxChanged = "inbox.changed"

// OutboxWorkspaceChanged notifies connected clients that non-inbox workspace state
// (timers, external agents, capability scopes) changed without triggering inbox refetches.
const OutboxWorkspaceChanged = "workspace.changed"

// Inbox returns channel inputs and actionable system notices visible to the workspace owner.
func (s *Service) Inbox(ctx context.Context, scope domain.AuthScope, space string, filter domain.InboxFilter) (domain.InboxPage, error) {
	if err := goalAccess(ctx, s.store, scope, space); err != nil {
		return domain.InboxPage{}, err
	}
	return s.store.Routing().ListInbox(ctx, scope, space, filter)
}

// ClassifyInbox changes only an owner's reading or filing decision. In particular it
// never grants a message sender permissions, approves work, or sends replies.
// Read-state updates (read/unread/read_all) are idempotent and do not contend with
// optimistic-locked filing updates (link/reference/clear).
func (s *Service) ClassifyInbox(ctx context.Context, scope domain.AuthScope, space, id, action, matter string, version int) error {
	if action == "read_all" {
		return s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
			if err := goalAccess(ctx, tx, scope, space); err != nil {
				return err
			}
			marked, err := tx.Routing().MarkAllInboxRead(ctx, scope, space, matter)
			if err != nil || marked == 0 {
				return err
			}
			now := s.now()
			event := domain.Event{
				ID:          domain.NewID(),
				SpaceID:     space,
				ActorUserID: scope.UserID,
				Identity:    domain.IdentityOwner,
				Source:      "inbox",
				Kind:        "inbox.read_all",
				MatterID:    matter,
				Visibility:  domain.VisibilityPrivate,
				TraceID:     obs.GetCorrelation(ctx).TraceID,
				Summary:     "收件箱消息已全部标为已读",
				OccurredAt:  now,
			}
			if err := tx.Events().AppendEvent(ctx, scope, event); err != nil {
				return err
			}
			return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
				ID:             domain.NewID(),
				Topic:          OutboxInboxChanged,
				PayloadJSON:    []byte("{}"),
				TraceID:        event.TraceID,
				RunAt:          now,
				MaxAttempts:    5,
				IdempotencyKey: fmt.Sprintf("inbox:read_all:%s:%s:%s", space, matter, event.ID),
			})
		})
	}
	if id == "" || version < 0 {
		return domain.ErrInvalidInput
	}
	return s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		if err := goalAccess(ctx, tx, scope, space); err != nil {
			return err
		}
		page, err := tx.Routing().ListInbox(ctx, scope, space, domain.InboxFilter{Message: id})
		if err != nil {
			return err
		}
		if len(page.Messages) != 1 {
			return domain.ErrNotFound
		}
		item := page.Messages[0]
		now := s.now()
		switch action {
		case "read", "unread":
			want := action == "read"
			if item.Read == want {
				return nil
			}
			if err := tx.Routing().SaveInboxReadState(ctx, scope, space, id, want); err != nil {
				return err
			}
			event := domain.Event{
				ID:          domain.NewID(),
				SpaceID:     space,
				ActorUserID: scope.UserID,
				Identity:    domain.IdentityOwner,
				Source:      "inbox",
				Kind:        "inbox." + action,
				ThreadID:    item.Thread,
				MatterID:    item.Matter,
				Visibility:  domain.VisibilityPrivate,
				TraceID:     obs.GetCorrelation(ctx).TraceID,
				Summary:     "收件箱阅读状态已更新",
				OccurredAt:  now,
			}
			if err := tx.Events().AppendEvent(ctx, scope, event); err != nil {
				return err
			}
			return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
				ID:             domain.NewID(),
				Topic:          OutboxInboxChanged,
				PayloadJSON:    []byte("{}"),
				TraceID:        event.TraceID,
				RunAt:          now,
				MaxAttempts:    5,
				IdempotencyKey: fmt.Sprintf("inbox:%s:%s:%s", id, action, event.ID),
			})
		case "clear":
			if !item.Manual && !item.Reference {
				return nil
			}
			item.Manual = false
			item.Matter = ""
			item.Reference = false
		case "link":
			if matter == "" {
				return domain.ErrInvalidInput
			}
			if item.Matter == matter {
				return nil
			}
			if item.Matter != "" {
				return domain.ErrConflict
			}
			m, err := tx.Matters().GetMatter(ctx, scope, matter)
			if err != nil {
				return err
			}
			if m.SpaceID != space || m.OwnerUserID != scope.UserID || m.State == domain.MatterStateCanceled || m.State == domain.MatterStateDone {
				return domain.ErrForbidden
			}
			if m.ThreadID != "" {
				thread, err := tx.Threads().GetThread(ctx, scope, m.ThreadID)
				if err != nil {
					return err
				}
				if !visibleDiscussion(thread, scope, space) {
					return domain.ErrForbidden
				}
			}
			item.Matter = m.ID
			item.Manual = true
			item.Reference = false
		case "reference":
			if item.Reference {
				return nil
			}
			if item.Matter != "" {
				return domain.ErrConflict
			}
			item.Reference = true
		default:
			return domain.ErrInvalidInput
		}
		if item.Version != version {
			return domain.ErrConflict
		}
		if err := tx.Routing().SaveInboxChoice(ctx, scope, space, item, version); err != nil {
			return err
		}
		event := domain.Event{
			ID:          domain.NewID(),
			SpaceID:     space,
			ActorUserID: scope.UserID,
			Identity:    domain.IdentityOwner,
			Source:      "inbox",
			Kind:        "inbox." + action,
			ThreadID:    item.Thread,
			MatterID:    item.Matter,
			Visibility:  domain.VisibilityPrivate,
			TraceID:     obs.GetCorrelation(ctx).TraceID,
			Summary:     "收件箱归类记录已更新",
			OccurredAt:  now,
		}
		if err := tx.Events().AppendEvent(ctx, scope, event); err != nil {
			return err
		}
		return tx.Outbox().EnqueueOutbox(ctx, scope, domain.OutboxTask{
			ID:             domain.NewID(),
			Topic:          OutboxInboxChanged,
			PayloadJSON:    []byte("{}"),
			TraceID:        event.TraceID,
			RunAt:          now,
			MaxAttempts:    5,
			IdempotencyKey: fmt.Sprintf("inbox:%s:%d", id, version+1),
		})
	})
}
