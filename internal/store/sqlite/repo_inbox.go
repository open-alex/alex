package sqlite

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Select a single canonical turn per external message. Different connectors
// and spaces never share the identity of a message. Web questions are already
// read. They are activity, not an unassigned external request.
const inboxQuery = `WITH candidates AS (
 SELECT t.id,t.created_at,t.thread_id,t.source_actor,t.origin,t.source_channel,
        h.title,coalesce(m.id,'') AS matter_id,
        row_number() OVER(PARTITION BY t.source_channel,
          CASE WHEN t.source_message_id='' THEN 'turn:'||t.id ELSE 'ext:'||t.source_message_id END
          ORDER BY t.created_at,t.id) AS position
 FROM turns t
 JOIN threads h ON h.id=t.thread_id AND h.tenant_id=t.tenant_id
 LEFT JOIN matters m ON m.thread_id=h.id AND m.tenant_id=h.tenant_id
   AND m.owner_user_id=h.owner_user_id AND m.space_id=h.space_id
 WHERE t.tenant_id=? AND h.owner_user_id=? AND h.space_id=?
   AND coalesce(h.origin_mask_id,'')='' AND h.source_channel NOT LIKE 'system:%'
   AND h.source_channel<>'goal-import'
   AND ((t.origin IN ('web','channel','api') AND t.user_text<>'')
      OR (t.origin='system' AND t.source_channel IN ('timer','engine') AND t.assistant_text<>''))
), messages AS (
 SELECT t.id,t.created_at,t.thread_id,t.source_actor,t.origin,t.source_channel,t.title,
        coalesce(m.id,t.matter_id) AS matter_id,m.id IS NOT NULL AS manual,
        coalesce(c.is_read,t.origin='web') AS is_read,
        coalesce(c.is_reference,0) AS is_reference,coalesce(c.version,0) AS version
 FROM candidates t LEFT JOIN inbox_choices c ON c.tenant_id=? AND c.owner_user_id=? AND c.space_id=? AND c.turn_id=t.id
 LEFT JOIN matters m ON m.tenant_id=c.tenant_id AND m.owner_user_id=c.owner_user_id AND m.space_id=c.space_id AND m.id=c.matter_id
 WHERE t.position=1
) `
const inboxPending = `origin IN ('channel','api') AND matter_id='' AND is_reference=0`
const inboxLimit = 50

func (b *repoBundle) ListInbox(ctx context.Context, scope domain.AuthScope, space string, f domain.InboxFilter) (domain.InboxPage, error) {
	var page domain.InboxPage
	scope, err := requireScope(scope)
	if err != nil {
		return page, err
	}
	args := []any{scope.TenantID, scope.UserID, space, scope.TenantID, scope.UserID, space}
	if f.Message == "" {
		var totals []struct {
			SourceChannel   string
			Unread, Pending int
		}
		err = b.r.WithContext(ctx).Raw(inboxQuery+`SELECT source_channel,sum(is_read=0) AS unread,sum(`+inboxPending+`) AS pending FROM messages GROUP BY source_channel ORDER BY source_channel`, args...).Scan(&totals).Error
		if err != nil {
			return page, b.store.classifyErr(err)
		}
		for _, row := range totals {
			page.Channels = append(page.Channels, row.SourceChannel)
			page.Unread += row.Unread
			page.Pending += row.Pending
		}
		if f.Filter == "counts" {
			if err := b.r.WithContext(ctx).Raw(inboxQuery+`SELECT matter_id AS matter, source_channel AS channel,count(*) AS count FROM messages
 WHERE matter_id<>'' GROUP BY matter_id,source_channel`, args...).Scan(&page.Links).Error; err != nil {
				return page, b.store.classifyErr(err)
			}
			return page, nil
		}
	}
	where := "1=1"
	if f.Message != "" {
		where = "id=?"
		args = append(args, f.Message)
	}
	if f.Channel != "" {
		where += " AND source_channel=?"
		args = append(args, f.Channel)
	}
	if f.Matter != "" {
		where += " AND matter_id=?"
		args = append(args, f.Matter)
	}
	if f.Before != "" {
		where += " AND (created_at,id)<(SELECT created_at,id FROM messages WHERE id=?)"
		args = append(args, f.Before)
	}
	switch f.Filter {
	case "pending":
		where += " AND " + inboxPending
	case "unread":
		where += " AND is_read=0"
	case "notifications":
		where += " AND origin='system'"
	case "":
	default:
		return page, domain.ErrInvalidInput
	}
	args = append(args, inboxLimit+1)
	var rows []struct {
		ID, ThreadID, SourceActor, SourceChannel, MatterID, Title, Body string
		CreatedAt                                                       int64
		IsRead, IsReference, Manual                                     bool
		Version                                                         int
	}
	body := "substr(CASE WHEN t.origin='system' THEN t.assistant_text ELSE t.user_text END,1,100)"
	if f.Message != "" {
		body = "CASE WHEN t.origin='system' THEN t.assistant_text ELSE t.user_text END"
	}
	err = b.r.WithContext(ctx).Raw(inboxQuery+`, batch AS (SELECT * FROM messages WHERE `+where+` ORDER BY created_at DESC,id DESC LIMIT ?)
 SELECT b.*, `+body+` AS body FROM batch b JOIN turns t ON t.id=b.id
 ORDER BY b.created_at DESC,b.id DESC`, args...).Scan(&rows).Error
	if err != nil {
		return page, b.store.classifyErr(err)
	}
	if len(rows) > inboxLimit {
		rows = rows[:inboxLimit]
		page.Next = rows[inboxLimit-1].ID
	}
	for _, row := range rows {
		page.Messages = append(page.Messages, domain.InboxMessage{ID: row.ID, Channel: row.SourceChannel, Sender: row.SourceActor, Subject: row.Title, Body: row.Body, Thread: row.ThreadID, Matter: row.MatterID, Read: row.IsRead, Manual: row.Manual, Reference: row.IsReference, Version: row.Version, Received: time.Unix(0, row.CreatedAt).UTC()})
	}
	return page, nil
}

type inboxChoiceRow struct {
	TenantID, OwnerUserID, SpaceID, TurnID, MatterID string
	IsRead, IsReference                              bool
	Version                                          int
}

func (inboxChoiceRow) TableName() string { return "inbox_choices" }

func (b *repoBundle) SaveInboxChoice(ctx context.Context, scope domain.AuthScope, space string, m domain.InboxMessage, version int) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if !m.Manual {
		m.Matter = ""
	}
	row := inboxChoiceRow{TenantID: scope.TenantID, OwnerUserID: scope.UserID, SpaceID: space, TurnID: m.ID, MatterID: m.Matter, IsRead: m.Read, IsReference: m.Reference, Version: version + 1}
	if version == 0 {
		return b.store.classifyErr(b.w.WithContext(ctx).Create(&row).Error)
	}
	res := b.w.WithContext(ctx).Model(&inboxChoiceRow{}).
		Where("tenant_id=? AND owner_user_id=? AND space_id=? AND turn_id=? AND version=?", scope.TenantID, scope.UserID, space, m.ID, version).
		Updates(map[string]any{"is_read": m.Read, "matter_id": m.Matter, "is_reference": m.Reference, "version": version + 1})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected != 1 {
		return domain.ErrConflict
	}
	return nil
}
