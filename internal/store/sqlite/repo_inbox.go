package sqlite

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// inboxQuery projects genuinely external channel intake (external_safe masks), API/event-rule
// alerts, and still-actionable system notices (timers and currently waiting/verifying milestones),
// excluding ordinary Web turns, the owner's own private channel chats, archived noise, and
// resolved/closed milestone history.
const inboxQuery = `WITH candidates AS (
 SELECT t.id, t.created_at, t.thread_id, t.source_actor, t.origin, t.source_channel,
        h.title, h.state AS thread_state,
        (coalesce(h.origin_mask_id,'') <> '' AND coalesce(mk.visibility,'external_safe') = 'external_safe') AS masked,
        coalesce(m.id,'') AS thread_matter_id,
        CASE WHEN t.origin='system' AND t.source_channel='engine'
                  AND t.source_message_id LIKE 'milestone:%'
                  AND instr(substr(t.source_message_id, 11), ':') > 1
             THEN substr(t.source_message_id, 11, instr(substr(t.source_message_id, 11), ':') - 1)
             ELSE '' END AS derived_matter_id,
        row_number() OVER(PARTITION BY t.source_channel,
          CASE WHEN t.source_message_id='' THEN 'turn:'||t.id ELSE 'ext:'||t.source_message_id END
          ORDER BY t.created_at, t.id) AS position
 FROM turns t
 JOIN threads h ON h.id=t.thread_id AND h.tenant_id=t.tenant_id
 LEFT JOIN channel_masks mk ON mk.tenant_id=h.tenant_id AND mk.id=h.origin_mask_id
 LEFT JOIN matters m ON m.thread_id=h.id AND m.tenant_id=h.tenant_id
   AND m.owner_user_id=h.owner_user_id AND m.space_id=h.space_id
 WHERE t.tenant_id=? AND h.owner_user_id=? AND h.space_id=?
   AND h.source_channel NOT LIKE 'system:%'
   AND h.source_channel<>'goal-import'
   AND (
     (t.origin IN ('api','event_rule') AND t.user_text<>'')
     OR (t.origin='channel' AND t.user_text<>''
         AND coalesce(h.origin_mask_id,'')<>''
         AND coalesce(mk.visibility,'external_safe')='external_safe')
     OR (t.origin='system' AND t.source_channel='timer' AND t.assistant_text<>'')
     OR (t.origin='system' AND t.source_channel='engine' AND t.assistant_text<>''
         AND (t.source_message_id LIKE 'milestone:%:%:waiting_human:%'
              OR t.source_message_id LIKE 'milestone:%:%:verifying:%'))
   )
), messages AS (
 SELECT t.id, t.created_at, t.thread_id, t.source_actor, t.origin, t.source_channel, t.title,
        t.thread_state, t.masked,
        coalesce(cm.id, NULLIF(dm.id,''), t.thread_matter_id) AS matter_id,
        coalesce(dm.state,'') AS derived_matter_state,
        cm.id IS NOT NULL AS manual,
        coalesce(c.is_read, 0) AS is_read,
        coalesce(c.is_reference, 0) AS is_reference,
        coalesce(c.version, 0) AS version,
        (c.turn_id IS NOT NULL) AS has_choice
 FROM candidates t
 LEFT JOIN inbox_choices c ON c.tenant_id=? AND c.owner_user_id=? AND c.space_id=? AND c.turn_id=t.id
 LEFT JOIN matters cm ON cm.tenant_id=c.tenant_id AND cm.owner_user_id=c.owner_user_id AND cm.space_id=c.space_id AND cm.id=c.matter_id
 LEFT JOIN matters dm ON dm.tenant_id=? AND dm.owner_user_id=? AND dm.space_id=? AND t.derived_matter_id<>'' AND dm.id=t.derived_matter_id
 WHERE t.position=1
) `

const (
	inboxPending = `origin IN ('channel','api','event_rule') AND matter_id='' AND is_reference=0`
	// Default space inbox hides archived threads (except unread/untriaged external-mask guest turns),
	// and drops engine milestones once their derived matter is no longer waiting_human/verifying
	// (unless manually filed to a matter; reading a closed milestone must never keep it pinned).
	inboxDefaultVisible = `NOT (origin='system' AND source_channel='engine' AND derived_matter_state NOT IN ('waiting_human','verifying') AND manual=0)` +
		` AND (thread_state<>'archived' OR (masked=1 AND (is_read=0 OR (` + inboxPending + `))))`
	inboxLimit = 50
)

func inboxBaseArgs(scope domain.AuthScope, space string) []any {
	return []any{
		scope.TenantID, scope.UserID, space,
		scope.TenantID, scope.UserID, space,
		scope.TenantID, scope.UserID, space,
	}
}

func (b *repoBundle) ListInbox(ctx context.Context, scope domain.AuthScope, space string, f domain.InboxFilter) (domain.InboxPage, error) {
	var page domain.InboxPage
	scope, err := requireScope(scope)
	if err != nil {
		return page, err
	}
	baseArgs := inboxBaseArgs(scope, space)
	if f.Message == "" {
		countWhere := inboxDefaultVisible
		countArgs := append([]any(nil), baseArgs...)
		if f.Matter != "" {
			countWhere = "matter_id=?"
			countArgs = append(countArgs, f.Matter)
		}
		var totals []struct {
			SourceChannel   string
			Unread, Pending int
		}
		err = b.r.WithContext(ctx).Raw(
			inboxQuery+`SELECT source_channel,sum(is_read=0) AS unread,sum(`+inboxPending+`) AS pending FROM messages WHERE `+countWhere+` GROUP BY source_channel ORDER BY source_channel`,
			countArgs...,
		).Scan(&totals).Error
		if err != nil {
			return page, b.store.classifyErr(err)
		}
		for _, row := range totals {
			page.Channels = append(page.Channels, row.SourceChannel)
			page.Unread += row.Unread
			page.Pending += row.Pending
		}
		if f.Filter == "counts" {
			if err := b.r.WithContext(ctx).Raw(
				inboxQuery+`SELECT matter_id AS matter, source_channel AS channel, count(*) AS count FROM messages WHERE `+countWhere+` AND matter_id<>'' GROUP BY matter_id, source_channel`,
				countArgs...,
			).Scan(&page.Links).Error; err != nil {
				return page, b.store.classifyErr(err)
			}
			return page, nil
		}
	}

	args := append([]any(nil), baseArgs...)
	where := inboxDefaultVisible
	if f.Message != "" {
		where = "id=?"
		args = append(args, f.Message)
	} else if f.Matter != "" {
		where = "matter_id=?"
		args = append(args, f.Matter)
	}
	if f.Channel != "" {
		where += " AND source_channel=?"
		args = append(args, f.Channel)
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
		ID, ThreadID, SourceActor, Origin, SourceChannel, MatterID, Title, Preview, Body string
		AssistantText, TurnStatus, QuotedJSON                                            string
		CreatedAt                                                                        int64
		IsRead, IsReference, Manual, Masked                                              bool
		Version                                                                          int
	}
	rawText := "CASE WHEN t.origin='system' THEN t.assistant_text ELSE t.user_text END"
	bodyCol := "''"
	if f.Message != "" {
		bodyCol = rawText
	}
	err = b.r.WithContext(ctx).Raw(
		inboxQuery+`, batch AS (SELECT * FROM messages WHERE `+where+` ORDER BY created_at DESC,id DESC LIMIT ?)
 SELECT b.id, b.thread_id, b.source_actor, b.origin, b.source_channel, b.matter_id, b.title,
        substr(`+rawText+`, 1, 180) AS preview, `+bodyCol+` AS body,
        CASE WHEN t.origin='system' THEN '' ELSE substr(t.assistant_text, 1, 800) END AS assistant_text,
        t.status AS turn_status, t.quoted_json,
        b.created_at, b.is_read, b.is_reference, b.manual, b.masked, b.version
 FROM batch b JOIN turns t ON t.id=b.id
 ORDER BY b.created_at DESC, b.id DESC`,
		args...,
	).Scan(&rows).Error
	if err != nil {
		return page, b.store.classifyErr(err)
	}
	if len(rows) > inboxLimit {
		rows = rows[:inboxLimit]
		page.Next = rows[inboxLimit-1].ID
	}
	for _, row := range rows {
		kind := "channel"
		switch row.Origin {
		case "system":
			kind = "notice"
		case "event_rule":
			kind = "event"
		}
		replyStatus := "none"
		if row.Origin != "system" {
			switch domain.TurnStatus(row.TurnStatus) {
			case domain.TurnStatusRunning:
				replyStatus = "running"
			case domain.TurnStatusFailed:
				replyStatus = "failed"
			case domain.TurnStatusSucceeded:
				if row.AssistantText != "" {
					replyStatus = "ready"
				}
			case domain.TurnStatusCanceled:
				replyStatus = "none"
			}
		}
		page.Messages = append(page.Messages, domain.InboxMessage{
			ID:           row.ID,
			Channel:      row.SourceChannel,
			Sender:       row.SourceActor,
			Subject:      row.Title,
			Preview:      row.Preview,
			Kind:         kind,
			Masked:       row.Masked,
			Body:         row.Body,
			ReplyPreview: row.AssistantText,
			ReplyStatus:  replyStatus,
			Quoted:       domain.UnmarshalQuotedJSON(row.QuotedJSON),
			Thread:       row.ThreadID,
			Matter:       row.MatterID,
			Read:         row.IsRead,
			Manual:       row.Manual,
			Reference:    row.IsReference,
			Version:      row.Version,
			Received:     time.Unix(0, row.CreatedAt).UTC(),
		})
	}
	return page, nil
}

type inboxChoiceRow struct {
	TenantID, OwnerUserID, SpaceID, TurnID, MatterID string
	IsRead, IsReference                              bool
	Version                                          int
}

func (inboxChoiceRow) TableName() string { return "inbox_choices" }

// SaveInboxReadState toggles read state idempotently without bumping classification version,
// so auto-marking read on open never causes a 409 conflict with a subsequent link/reference write.
func (b *repoBundle) SaveInboxReadState(ctx context.Context, scope domain.AuthScope, space, turnID string, read bool) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	return b.store.classifyErr(b.w.WithContext(ctx).Exec(
		`INSERT INTO inbox_choices(tenant_id, owner_user_id, space_id, turn_id, matter_id, is_read, is_reference, version)
		 VALUES(?, ?, ?, ?, '', ?, 0, 0)
		 ON CONFLICT(tenant_id, owner_user_id, space_id, turn_id) DO UPDATE SET is_read = excluded.is_read`,
		scope.TenantID, scope.UserID, space, turnID, boolToInt(read),
	).Error)
}

// MarkAllInboxRead marks every currently visible unread inbox message in space (or matter) read
// without touching classification fields or optimistic versions.
func (b *repoBundle) MarkAllInboxRead(ctx context.Context, scope domain.AuthScope, space, matterID string) (int64, error) {
	scope, err := requireScope(scope)
	if err != nil {
		return 0, err
	}
	where := inboxDefaultVisible + " AND is_read=0"
	args := inboxBaseArgs(scope, space)
	if matterID != "" {
		where = "matter_id=? AND is_read=0"
		args = append(args, matterID)
	}
	var ids []string
	if err := b.w.WithContext(ctx).Raw(
		inboxQuery+`SELECT id FROM messages WHERE `+where,
		args...,
	).Scan(&ids).Error; err != nil {
		return 0, b.store.classifyErr(err)
	}
	var marked int64
	for _, id := range ids {
		if err := b.SaveInboxReadState(ctx, scope, space, id, true); err != nil {
			return marked, err
		}
		marked++
	}
	return marked, nil
}

// SaveInboxChoice applies optimistic-locked filing changes (link / reference / clear)
// while preserving any independent read-state update.
func (b *repoBundle) SaveInboxChoice(ctx context.Context, scope domain.AuthScope, space string, m domain.InboxMessage, version int) error {
	scope, err := requireScope(scope)
	if err != nil {
		return err
	}
	if !m.Manual {
		m.Matter = ""
	}
	res := b.w.WithContext(ctx).Model(&inboxChoiceRow{}).
		Where("tenant_id=? AND owner_user_id=? AND space_id=? AND turn_id=? AND version=?", scope.TenantID, scope.UserID, space, m.ID, version).
		Updates(map[string]any{"matter_id": m.Matter, "is_reference": m.Reference, "version": version + 1})
	if res.Error != nil {
		return b.store.classifyErr(res.Error)
	}
	if res.RowsAffected == 1 {
		return nil
	}
	if version == 0 {
		row := inboxChoiceRow{
			TenantID:    scope.TenantID,
			OwnerUserID: scope.UserID,
			SpaceID:     space,
			TurnID:      m.ID,
			MatterID:    m.Matter,
			IsRead:      m.Read,
			IsReference: m.Reference,
			Version:     1,
		}
		return b.store.classifyErr(b.w.WithContext(ctx).Create(&row).Error)
	}
	return domain.ErrConflict
}
