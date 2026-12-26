package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"io"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// MissionAdvance belongs to exactly one mailbox entry. Only a local owner
// starts a chain. Replies carry decisions, never dispatch settings.
type MissionAdvance struct {
	Run       string        `json:"run"`
	Revision  int           `json:"revision"`
	Phase     string        `json:"phase"`
	Remaining int           `json:"remaining"`
	State     string        `json:"state"`
	Note      string        `json:"note,omitempty"`
	TaskID    domain.TaskID `json:"task_id,omitempty"`
	Check     string        `json:"check,omitempty"`
	Summary   string        `json:"summary,omitempty"`
	Evidence  string        `json:"evidence,omitempty"`
	Failures  int           `json:"failures,omitempty"`
}

func (s *Store) StartAdvance(ctx context.Context, mid domain.MissionID, first MissionMailboxItem) (MissionMailboxItem, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return first, err
	}
	defer func() { _ = tx.Rollback() }()
	items, err := loadMailboxTx(ctx, tx, mid)
	if err != nil {
		return first, err
	}
	for _, old := range items {
		if old.RequestID == first.RequestID {
			if old.Advance == nil || old.RequestHash != first.RequestHash {
				return first, say.Errorf("请求编号已用于另一项操作")
			}
			return old, nil
		}
		switch {
		case old.Others: // it waits for that one, no more
		case old.Status == "needs_review":
			return first, ErrMissionReview
		case old.Status == "pending", old.Status == "in_flight":
			return first, say.Errorf("已有工作，请等待当前执行结束或暂停后再继续")
		}
	}
	var revision int
	var status domain.MissionStatus
	if err := tx.QueryRowContext(ctx, "SELECT current_revision_no,status FROM missions WHERE id=?", mid).Scan(&revision, &status); err != nil {
		return first, err
	}
	if first.Advance == nil || first.Advance.Phase != "review" || first.Advance.Revision != revision || status != domain.MissionActive {
		return first, say.Errorf("请核对目标版本和事项状态")
	}
	first.ID = domain.NewID("mbx")
	first.MissionID = mid
	first.Status = "pending"
	first.EnqueuedAt = time.Now().UTC()
	first.Advance.Run = first.ID
	if err := saveMailboxTx(ctx, tx, mid, append(items, first)); err != nil {
		return first, err
	}
	return first, tx.Commit()
}

func blockAdvanceTask(ctx context.Context, tx *sql.Tx, it MissionMailboxItem, reason string) error {
	if it.Advance == nil || it.Advance.TaskID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, "UPDATE tasks SET status='blocked',report_summary=?,updated_at=? WHERE id=? AND mission_id=?", reason, nowRFC3339(), it.Advance.TaskID, it.MissionID)
	return err
}

// Pausing is cooperative. Never pretend that an issued operation was undone.
func pauseAdvance(ctx context.Context, tx *sql.Tx, items []MissionMailboxItem, reason string) (bool, error) {
	changed := false
	for i := range items {
		it := &items[i]
		a := it.Advance
		if a == nil || (it.Status != "pending" && it.Status != "in_flight" && it.Status != "needs_review") {
			continue
		}
		a.State = "paused"
		a.Summary = reason
		changed = true
		if it.Status == "pending" {
			now := time.Now().UTC()
			it.Status = "cancelled"
			it.ProcessedAt = &now
			if err := blockAdvanceTask(ctx, tx, *it, reason); err != nil {
				return false, err
			}
		}
	}
	return changed, nil
}

func (s *Store) PauseAdvance(ctx context.Context, mid domain.MissionID) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := stopChainTx(ctx, tx, mid, say.T("本人已暂停，不再派发下一步")); err != nil {
		return err
	}
	return tx.Commit()
}

func stopChainTx(ctx context.Context, tx *sql.Tx, mid domain.MissionID, reason string) error {
	items, err := loadMailboxTx(ctx, tx, mid)
	if err != nil {
		return err
	}
	changed, err := pauseAdvance(ctx, tx, items, reason)
	if err != nil || !changed {
		return err
	}
	return saveMailboxTx(ctx, tx, mid, items)
}

type decision struct {
	Action   string `json:"action"`
	Summary  string `json:"summary"`
	Task     string `json:"task"`
	Check    string `json:"check"`
	Evidence string `json:"evidence"`
}

func readDecision(ctx context.Context, tx *sql.Tx, it MissionMailboxItem) (decision, error) {
	var d decision
	if it.ReplyID == "" || it.SessionID == "" || it.CommandID != it.ID {
		return d, nil
	}
	var text string
	err := tx.QueryRowContext(ctx, `SELECT content FROM messages WHERE id=? AND thread_id=? AND session_id=? AND sender_type='assistant' AND recalled=0 AND truncated=0`, it.ReplyID, it.ThreadID, it.SessionID).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	// The decision is an answer of its own, the last one. What looks like one within
	// other words may be quoted.
	text = strings.TrimSpace(text)
	if n := it.LastAnswer; n > 0 && n < len(text) {
		text = text[len(text)-n:]
	}
	if len(text) > 8192 {
		return d, nil
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF {
		return decision{}, nil
	}
	for _, p := range []*string{&d.Summary, &d.Task, &d.Check, &d.Evidence} {
		*p = strings.TrimSpace(*p)
		if len(*p) > 3000 || RedactAndBoundPreview(*p, 3000) != *p {
			return decision{}, nil
		}
	}
	return d, nil
}

// A turn, its task report and the *one* possible successor commit together.
// Protocol failure is a stop, not permission to guess or retry work.
func settleAdvance(ctx context.Context, tx *sql.Tx, items []MissionMailboxItem, idx int, uncertain bool) ([]MissionMailboxItem, error) {
	it := &items[idx]
	a := it.Advance
	d, err := readDecision(ctx, tx, *it)
	if err != nil {
		return nil, err
	}
	// A turn that asked him has stopped for that, whatever else it says.
	var asked string
	var open bool
	err = tx.QueryRowContext(ctx, `SELECT question,state='open' FROM owner_choices WHERE turn=? ORDER BY created_at DESC LIMIT 1`, it.ID).Scan(&asked, &open)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if open || asked != "" && d.Action == "" {
		d = decision{Action: "ask", Summary: asked}
	}
	var rev int
	var status domain.MissionStatus
	if err := tx.QueryRowContext(ctx, "SELECT current_revision_no,status FROM missions WHERE id=?", it.MissionID).Scan(&rev, &status); err != nil {
		return nil, err
	}
	stopped := a.State == "paused" || it.StopAt != nil || rev != a.Revision || status != domain.MissionActive || uncertain ||
		slices.ContainsFunc(items[idx+1:], func(next MissionMailboxItem) bool { return !next.Others })
	if it.Status == "failed" {
		d = decision{}
	}
	next := MissionAdvance{Run: a.Run, Revision: a.Revision, Note: a.Note, Remaining: a.Remaining, Failures: a.Failures, State: "queued", Phase: "review"}
	job := MissionMailboxItem{ID: domain.NewID("mbx"), MissionID: it.MissionID, NodeName: it.NodeName, CWD: it.CWD, Harness: it.Harness, Permission: it.Permission, Proved: it.Proved,
		Status: "pending", AuthorID: "coordinator", EnqueuedAt: time.Now().UTC(), Instruction: say.T("核对执行证据并决定下一步"), Advance: &next}
	priorSummary := a.Summary
	a.Summary = d.Summary
	a.State = "blocked"
	if a.Phase == "work" {
		state := domain.TaskBlocked
		if d.Summary != "" && d.Evidence != "" {
			switch d.Action {
			case "passed":
				state = domain.TaskDone
				next.Failures = 0
			case "failed":
				state = domain.TaskFailed
				next.Failures++
			}
		}
		a.Evidence = d.Evidence
		if state == domain.TaskBlocked && (d.Action != "ask" || a.Summary == "") {
			a.Summary = say.T("执行结果缺失或格式不符，请核对原对话")
		}
		if it.Status == "failed" {
			state = domain.TaskFailed
			a.Summary = say.T("执行中断，请核对结果后再继续")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE tasks SET status=?,thread_id=?,owner_node_id=?,report_summary=?,transcript_ref=?,updated_at=? WHERE id=? AND mission_id=?`, state, it.ThreadID, it.NodeID, strings.TrimSpace(a.Summary+"\n"+a.Evidence), it.ReplyID, nowRFC3339(), a.TaskID, it.MissionID); err != nil {
			return nil, err
		}
		if !stopped && (state == domain.TaskBlocked || it.Status == "failed") {
			return items, nil
		}
		if !stopped && next.Failures >= 3 {
			a.State = "paused"
			a.Summary += say.T("（连续三次未通过，已暂停）")
			return items, nil
		}
	}
	if stopped {
		a.State = "paused"
		a.Summary = strings.TrimSpace(say.T("%s %s 已停止自动推进，请核对当前目标和结果。", priorSummary, a.Summary))
		return items, nil
	}
	if a.Phase == "review" {
		if it.Status == "failed" {
			a.Summary = say.T("协调回合中断，请核对执行错误")
			return items, nil
		}
		switch d.Action {
		case "ask":
			if d.Summary != "" {
				return items, nil
			}
		case "ready":
			before := idx - 1
			for before >= 0 && items[before].Others {
				before--
			}
			if d.Summary != "" && before >= 0 {
				prev := items[before].Advance
				if prev != nil && prev.Run == a.Run && prev.Phase == "work" && prev.State == "passed" && prev.Evidence != "" {
					a.State = "ready"
					a.Evidence = prev.Evidence
					return items, nil
				}
			}
		case "work":
			if d.Task != "" && d.Check != "" {
				if a.Remaining <= 0 {
					a.State = "paused"
					a.Summary = say.T("已到本次工作步数上限。建议下一步：%s", d.Task)
					return items, nil
				}
				next.Phase = "work"
				next.Remaining--
				next.Check = d.Check
				next.TaskID = domain.TaskID(domain.NewID("tsk"))
				now := nowRFC3339()
				if _, err := tx.ExecContext(ctx, `INSERT INTO tasks(id,mission_id,title,acceptance_criteria,status,created_at,updated_at) VALUES(?,?,?,?,'pending',?,?)`, next.TaskID, it.MissionID, d.Task, d.Check, now, now); err != nil {
					return nil, err
				}
				job.Instruction = d.Task
				a.State = "planned"
				return append(items, job), nil
			}
		}
		a.Summary = say.T("没有得到有效的下一步或可验收的工作证据，请核对原对话")
		return items, nil
	}
	a.State = d.Action
	return append(items, job), nil
}
