package engine

import (
	"context"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"strings"
)

// ShareTopicEntry validates the source inside the write transaction so a concurrent
// move cannot publish a note to a different topic. No run or prompt is created.
func (s *Service) ShareTopicEntry(ctx context.Context, scope domain.AuthScope, e domain.TopicEntry) error {
	e.Body = strings.TrimSpace(e.Body)
	if e.Body == "" || len([]rune(e.Body)) > 2000 || e.Topic == "" {
		return domain.ErrInvalidInput
	}
	e.ID = domain.NewID()
	e.CreatedAt = s.now()
	return s.store.WithTx(ctx, func(ctx context.Context, tx domain.Repos) error {
		t, err := tx.Threads().GetThread(ctx, scope, e.ThreadID)
		if err != nil {
			return err
		}
		if t.OwnerUserID != scope.UserID || t.Topic != e.Topic || t.State != domain.ThreadStateOpen {
			return domain.ErrForbidden
		}
		e.SpaceID = t.SpaceID
		switch e.Kind {
		case "conclusion", "question":
			e.MatterID = ""
		case "matter":
			m, err := tx.Matters().GetMatter(ctx, scope, e.Body)
			if err != nil {
				return err
			}
			if m.OwnerUserID != scope.UserID || m.SpaceID != t.SpaceID {
				return domain.ErrForbidden
			}
			e.MatterID = m.ID
			e.Body = m.Title
		default:
			return domain.ErrInvalidInput
		}
		added, err := tx.Threads().AddTopicEntry(ctx, scope, e)
		if err != nil || !added {
			return err
		}
		return tx.Events().AppendEvent(ctx, scope, domain.Event{ID: domain.NewID(), SpaceID: t.SpaceID, ThreadID: t.ID, MatterID: e.MatterID, ActorUserID: scope.UserID, TraceID: obs.GetCorrelation(ctx).TraceID, Source: "web", Kind: "topic." + e.Kind, Summary: "已添加话题关联内容", OccurredAt: e.CreatedAt})
	})
}
