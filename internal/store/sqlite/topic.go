package sqlite

import (
	"context"
	"github.com/open-alex/alex/internal/domain"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"time"
)

type topicEntryRow struct {
	ID, TenantID, OwnerUserID, SpaceID, Topic, ThreadID, Kind, Body, MatterID string
	CreatedAt                                                                 int64
}

func (topicEntryRow) TableName() string { return "topic_entries" }

func (b *repoBundle) AddTopicEntry(ctx context.Context, scope domain.AuthScope, e domain.TopicEntry) (bool, error) {
	if _, err := requireScope(scope); err != nil {
		return false, err
	}
	row := topicEntryRow{ID: e.ID, TenantID: scope.TenantID, OwnerUserID: scope.UserID, SpaceID: e.SpaceID, Topic: e.Topic, ThreadID: e.ThreadID, Kind: e.Kind, Body: e.Body, MatterID: e.MatterID, CreatedAt: e.CreatedAt.UnixNano()}
	res := b.w.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	return res.RowsAffected > 0, b.store.classifyErr(res.Error)
}

func (b *repoBundle) ListTopicEntries(ctx context.Context, scope domain.AuthScope, spaceID, topic, cursor string) ([]domain.TopicEntry, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	q := b.r.WithContext(ctx).Model(&topicEntryRow{}).Where("tenant_id = ? AND owner_user_id = ? AND space_id = ? AND topic = ?", scope.TenantID, scope.UserID, spaceID, topic)
	if cursor != "" {
		var mark topicEntryRow
		if err := q.Session(&gorm.Session{}).Where("id = ?", cursor).First(&mark).Error; err != nil {
			return nil, b.store.classifyErr(err)
		}
		q = q.Where("(created_at,id) < (?,?)", mark.CreatedAt, mark.ID)
	}
	var rows []topicEntryRow
	if err := q.Order("created_at DESC, id DESC").Limit(50).Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	out := make([]domain.TopicEntry, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.TopicEntry{ID: r.ID, SpaceID: r.SpaceID, Topic: r.Topic, ThreadID: r.ThreadID, Kind: r.Kind, Body: r.Body, MatterID: r.MatterID, CreatedAt: time.Unix(0, r.CreatedAt).UTC()})
	}
	return out, nil
}

// TopicQuestions projects only questions potentially referring to this page's sources.
// The engine checks the exact thread links before attaching dependencies.
func (b *repoBundle) TopicQuestions(ctx context.Context, scope domain.AuthScope, space, topic string, ids []string) ([]domain.TopicEntry, error) {
	if _, err := requireScope(scope); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	q := b.r.WithContext(ctx).Model(&topicEntryRow{}).Where("tenant_id=? AND owner_user_id=? AND space_id=? AND topic=? AND kind='question'", scope.TenantID, scope.UserID, space, topic)
	matches := b.r.WithContext(ctx).Where("thread_id IN ?", ids)
	for _, id := range ids {
		matches = matches.Or("instr(body,?)>0 OR instr(body,?)>0", "?t="+id, "&t="+id)
	}
	var rows []topicEntryRow
	if err := q.Where(matches).Select("id", "thread_id", "body").Order("created_at ASC,id ASC").Find(&rows).Error; err != nil {
		return nil, b.store.classifyErr(err)
	}
	result := make([]domain.TopicEntry, 0, len(rows))
	for _, row := range rows {
		result = append(result, domain.TopicEntry{ID: row.ID, ThreadID: row.ThreadID, Body: row.Body, Kind: "question"})
	}
	return result, nil
}
