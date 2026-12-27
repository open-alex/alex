package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// A review belongs to the reply of the last completed mission instruction.
// Look up the same receipt for the page and for a write in its transaction.
// A new turn in the conversation invalidates it, even without another revision.
type reviewReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type reviewCriteria struct {
	names   []string
	checked []int
	retry   string
}

func reviewOf(ctx context.Context, db reviewReader, mid domain.MissionID, revision int, reply domain.MessageID, tid domain.ThreadID, queued string) (reviewCriteria, error) {
	var criteria reviewCriteria
	var raw, created, control, names, checked string
	err := db.QueryRowContext(ctx, `SELECT i.item,r.created_at,coalesce(w.control_json,''),r.milestones_json,
        CASE WHEN w.revision=m.current_revision_no THEN w.checked_json ELSE '[]' END,
        coalesce((SELECT json_extract(f.item,'$.request_id') FROM instructions f
            WHERE f.mission_id=m.id AND f.source='mission' AND f.rowid>i.rowid AND f.status='failed'
            AND json_extract(f.item,'$.result_id')=?3 ORDER BY f.rowid DESC LIMIT 1),'')
        FROM missions m JOIN mission_revisions r ON r.id=m.current_revision_id AND r.mission_id=m.id
        LEFT JOIN mission_workspace w ON w.mission_id=m.id
        JOIN instructions i ON i.rowid=(SELECT max(x.rowid) FROM instructions x WHERE x.mission_id=m.id AND x.source IN ('chat','mission')
            AND json_extract(x.item,'$.others') IS NULL AND (?5='' OR x.status<>'pending')
            AND NOT (x.source='mission' AND x.status='failed' AND x.delivery='' AND x.session_id=''
                AND coalesce(json_extract(x.item,'$.result_id'),'')=?3 AND (?4='' OR coalesce(json_extract(x.item,'$.thread_id'),'')=?4)
                AND json_extract(x.item,'$.command_id') IS NULL AND json_extract(x.item,'$.input_message_id') IS NULL
                AND json_extract(x.item,'$.reply_message_id') IS NULL))
        JOIN threads t ON t.id=json_extract(i.item,'$.thread_id') AND t.agent_id=m.agent_id AND t.mission_id=m.id AND t.archived_at=''
        JOIN messages a ON a.id=json_extract(i.item,'$.reply_message_id') AND a.session_id=i.session_id AND a.thread_id=t.id
        WHERE m.id=?1 AND m.status='active' AND m.current_revision_no=?2 AND r.revision_no=?2
        AND i.source='mission' AND i.status='done' AND i.delivery='done' AND i.id=json_extract(i.item,'$.command_id')
        AND a.id=?3 AND a.sender_type='assistant' AND a.recalled=0 AND a.unfinished=0 AND trim(a.content)<>''
        AND (?4='' OR t.id=?4)
        AND NOT EXISTS (SELECT 1 FROM instructions b WHERE b.mission_id=m.id AND (b.status IN ('in_flight','needs_review') OR b.status='pending' AND ?5='') AND json_extract(b.item,'$.others') IS NULL)
        AND NOT EXISTS (SELECT 1 FROM threads t WHERE t.mission_id=m.id AND (t.slot_state NOT IN ('idle','released') AND NOT `+TheirTurn+` OR `+TheyWrite+`))`,
		mid, revision, reply, tid, queued).Scan(&raw, &created, &control, &names, &checked, &criteria.retry)
	if errors.Is(err, sql.ErrNoRows) {
		return criteria, ErrStaleControl
	}
	if err != nil {
		return criteria, err
	}
	var it MissionMailboxItem
	c, err := ParseControl(control)
	if err != nil || json.Unmarshal([]byte(raw), &it) != nil || !it.currentFor(revision, parseTime(created)) {
		return criteria, ErrStaleControl
	}
	if c.Revision != 0 && c.Revision != revision || c.WaitID != "" || c.LeftHalf() || c.Uncommitted.Open() || len(c.Unseen) > 0 || c.Blind != nil || c.Reminder {
		return criteria, ErrStaleControl
	}
	if queued == "" && (c.Phase != "" && c.Phase != "review" || c.Unfinished() != "") || queued != "" && c.Phase != "queued" && c.Phase != "working" {
		return criteria, ErrStaleControl
	}
	if json.Unmarshal([]byte(names), &criteria.names) != nil || len(criteria.names) == 0 || json.Unmarshal([]byte(checked), &criteria.checked) != nil {
		return criteria, ErrStaleControl
	}
	return criteria, nil
}

func (s *Store) CanReview(ctx context.Context, mid domain.MissionID, revision int, it MissionMailboxItem) bool {
	resultID, retry := it.ReplyID, ""
	if it.Status == "failed" && it.ResultID != "" && it.RequestID != "" {
		resultID, retry = it.ResultID, it.RequestID
	}
	c, err := reviewOf(ctx, s.reader, mid, revision, resultID, it.ThreadID, "")
	return err == nil && c.retry == retry
}

func (c reviewCriteria) eligible(indices []int) bool {
	for n, i := range indices {
		if i < 0 || i >= len(c.names) || n > 0 && i <= indices[n-1] || slices.Contains(c.checked, i) || strings.TrimSpace(c.names[i]) == "" {
			return false
		}
	}
	return len(indices) > 0
}

// The labels are taken from the version he saw, never from the browser.
// Keep the original numbering so the receipt can be compared to the checklist.
func prepareRepair(ctx context.Context, tx *sql.Tx, mid domain.MissionID, revision int, it *MissionMailboxItem) error {
	c, err := reviewOf(ctx, tx, mid, revision, it.ResultID, it.ThreadID, "")
	if err != nil {
		return err
	}
	if c.retry != it.RetryOf || len(it.Failed) == 0 || it.ThreadID == "" || it.OwnerEntry == "" || it.Others {
		return ErrStaleControl
	}
	it.Failed = slices.Clone(it.Failed)
	slices.Sort(it.Failed)
	if !c.eligible(it.Failed) {
		return say.Errorf("只能选择尚未通过的验收条件，请刷新后重新选择")
	}
	var b strings.Builder
	b.WriteString(say.T("只返修以下未通过的验收条件。保留其他已完成的内容，逐项说明修改和验证结果。"))
	for _, i := range it.Failed {
		fmt.Fprintf(&b, "\n%d. %s", i+1, c.names[i])
	}
	if it.RepairNote = strings.TrimSpace(it.Instruction); it.RepairNote != "" {
		b.WriteString("\n\n" + say.T("仅针对以上条目的补充说明") + "\n" + it.RepairNote)
	}
	it.Instruction = b.String()
	return nil
}

// A web request can outlive its connection, and a queued instruction can
// outlive the result it was about. Recheck before claiming the FIFO slot.
func staleRepair(ctx context.Context, tx *sql.Tx, it *MissionMailboxItem, now time.Time) (bool, error) {
	c, err := reviewOf(ctx, tx, it.MissionID, it.ControlRevision, it.ResultID, it.ThreadID, it.ID)
	if err != nil && !errors.Is(err, ErrStaleControl) {
		return false, err
	}
	if err == nil && c.retry == it.RetryOf && c.eligible(it.Failed) {
		return false, nil
	}
	it.Status, it.ProcessedAt, it.Error = "cancelled", &now, say.T("目标、结果或已通过项有变化，这次返修没有开始。请重新核对。")
	err = rewriteControl(ctx, tx, it.MissionID, func(c MissionControl) string {
		if c.Revision == it.ControlRevision && c.Thread == it.ThreadID && c.Phase == "queued" && c.WaitID == "" {
			c.Generation = domain.NewID("gen")
			if !c.Return() {
				c.Phase, c.Detail, c.AskAt = "review", it.Error, time.Time{}
			}
		}
		return c.of(c.Revision)
	})
	return true, err
}
