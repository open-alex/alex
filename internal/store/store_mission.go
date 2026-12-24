package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

func (s *Store) CreateMission(ctx context.Context, m domain.Mission, initialGoal string, constraints, milestones []string, authorID string) (domain.Mission, domain.MissionRevision, error) {
	return s.CreateLinkedMission(ctx, m, initialGoal, constraints, milestones, authorID, "", "")
}

// The source conversation and optional project must be linked in the same
// transaction as the non-deletable mission, even if another tab wins a race.
func (s *Store) CreateLinkedMission(ctx context.Context, m domain.Mission, initialGoal string, constraints, milestones []string, authorID, projectID string, threadID domain.ThreadID) (domain.Mission, domain.MissionRevision, error) {
	return s.createMission(ctx, m, initialGoal, constraints, milestones, authorID, projectID, func(tx *sql.Tx, mid domain.MissionID) error {
		if threadID == "" {
			return nil
		}
		if ok, err := linkMissionThread(ctx, tx, mid, threadID); err != nil {
			return err
		} else if !ok {
			return say.Errorf("对话忙碌或已有归属，未创建事项")
		}
		return nil
	})
}

// CreateRunningMission is CreateLinkedMission for what the owner says in the
// turn that is running in the conversation.
func (s *Store) CreateRunningMission(ctx context.Context, m domain.Mission, goal string, milestones []string, projectID string, threadID domain.ThreadID) (domain.Mission, error) {
	m, _, err := s.createMission(ctx, m, goal, nil, milestones, "owner", projectID, func(tx *sql.Tx, mid domain.MissionID) error {
		return linkRunningTurn(ctx, tx, mid, threadID, "", "")
	})
	return m, err
}

func (s *Store) createMission(ctx context.Context, m domain.Mission, initialGoal string, constraints, milestones []string, authorID, projectID string, link func(*sql.Tx, domain.MissionID) error) (domain.Mission, domain.MissionRevision, error) {
	if m.ID == "" {
		m.ID = domain.MissionID(domain.NewID("mis"))
	}
	now := time.Now().UTC()
	m.CreatedAt = now
	m.UpdatedAt = now
	if m.Status == "" {
		m.Status = domain.MissionActive
	}
	if m.Ledger.Objective == "" {
		m.Ledger.Objective = initialGoal
	}
	m.Ledger.MissionID = m.ID
	m.Ledger.RevisionNo = 1

	rev := domain.MissionRevision{
		ID:          domain.RevisionID(domain.NewID("rev")),
		MissionID:   m.ID,
		RevisionNo:  1,
		Goal:        initialGoal,
		Constraints: constraints,
		Milestones:  milestones,
		AuthorID:    authorID,
		Reason:      "initial mission creation",
		CreatedAt:   now,
	}
	m.CurrentRevisionNo = 1
	m.CurrentRevisionID = rev.ID

	ledgerStr, _ := m.Ledger.RenderBounded()
	cBytes, _ := json.Marshal(constraints)
	mBytes, _ := json.Marshal(milestones)

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return m, rev, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO missions(id, agent_id, title, status, current_revision_no, current_revision_id, ledger_json, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(m.ID), string(m.AgentID), m.Title, string(m.Status),
		m.CurrentRevisionNo, string(m.CurrentRevisionID), ledgerStr,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
	); err != nil {
		return m, rev, fmt.Errorf("insert mission: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO mission_revisions(id, mission_id, revision_no, goal, constraints_json, milestones_json, author_id, reason, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(rev.ID), string(rev.MissionID), rev.RevisionNo, rev.Goal,
		string(cBytes), string(mBytes), rev.AuthorID, rev.Reason, now.Format(time.RFC3339Nano),
	); err != nil {
		return m, rev, fmt.Errorf("insert initial revision: %w", err)
	}
	if projectID != "" {
		if _, err := tx.ExecContext(ctx, "INSERT INTO mission_workspace(mission_id,project_id) VALUES(?,?)", m.ID, projectID); err != nil {
			return m, rev, say.Errorf("项目不存在，未创建事项")
		}
	}
	if err := link(tx, m.ID); err != nil {
		return m, rev, err
	}
	if err := tx.Commit(); err != nil {
		return m, rev, err
	}
	return m, rev, nil
}

// ReviseMission appends a new immutable revision_no and updates mission head pointers + ledger.
// A nil list inherits the current revision's value. An explicit empty list clears it.
func (s *Store) ReviseMission(ctx context.Context, missionID domain.MissionID, goal string, constraints, milestones []string, authorID, reason string) (domain.Mission, domain.MissionRevision, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Mission{}, domain.MissionRevision{}, err
	}
	defer func() { _ = tx.Rollback() }()
	m, rev, err := reviseMission(ctx, tx, missionID, goal, constraints, milestones, authorID, reason)
	if err != nil {
		return domain.Mission{}, rev, err
	}
	// A condition or old repair must never run against a revised goal.
	if _, err := tx.ExecContext(ctx, `UPDATE triggers SET enabled=0 WHERE mission_id=? AND kind='condition' AND enabled=1`, missionID); err != nil {
		return domain.Mission{}, rev, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mission_workspace SET control_json='' WHERE mission_id=?`, missionID); err != nil {
		return domain.Mission{}, rev, err
	}
	if err := stopPendingControl(ctx, tx, missionID, say.T("目标已修改，原自动步骤停止")); err != nil {
		return domain.Mission{}, rev, err
	}
	if err := stopChainTx(ctx, tx, missionID, say.T("目标版本发生变化，请重新确认下一步")); err != nil {
		return domain.Mission{}, rev, err
	}
	return m, rev, tx.Commit()
}

// ClaimMission makes the owner's goal of what Alex had opened for one change.
// What was made is checked as a part of it, and a wait goes on.
func (s *Store) ClaimMission(ctx context.Context, missionID domain.MissionID, title, goal string, milestones []string, reason string) (domain.Mission, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Mission{}, err
	}
	defer func() { _ = tx.Rollback() }()
	m, _, err := reviseMission(ctx, tx, missionID, goal, nil, append([]string{}, milestones...), "owner", reason)
	if err != nil {
		return domain.Mission{}, err
	}
	m.Title = title
	if _, err := tx.ExecContext(ctx, `UPDATE missions SET title=? WHERE id=?`, title, missionID); err != nil {
		return domain.Mission{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mission_workspace SET control_json=json_set(control_json,'$.revision',?,'$.generation',?) WHERE mission_id=? AND control_json<>''`, m.CurrentRevisionNo, domain.NewID("gen"), missionID); err != nil {
		return domain.Mission{}, err
	}
	if err := stopPendingControl(ctx, tx, missionID, say.T("目标已修改，原自动步骤停止")); err != nil {
		return domain.Mission{}, err
	}
	return m, tx.Commit()
}

func reviseMission(ctx context.Context, tx *sql.Tx, missionID domain.MissionID, goal string, constraints, milestones []string, authorID, reason string) (domain.Mission, domain.MissionRevision, error) {
	var curNo int
	var aid, title, st, ledgerJSON, cAt string
	var currentConstraints, currentMilestones string
	if err := tx.QueryRowContext(ctx,
		`SELECT m.agent_id, m.title, m.status, m.current_revision_no, m.ledger_json, m.created_at,
		        r.constraints_json, r.milestones_json
		 FROM missions m JOIN mission_revisions r ON r.id=m.current_revision_id
		 WHERE m.id=?`,
		string(missionID),
	).Scan(&aid, &title, &st, &curNo, &ledgerJSON, &cAt, &currentConstraints, &currentMilestones); err != nil {
		return domain.Mission{}, domain.MissionRevision{}, err
	}

	if st == string(domain.MissionCompleted) || st == string(domain.MissionArchived) {
		return domain.Mission{}, domain.MissionRevision{}, say.Errorf("请先重新打开事项")
	}
	if constraints == nil {
		if err := json.Unmarshal([]byte(currentConstraints), &constraints); err != nil {
			return domain.Mission{}, domain.MissionRevision{}, fmt.Errorf("decode current constraints: %w", err)
		}
	}
	if milestones == nil {
		if err := json.Unmarshal([]byte(currentMilestones), &milestones); err != nil {
			return domain.Mission{}, domain.MissionRevision{}, fmt.Errorf("decode current milestones: %w", err)
		}
	}
	var ledger domain.WorkingStateLedger
	_ = json.Unmarshal([]byte(ledgerJSON), &ledger)
	ledger.MissionID = missionID
	ledger.RevisionNo = curNo + 1
	ledger.Objective = goal

	now := time.Now().UTC()
	rev := domain.MissionRevision{
		ID:          domain.RevisionID(domain.NewID("rev")),
		MissionID:   missionID,
		RevisionNo:  curNo + 1,
		Goal:        goal,
		Constraints: constraints,
		Milestones:  milestones,
		AuthorID:    authorID,
		Reason:      reason,
		CreatedAt:   now,
	}
	cBytes, _ := json.Marshal(constraints)
	mBytes, _ := json.Marshal(milestones)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO mission_revisions(id, mission_id, revision_no, goal, constraints_json, milestones_json, author_id, reason, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(rev.ID), string(rev.MissionID), rev.RevisionNo, rev.Goal,
		string(cBytes), string(mBytes), rev.AuthorID, rev.Reason, now.Format(time.RFC3339Nano),
	); err != nil {
		return domain.Mission{}, rev, err
	}

	renderedLedger, _ := ledger.RenderBounded()
	if _, err := tx.ExecContext(ctx,
		`UPDATE missions SET current_revision_no=?, current_revision_id=?, ledger_json=?, updated_at=? WHERE id=?`,
		rev.RevisionNo, string(rev.ID), renderedLedger, now.Format(time.RFC3339Nano), string(missionID),
	); err != nil {
		return domain.Mission{}, rev, err
	}

	m := domain.Mission{
		ID:                missionID,
		AgentID:           domain.AgentID(aid),
		Title:             title,
		Status:            domain.MissionStatus(st),
		CurrentRevisionNo: rev.RevisionNo,
		CurrentRevisionID: rev.ID,
		Ledger:            ledger,
		CreatedAt:         parseTime(cAt),
		UpdatedAt:         now,
	}
	return m, rev, nil
}

func (s *Store) GetMission(ctx context.Context, id domain.MissionID) (domain.Mission, []domain.MissionRevision, error) {
	var m domain.Mission
	var mid, aid, st, rid, ledgerJSON, cAt, uAt string
	err := s.reader.QueryRowContext(ctx,
		`SELECT id, agent_id, title, status, current_revision_no, current_revision_id, ledger_json, created_at, updated_at
		 FROM missions WHERE id=?`, string(id),
	).Scan(&mid, &aid, &m.Title, &st, &m.CurrentRevisionNo, &rid, &ledgerJSON, &cAt, &uAt)
	if err != nil {
		return m, nil, err
	}
	m.ID = domain.MissionID(mid)
	m.AgentID = domain.AgentID(aid)
	m.Status = domain.MissionStatus(st)
	m.CurrentRevisionID = domain.RevisionID(rid)
	_ = json.Unmarshal([]byte(ledgerJSON), &m.Ledger)
	m.CreatedAt = parseTime(cAt)
	m.UpdatedAt = parseTime(uAt)

	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, revision_no, goal, constraints_json, milestones_json, author_id, reason, created_at
		 FROM mission_revisions WHERE mission_id=? ORDER BY revision_no ASC`, string(id),
	)
	if err != nil {
		return m, nil, err
	}
	defer func() { _ = rows.Close() }()
	var revs []domain.MissionRevision
	for rows.Next() {
		var r domain.MissionRevision
		var rID, cJSON, mJSON, ts string
		if err := rows.Scan(&rID, &r.RevisionNo, &r.Goal, &cJSON, &mJSON, &r.AuthorID, &r.Reason, &ts); err != nil {
			return m, nil, err
		}
		r.ID = domain.RevisionID(rID)
		r.MissionID = id
		_ = json.Unmarshal([]byte(cJSON), &r.Constraints)
		_ = json.Unmarshal([]byte(mJSON), &r.Milestones)
		r.CreatedAt = parseTime(ts)
		revs = append(revs, r)
	}
	return m, revs, rows.Err()
}

func (s *Store) ListMissions(ctx context.Context, limit int) ([]domain.Mission, error) {
	if limit <= 0 {
		limit = 50
	}
	return s.queryMissions(ctx, "ORDER BY updated_at DESC LIMIT ?", limit)
}

func (s *Store) queryMissions(ctx context.Context, clause string, args ...any) ([]domain.Mission, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, agent_id, title, status, current_revision_no, current_revision_id, ledger_json, created_at, updated_at
		 FROM missions `+clause, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Mission
	for rows.Next() {
		var m domain.Mission
		var mid, aid, st, rid, ledgerJSON, cAt, uAt string
		if err := rows.Scan(&mid, &aid, &m.Title, &st, &m.CurrentRevisionNo, &rid, &ledgerJSON, &cAt, &uAt); err != nil {
			return nil, err
		}
		m.ID = domain.MissionID(mid)
		m.AgentID = domain.AgentID(aid)
		m.Status = domain.MissionStatus(st)
		m.CurrentRevisionID = domain.RevisionID(rid)
		_ = json.Unmarshal([]byte(ledgerJSON), &m.Ledger)
		m.CreatedAt = parseTime(cAt)
		m.UpdatedAt = parseTime(uAt)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) UpdateMissionLedger(ctx context.Context, missionID domain.MissionID, ledger domain.WorkingStateLedger) error {
	ledger.MissionID = missionID
	rendered, _ := ledger.RenderBounded()
	_, err := s.writer.ExecContext(ctx,
		`UPDATE missions SET ledger_json=?, updated_at=? WHERE id=?`,
		rendered, nowRFC3339(), string(missionID),
	)
	return err
}

func (s *Store) UpdateMissionStatus(ctx context.Context, missionID domain.MissionID, status domain.MissionStatus) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE missions SET status=?, updated_at=? WHERE id=?`,
		string(status), nowRFC3339(), string(missionID),
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// MissionMailboxItem represents a persisted FIFO instruction queued for a Mission.
// One row in instructions. The same command ID is used on the wire.
type MissionMailboxItem struct {
	WaitID          domain.TriggerID `json:"wait_id,omitempty"`
	ProjectScope    string           `json:"project_scope,omitempty"`
	ControlRevision int              `json:"control_revision,omitempty"`
	Advance         *MissionAdvance  `json:"advance,omitempty"`
	Restored        bool             `json:"restored,omitempty"`
	RequestID       string           `json:"request_id,omitempty"`
	RequestHash     string           `json:"request_hash,omitempty"`
	CommandID       string           `json:"command_id,omitempty"`
	NodeID          domain.NodeID    `json:"node_id,omitempty"`
	InputID         domain.MessageID `json:"input_message_id,omitempty"`
	ReplyID         domain.MessageID `json:"reply_message_id,omitempty"`
	Result          string           `json:"result,omitempty"` // populated on authorized reads only

	ID          string           `json:"id"`
	MissionID   domain.MissionID `json:"mission_id"`
	ThreadID    domain.ThreadID  `json:"thread_id,omitempty"`
	SessionID   domain.SessionID `json:"session_id,omitempty"`
	Instruction string           `json:"instruction"`
	Goal        string           `json:"goal,omitempty"`
	Constraints []string         `json:"constraints,omitempty"`
	Milestones  []string         `json:"milestones,omitempty"`
	AuthorID    string           `json:"author_id,omitempty"`
	OwnerEntry  string           `json:"owner_entry,omitempty"` // where the verified owner said it; AuthorID alone proves nothing
	Others      bool             `json:"others,omitempty"`      // said by somebody else under a goal of the owner's; how it goes says nothing about the goal
	Reason      string           `json:"reason,omitempty"`
	NodeName    string           `json:"node,omitempty"`
	Tier        string           `json:"tier,omitempty"`
	Harness     string           `json:"harness,omitempty"`
	Model       string           `json:"model,omitempty"`
	Effort      string           `json:"effort,omitempty"`
	CWD         string           `json:"cwd,omitempty"`
	Status      string           `json:"status"` // "pending" | "in_flight" | "done" | "failed" | "interrupted"
	Error       string           `json:"error,omitempty"`
	EnqueuedAt  time.Time        `json:"enqueued_at"`
	StartedAt   *time.Time       `json:"started_at,omitempty"`
	ProcessedAt *time.Time       `json:"processed_at,omitempty"`
	StopAt      *time.Time       `json:"stop_requested_at,omitempty"`
}

// InDoubt tells whether the owner has to look what became of an instruction
// before his goal goes on.
func (it MissionMailboxItem) InDoubt() bool { return it.Status == "needs_review" && !it.Others }

// TheirTurn is true of a thread t in which others were the last to ask something.
// How that goes says nothing about a goal of the owner's either.
const TheirTurn = `EXISTS(SELECT 1 FROM instructions l WHERE json_extract(l.item,'$.others')
 AND l.rowid=(SELECT MAX(x.rowid) FROM sessions s JOIN instructions x ON x.session_id=s.id WHERE s.thread_id=t.id))`

// TheyWrite is true of a thread t in which something others asked is still under way
// that may change files, as LiveTurns has it. Alex does not look after that directory,
// or it would only read.
const TheyWrite = `EXISTS(SELECT 1 FROM sessions s JOIN instructions i ON i.session_id=s.id
 WHERE s.thread_id=t.id AND s.permission_mode<>'plan' AND json_extract(i.item,'$.others') AND i.status='in_flight' AND (` + turnIsLive + `))`

func missionFailuresKey(missionID domain.MissionID) string {
	return "mission_failures:" + string(missionID)
}

func (s *Store) EnqueueMissionMailbox(ctx context.Context, missionID domain.MissionID, item MissionMailboxItem) (MissionMailboxItem, int, error) {
	if item.ID == "" {
		item.ID = domain.NewID("mbx")
	}
	item.MissionID = missionID
	if item.Status == "" {
		item.Status = "pending"
	}
	if item.EnqueuedAt.IsZero() {
		item.EnqueuedAt = time.Now().UTC()
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return item, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	items, err := loadMailboxTx(ctx, tx, missionID)
	if err != nil {
		return item, 0, err
	}
	if !item.Others {
		if _, err := pauseAdvance(ctx, tx, items, say.T("收到人工指令，停止原计划")); err != nil {
			return item, 0, err
		}
	}
	items = append(items, item)
	if err := saveMailboxTx(ctx, tx, missionID, items); err != nil {
		return item, 0, err
	}
	if err := tx.Commit(); err != nil {
		return item, 0, err
	}
	pending := 0
	for _, it := range items {
		if it.Status == "pending" || it.Status == "in_flight" {
			pending++
		}
	}
	return item, pending, nil
}

func (s *Store) ListMissionMailbox(ctx context.Context, missionID domain.MissionID) ([]MissionMailboxItem, error) {
	return readMailbox(ctx, s.reader, missionID)
}

// ClaimNextMissionMailboxItem atomically marks the oldest pending item as in_flight.
// Enforces single-flight: returns (nil, nil) if any item for the mission is already in_flight.
// stuck are items nobody knows when they get on with. They do not go out, and where
// others asked for one, the owner's behind it do not wait for it.
func (s *Store) ClaimNextMissionMailboxItem(ctx context.Context, missionID domain.MissionID, stuck ...string) (*MissionMailboxItem, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	items, err := loadMailboxTx(ctx, tx, missionID)
	if err != nil {
		return nil, err
	}
	theirs := false
	for _, it := range items {
		if it.InDoubt() {
			return nil, ErrMissionReview
		}
		if it.Status == "in_flight" {
			if !it.Others || !slices.Contains(stuck, it.ID) {
				return nil, nil
			}
			theirs = true
		}
	}
	idx := -1
	for i, it := range items {
		if it.Status != "pending" {
			continue
		}
		waits := slices.Contains(stuck, it.ID) || it.Others && theirs
		if waits && it.Others {
			continue
		}
		if !waits {
			idx = i
		}
		break
	}
	if idx < 0 {
		return nil, nil
	}
	now := time.Now().UTC()
	if a := items[idx].Advance; a != nil {
		a.State = "running"
		if a.TaskID != "" {
			if _, err := tx.ExecContext(ctx, "UPDATE tasks SET status='in_progress',updated_at=? WHERE id=? AND mission_id=?", nowRFC3339(), a.TaskID, missionID); err != nil {
				return nil, err
			}
		}
	}
	items[idx].Status = "in_flight"
	items[idx].StartedAt = &now
	claimed := items[idx]
	if err := saveMailboxTx(ctx, tx, missionID, items); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &claimed, nil
}

// AttachMissionMailboxSession records the dispatched SessionID (and ThreadID) on an in_flight mailbox item.
func (s *Store) AttachMissionMailboxSession(ctx context.Context, missionID domain.MissionID, itemID string, threadID domain.ThreadID, sessionID domain.SessionID) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	items, err := loadMailboxTx(ctx, tx, missionID)
	if err != nil {
		return err
	}
	for i := range items {
		if items[i].ID == itemID {
			if threadID != "" {
				items[i].ThreadID = threadID
			}
			items[i].SessionID = sessionID
			if err := saveMailboxTx(ctx, tx, missionID, items); err != nil {
				return err
			}
			return tx.Commit()
		}
	}
	return sql.ErrNoRows
}

func (s *Store) GetMissionFailureCount(ctx context.Context, missionID domain.MissionID) (int, error) {
	var raw string
	err := s.reader.QueryRowContext(ctx, `SELECT value FROM system_state WHERE key=?`, missionFailuresKey(missionID)).Scan(&raw)
	if err == sql.ErrNoRows || raw == "" {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var n int
	if err := json.Unmarshal([]byte(raw), &n); err != nil {
		return 0, err
	}
	return n, nil
}

// ResetMissionFailures clears the consecutive failure counter for a mission.
func (s *Store) ResetMissionFailures(ctx context.Context, missionID domain.MissionID) error {
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO system_state(key, value) VALUES(?, '0') ON CONFLICT(key) DO UPDATE SET value='0'`,
		missionFailuresKey(missionID),
	)
	return err
}

// RecordMissionOutcome updates the consecutive failure counter for a mission atomically.
// On success it resets to 0; on failure it increments and if count >= maxFailures, sets missions.status='paused'.
func (s *Store) RecordMissionOutcome(ctx context.Context, missionID domain.MissionID, failed bool, maxFailures int) (consecutive int, paused bool, err error) {
	if maxFailures <= 0 {
		maxFailures = 3
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	n, paused, err := recordMissionOutcomeTx(ctx, tx, missionID, failed, maxFailures)
	if err != nil {
		return 0, false, err
	}
	return n, paused, tx.Commit()
}

func recordMissionOutcomeTx(ctx context.Context, tx *sql.Tx, missionID domain.MissionID, failed bool, maxFailures int) (consecutive int, paused bool, err error) {
	if failed {
		var raw string
		scanErr := tx.QueryRowContext(ctx, `SELECT value FROM system_state WHERE key=?`, missionFailuresKey(missionID)).Scan(&raw)
		if scanErr != nil && scanErr != sql.ErrNoRows {
			return 0, false, scanErr
		}
		if raw != "" {
			_ = json.Unmarshal([]byte(raw), &consecutive)
		}
		consecutive++
	} else {
		consecutive = 0
	}
	b, _ := json.Marshal(consecutive)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO system_state(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
		missionFailuresKey(missionID), string(b),
	); err != nil {
		return 0, false, err
	}
	if failed && consecutive >= maxFailures {
		if _, err := tx.ExecContext(ctx,
			`UPDATE missions SET status='paused', updated_at=? WHERE id=?`,
			nowRFC3339(), string(missionID),
		); err != nil {
			return 0, false, err
		}
		paused = true
	}
	return consecutive, paused, nil
}

func (s *Store) CreateTask(ctx context.Context, t domain.Task) (domain.Task, error) {
	if t.ID == "" {
		t.ID = domain.TaskID(domain.NewID("tsk"))
	}
	now := time.Now().UTC()
	t.CreatedAt = now
	t.UpdatedAt = now
	if t.Status == "" {
		t.Status = domain.TaskPending
	}
	summary, _, _ := domain.BoundTaskReport(t.ReportSummary, t.TranscriptRef)
	t.ReportSummary = summary
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO tasks(id, mission_id, parent_task_id, thread_id, title, acceptance_criteria, status, owner_node_id, report_summary, transcript_ref, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(t.ID), string(t.MissionID), string(t.ParentTaskID), string(t.ThreadID), t.Title, t.AcceptanceCriteria,
		string(t.Status), string(t.OwnerNodeID), t.ReportSummary, t.TranscriptRef,
		now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
	)
	return t, err
}

func (s *Store) UpdateTaskReport(ctx context.Context, taskID domain.TaskID, status domain.TaskStatus, fullReport, transcriptRef string) error {
	bounded, _, _ := domain.BoundTaskReport(fullReport, transcriptRef)
	_, err := s.writer.ExecContext(ctx,
		`UPDATE tasks SET status=?, report_summary=?, transcript_ref=COALESCE(NULLIF(?, ''), transcript_ref), updated_at=? WHERE id=?`,
		string(status), bounded, transcriptRef, nowRFC3339(), string(taskID),
	)
	return err
}

func (s *Store) ListTasksByMission(ctx context.Context, missionID domain.MissionID) ([]domain.Task, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, mission_id, parent_task_id, thread_id, title, acceptance_criteria, status, owner_node_id, report_summary, transcript_ref, created_at, updated_at
		 FROM tasks WHERE mission_id=? ORDER BY created_at ASC`, string(missionID),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Task
	for rows.Next() {
		var t domain.Task
		var id, mid, pid, tid, st, nid, cAt, uAt string
		if err := rows.Scan(&id, &mid, &pid, &tid, &t.Title, &t.AcceptanceCriteria, &st, &nid, &t.ReportSummary, &t.TranscriptRef, &cAt, &uAt); err != nil {
			return nil, err
		}
		t.ID = domain.TaskID(id)
		t.MissionID = domain.MissionID(mid)
		t.ParentTaskID = domain.TaskID(pid)
		t.ThreadID = domain.ThreadID(tid)
		t.Status = domain.TaskStatus(st)
		t.OwnerNodeID = domain.NodeID(nid)
		t.CreatedAt = parseTime(cAt)
		t.UpdatedAt = parseTime(uAt)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) CreateApproval(ctx context.Context, a domain.Approval) (domain.Approval, error) {
	if a.ID == "" {
		a.ID = domain.ApprovalID(domain.NewID("apr"))
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	if a.ExpiresAt.IsZero() {
		// Long enough to answer in the morning what was asked at night.
		a.ExpiresAt = a.CreatedAt.Add(12 * time.Hour)
	}
	if a.Status == "" {
		a.Status = domain.ApprovalPending
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO approvals(id, session_id, thread_id, node_id, kind, payload_json, status, resolver, expires_at, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(a.ID), string(a.SessionID), string(a.ThreadID), string(a.NodeID),
		string(a.Kind), a.Payload, string(a.Status), a.Resolver,
		a.ExpiresAt.UTC().Format(time.RFC3339Nano), a.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	return a, err
}

var (
	ErrApprovalClosed  = say.Errorf("审批已经处理过了")
	ErrApprovalExpired = say.Errorf("审批已失效，没有执行；要继续就在对话里直接说")
	ErrApprovalStopped = say.Errorf("这一轮已经停止，这一步没有执行；要继续就在对话里直接说")
)

func (s *Store) ResolveApproval(ctx context.Context, id domain.ApprovalID, status domain.ApprovalStatus, resolver string) error {
	return s.ResolveApprovalAt(ctx, id, status, resolver, time.Now())
}

// ResolveApprovalAt is a single-winner decision. Only the writer that changes a
// pending row may notify the adapter. An expired decision always fails closed.
func (s *Store) ResolveApprovalAt(ctx context.Context, id domain.ApprovalID, status domain.ApprovalStatus, resolver string, now time.Time) error {
	if status != domain.ApprovalApproved && status != domain.ApprovalDenied {
		return fmt.Errorf("invalid decision %q", status)
	}
	var expiry string
	if err := s.reader.QueryRowContext(ctx, "SELECT expires_at FROM approvals WHERE id=?", id).Scan(&expiry); err != nil {
		return err
	}
	if !now.Before(parseTime(expiry)) {
		status = domain.ApprovalExpired
		resolver = "timeout"
	}
	res, err := s.writer.ExecContext(ctx,
		`UPDATE approvals SET status=?,resolver=?,resolved_at=? WHERE id=? AND status='pending' AND expires_at=?`,
		status, resolver, now.UTC().Format(time.RFC3339Nano), id, expiry)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrApprovalClosed
	}
	if status == domain.ApprovalExpired {
		return ErrApprovalExpired
	}
	return nil
}

// ExpireApproval voids a request nobody can answer any more. It reports false
// when the row has moved on from the state the caller saw.
func (s *Store) ExpireApproval(ctx context.Context, id domain.ApprovalID, seen domain.ApprovalStatus, resolver string, now time.Time) (bool, error) {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE approvals SET status='expired',resolver=?,resolved_at=? WHERE id=? AND status=?`,
		resolver, now.UTC().Format(time.RFC3339Nano), id, seen)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// MarkHeard notes that the device has confirmed an answer, whatever it did with it.
func (s *Store) MarkHeard(ctx context.Context, id domain.ApprovalID, now time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE approvals SET heard_at=? WHERE id=? AND heard_at=''`, now.UTC().Format(time.RFC3339Nano), id)
	return err
}

// DropRefusals is for a turn that is over: nobody waits to be told no any more.
func (s *Store) DropRefusals(ctx context.Context, sid domain.SessionID, now time.Time) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE approvals SET heard_at=? WHERE session_id=? AND heard_at='' AND status IN ('denied','expired')`, now.UTC().Format(time.RFC3339Nano), sid)
	return err
}

func (s *Store) ListApprovals(ctx context.Context, status string) ([]domain.Approval, error) {
	return s.approvals(ctx, `?1='' OR status=?1`, status)
}

func (s *Store) SessionApprovals(ctx context.Context, sid domain.SessionID) ([]domain.Approval, error) {
	return s.approvals(ctx, `session_id=?`, sid)
}

// OwedAnswers lists what a device has not confirmed, oldest first, of one session
// or of all if sid is empty. A turn that has finished may have acted on an
// approval whose confirmation got lost, so that one is still owed. A turn the
// owner stopped is owed nothing: the stop outranks every answer.
func (s *Store) OwedAnswers(ctx context.Context, sid domain.SessionID) ([]domain.Approval, error) {
	list, err := s.approvals(ctx, `(?1='' OR session_id=?1) AND resolved_at IS NOT NULL AND heard_at='' AND id NOT LIKE 'ask!_%' ESCAPE '!'
 AND EXISTS (SELECT 1 FROM sessions s WHERE s.id=approvals.session_id AND s.status IN ('starting','running','waiting_approval','completed'))
 AND NOT EXISTS (SELECT 1 FROM instructions i WHERE i.session_id=approvals.session_id AND i.delivery='sent' AND json_extract(i.item,'$.stop_requested_at') IS NOT NULL)`, sid)
	slices.Reverse(list)
	return list, err
}

func (s *Store) approvals(ctx context.Context, where string, arg any) ([]domain.Approval, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id, session_id, thread_id, node_id, kind, payload_json, status, resolver, expires_at, created_at, COALESCE(resolved_at, ''), heard_at<>''
		FROM approvals WHERE `+where+` ORDER BY created_at DESC`, arg)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.Approval
	for rows.Next() {
		var a domain.Approval
		var id, sid, tid, nid, kind, st, exp, cAt, rAt string
		if err := rows.Scan(&id, &sid, &tid, &nid, &kind, &a.Payload, &st, &a.Resolver, &exp, &cAt, &rAt, &a.Heard); err != nil {
			return nil, err
		}
		a.ID = domain.ApprovalID(id)
		a.SessionID = domain.SessionID(sid)
		a.ThreadID = domain.ThreadID(tid)
		a.NodeID = domain.NodeID(nid)
		a.Kind = domain.ApprovalKind(kind)
		a.Status = domain.ApprovalStatus(st)
		a.ExpiresAt = parseTime(exp)
		a.CreatedAt = parseTime(cAt)
		if rAt != "" {
			if t := parseTime(rAt); !t.IsZero() {
				a.ResolvedAt = &t
			}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) CreateTrigger(ctx context.Context, tr domain.Trigger) (domain.Trigger, error) {
	if tr.ID == "" {
		tr.ID = domain.TriggerID(domain.NewID("trg"))
	}
	if tr.NextRunAt.IsZero() {
		tr.NextRunAt = time.Now().UTC()
	}
	if tr.Mode == "" {
		tr.Mode = "new_session"
	}
	if tr.Name == "" {
		tr.Name = tr.Kind
	}
	en, pr := 0, 0
	if tr.Enabled {
		en = 1
	}
	if tr.PausedByRestore {
		pr = 1
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO triggers(id, agent_id, mission_id, name, kind, schedule_expr, event_topic, prompt, tier, target_node, mode, coalesce_key, enabled, paused_by_restore, last_error, run_count, coalesced_count, next_run_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		string(tr.ID), string(tr.AgentID), string(tr.MissionID), tr.Name, tr.Kind, tr.ScheduleExpr, tr.EventTopic, tr.Prompt, tr.Tier, tr.TargetNode, tr.Mode, tr.CoalesceKey, en, pr, tr.LastError, tr.RunCount, tr.CoalescedCount,
		tr.NextRunAt.UTC().Format(time.RFC3339Nano),
	)
	return tr, err
}

func (s *Store) GetTrigger(ctx context.Context, id domain.TriggerID) (domain.Trigger, error) {
	var tr domain.Trigger
	var tid, aid, mid, nextRun string
	var lastRun sql.NullString
	var en, pbr int
	err := s.reader.QueryRowContext(ctx,
		`SELECT id, agent_id, mission_id, name, kind, schedule_expr, event_topic, prompt, tier, target_node, mode, coalesce_key, enabled, paused_by_restore, last_error, run_count, coalesced_count, next_run_at, last_run_at
		 FROM triggers WHERE id=?`,
		string(id),
	).Scan(&tid, &aid, &mid, &tr.Name, &tr.Kind, &tr.ScheduleExpr, &tr.EventTopic, &tr.Prompt, &tr.Tier, &tr.TargetNode, &tr.Mode, &tr.CoalesceKey, &en, &pbr, &tr.LastError, &tr.RunCount, &tr.CoalescedCount, &nextRun, &lastRun)
	if err != nil {
		return tr, err
	}
	tr.ID = domain.TriggerID(tid)
	tr.AgentID = domain.AgentID(aid)
	tr.MissionID = domain.MissionID(mid)
	tr.Enabled = en != 0
	tr.PausedByRestore = pbr != 0
	tr.NextRunAt = parseTime(nextRun)
	if lastRun.Valid && lastRun.String != "" {
		t := parseTime(lastRun.String)
		tr.LastRunAt = &t
	}
	return tr, nil
}

func (s *Store) UpdateTrigger(ctx context.Context, tr domain.Trigger) error {
	en, pr := 0, 0
	if tr.Enabled {
		en = 1
	}
	if tr.PausedByRestore {
		pr = 1
	}
	if tr.Mode == "" {
		tr.Mode = "new_session"
	}
	_, err := s.writer.ExecContext(ctx,
		`UPDATE triggers SET name=?, kind=?, schedule_expr=?, event_topic=?, prompt=?, tier=?, target_node=?, mode=?, coalesce_key=?, enabled=?, paused_by_restore=?, next_run_at=? WHERE id=?`,
		tr.Name, tr.Kind, tr.ScheduleExpr, tr.EventTopic, tr.Prompt, tr.Tier, tr.TargetNode, tr.Mode, tr.CoalesceKey, en, pr,
		tr.NextRunAt.UTC().Format(time.RFC3339Nano), string(tr.ID),
	)
	return err
}

func (s *Store) DeleteTrigger(ctx context.Context, id domain.TriggerID) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM triggers WHERE id=?`, string(id))
	return err
}

func (s *Store) RecordTriggerExecution(ctx context.Context, id domain.TriggerID, nextRunAt time.Time, lastErr string, incRun, incCoalesced int) error {
	if incRun > 0 {
		_, err := s.writer.ExecContext(ctx,
			`UPDATE triggers SET run_count=run_count+?, coalesced_count=coalesced_count+?, last_error=?, last_run_at=?, next_run_at=? WHERE id=?`,
			incRun, incCoalesced, lastErr, nowRFC3339(), nextRunAt.UTC().Format(time.RFC3339Nano), string(id),
		)
		return err
	}
	_, err := s.writer.ExecContext(ctx,
		`UPDATE triggers SET coalesced_count=coalesced_count+?, last_error=?, next_run_at=? WHERE id=?`,
		incCoalesced, lastErr, nextRunAt.UTC().Format(time.RFC3339Nano), string(id),
	)
	return err
}

var ErrOutboxTaken = errors.New("outbox key already has a row")

// CreateOutbox returns ErrOutboxTaken when the key was used before, so of two
// callers with the same key only one goes on.
func (s *Store) CreateOutbox(ctx context.Context, o domain.OutboxEntry) (domain.OutboxEntry, error) {
	if o.ID == "" {
		o.ID = domain.OutboxID(domain.NewID("obx"))
	}
	now := time.Now().UTC()
	if o.CreatedAt.IsZero() {
		o.CreatedAt = now
	}
	if o.UpdatedAt.IsZero() {
		o.UpdatedAt = now
	}
	if o.Status == "" {
		o.Status = "pending"
	}
	res, err := s.writer.ExecContext(ctx,
		`INSERT INTO outbox(id, channel, chat_id, thread_id, idempotency_key, payload_json, status, retry_count, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(idempotency_key) DO NOTHING`,
		string(o.ID), o.Channel, string(o.ChatID), string(o.ThreadID), o.IdempotencyKey, o.PayloadJSON,
		o.Status, o.RetryCount, o.CreatedAt.UTC().Format(time.RFC3339Nano), o.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return o, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return o, ErrOutboxTaken
	}
	return o, nil
}

// LinkOutbox ties the row that answers a message to the conversation it started.
func (s *Store) LinkOutbox(ctx context.Context, id domain.OutboxID, chat domain.ChatID, thread domain.ThreadID) error {
	_, err := s.writer.ExecContext(ctx, `UPDATE outbox SET chat_id=?, thread_id=? WHERE id=?`, string(chat), string(thread), string(id))
	return err
}

// UpdateOutboxStatus updates status and retry_count ONLY when the row is currently 'pending'.
// This strictly guards against sending or overwriting 'needs_review' rows after restore.
func (s *Store) UpdateOutboxStatus(ctx context.Context, id domain.OutboxID, status string, retryCount int) (bool, error) {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE outbox SET status=?, retry_count=?, updated_at=? WHERE id=? AND status='pending'`,
		status, retryCount, nowRFC3339(), string(id),
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// UpdateOutboxPayload updates payload_json ONLY when the row is currently 'pending'.
// Used to populate assistant reply text without touching 'needs_review' or already-'sent' rows.
func (s *Store) UpdateOutboxPayload(ctx context.Context, id domain.OutboxID, payloadJSON string) (bool, error) {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE outbox SET payload_json=?, updated_at=? WHERE id=? AND status='pending'`,
		payloadJSON, nowRFC3339(), string(id),
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// PatchOutbox changes only the parts of payload_json that patch names, so what
// others wrote into a pending row meanwhile stays.
func (s *Store) PatchOutbox(ctx context.Context, id domain.OutboxID, patch any) (bool, error) {
	raw, err := json.Marshal(patch)
	if err != nil {
		return false, err
	}
	res, err := s.writer.ExecContext(ctx, `UPDATE outbox SET payload_json=json_patch(payload_json,?), updated_at=? WHERE id=? AND status='pending'`, string(raw), nowRFC3339(), string(id))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) RecordUsage(ctx context.Context, u domain.UsageEvent) error {
	if u.ID == "" {
		u.ID = domain.NewID("usg")
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	pr := 0
	if u.PrefixReused {
		pr = 1
	}
	_, err := s.writer.ExecContext(ctx,
		`INSERT INTO usage_events(id, session_id, thread_id, mission_id, node_id, harness, model, input_tokens, cached_input_tokens, cache_write_tokens, output_tokens, cost_usd, prefix_reused, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, string(u.SessionID), string(u.ThreadID), string(u.MissionID), string(u.NodeID),
		string(u.Harness), u.Model, u.InputTokens, u.CachedInputTokens, u.CacheWriteTokens, u.OutputTokens, u.CostUSD, pr,
		u.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

type TelemetrySummary struct {
	EventCount        int64   `json:"event_count"`
	InputTokens       int64   `json:"input_tokens"`
	CachedInputTokens int64   `json:"cached_input_tokens"`
	CacheWriteTokens  int64   `json:"cache_write_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	TotalCostUSD      float64 `json:"total_cost_usd"`
	PrefixReusedCount int64   `json:"prefix_reused_count"`
	PrefixReuseRate   float64 `json:"prefix_reuse_rate"`
}

func (s *Store) GetTelemetrySummary(ctx context.Context) (TelemetrySummary, error) {
	var sum TelemetrySummary
	err := s.reader.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(`+inclusiveInputSQL+`),0), COALESCE(SUM(cached_input_tokens),0),
		        COALESCE(SUM(cache_write_tokens),0), COALESCE(SUM(output_tokens),0),
		        COALESCE(SUM(cost_usd),0), COALESCE(SUM(prefix_reused),0)
		 FROM usage_events`,
	).Scan(&sum.EventCount, &sum.InputTokens, &sum.CachedInputTokens, &sum.CacheWriteTokens, &sum.OutputTokens, &sum.TotalCostUSD, &sum.PrefixReusedCount)
	if err != nil {
		return sum, err
	}
	if sum.EventCount > 0 {
		sum.PrefixReuseRate = float64(sum.PrefixReusedCount) / float64(sum.EventCount)
	}
	return sum, nil
}

func (s *Store) GetHarnessUsageSummary(ctx context.Context) ([]domain.HarnessUsage, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT harness, COUNT(*), COALESCE(SUM(`+inclusiveInputSQL+`),0), COALESCE(SUM(cached_input_tokens),0),
		        COALESCE(SUM(output_tokens),0), COALESCE(SUM(cost_usd),0)
		 FROM usage_events GROUP BY harness ORDER BY harness ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]domain.HarnessUsage, 0)
	for rows.Next() {
		var u domain.HarnessUsage
		var hk string
		if err := rows.Scan(&hk, &u.Runs, &u.InputTokens, &u.CachedTokens, &u.OutputTokens, &u.CostUSD); err != nil {
			return nil, err
		}
		u.Harness = domain.HarnessKind(hk)
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) ListOutbox(ctx context.Context, status string) ([]domain.OutboxEntry, error) {
	q := `SELECT id, channel, chat_id, thread_id, idempotency_key, payload_json, status, retry_count, created_at, updated_at FROM outbox`
	var args []any
	if status != "" {
		q += ` WHERE status=?`
		args = append(args, status)
	}
	q += ` ORDER BY created_at ASC`
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []domain.OutboxEntry
	for rows.Next() {
		var o domain.OutboxEntry
		var id, cid, tid, cAt, uAt string
		if err := rows.Scan(&id, &o.Channel, &cid, &tid, &o.IdempotencyKey, &o.PayloadJSON, &o.Status, &o.RetryCount, &cAt, &uAt); err != nil {
			return nil, err
		}
		o.ID = domain.OutboxID(id)
		o.ChatID = domain.ChatID(cid)
		o.ThreadID = domain.ThreadID(tid)
		o.CreatedAt = parseTime(cAt)
		o.UpdatedAt = parseTime(uAt)
		out = append(out, o)
	}
	return out, rows.Err()
}

func (s *Store) ListTriggers(ctx context.Context) ([]domain.Trigger, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT id, agent_id, mission_id, name, kind, schedule_expr, event_topic, prompt, tier, target_node, mode, coalesce_key, enabled, paused_by_restore, last_error, run_count, coalesced_count, next_run_at, last_run_at FROM triggers ORDER BY id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]domain.Trigger, 0)
	for rows.Next() {
		var tr domain.Trigger
		var id, aid, mid, nextRun string
		var lastRun sql.NullString
		var en, pbr int
		if err := rows.Scan(&id, &aid, &mid, &tr.Name, &tr.Kind, &tr.ScheduleExpr, &tr.EventTopic, &tr.Prompt, &tr.Tier, &tr.TargetNode, &tr.Mode, &tr.CoalesceKey, &en, &pbr, &tr.LastError, &tr.RunCount, &tr.CoalescedCount, &nextRun, &lastRun); err != nil {
			return nil, err
		}
		tr.ID = domain.TriggerID(id)
		tr.AgentID = domain.AgentID(aid)
		tr.MissionID = domain.MissionID(mid)
		tr.Enabled = en != 0
		tr.PausedByRestore = pbr != 0
		tr.NextRunAt = parseTime(nextRun)
		if lastRun.Valid && lastRun.String != "" {
			t := parseTime(lastRun.String)
			tr.LastRunAt = &t
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}
