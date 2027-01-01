package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// ProjectPolicy says how a project is checked and what follows. The work of a model is
// judged by the check in here, so only the owner's own page writes it.
type ProjectPolicy struct {
	NodeID     domain.NodeID `json:"node_id"`
	Repository string        `json:"repository"`
	Check      string        `json:"check"`
	CIProbe    string        `json:"ci_probe,omitempty"`
	Branch     string        `json:"branch,omitempty"`
	Finish     string        `json:"finish"`
	Default    bool          `json:"default,omitempty"`
}
type HostedProject struct {
	ID   string
	Name string
	ProjectPolicy
}

func (s *Store) SetProjectPolicy(ctx context.Context, id string, p *ProjectPolicy) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var folders string
	if err = tx.QueryRowContext(ctx, "SELECT folders_json FROM projects WHERE id=?", id).Scan(&folders); err != nil {
		return err
	}
	value := ""
	if p != nil {
		if !filepath.IsAbs(p.Repository) || filepath.Clean(p.Repository) != p.Repository || p.NodeID == "" || !protocol.ValidCheck(p.Check) || (p.Finish != "verify" && p.Finish != "commit" && p.Finish != "staging") {
			return say.Errorf("项目工作位置或收尾策略无效")
		}
		var entries []ProjectFolder
		if err = json.Unmarshal([]byte(folders), &entries); err != nil {
			return err
		}
		allowed := false
		for _, f := range entries {
			if f.NodeID == p.NodeID && f.Path == p.Repository && f.VCS == "git" && (f.GitRoot == "" || f.GitRoot == f.Path) {
				allowed = true
			}
		}
		if !allowed {
			return say.Errorf("请先登记该设备上的 Git 仓库根目录")
		}
		if p.Finish == "staging" && p.Check != "regression" {
			return say.Errorf("切换演练站需要完整回归和已验证构建")
		}
		if p.CIProbe != "" && p.CIProbe != "ci" && (p.CIProbe != "regression" || p.Check != "regression") {
			return say.Errorf("请选择登记的 CI 或本机完整回归作为检查来源")
		}
		if p.Finish != "verify" && (p.Branch == "" || strings.HasPrefix(p.Branch, "-") || strings.ContainsAny(p.Branch, " :\n\r\t") || strings.Contains(p.Branch, "..")) {
			return say.Errorf("收尾需要指定目标分支")
		}
		if p.Default {
			var other int
			if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE id<>? AND policy_json<>'' AND json_extract(policy_json,'$.default')=1`, id).Scan(&other); err != nil {
				return err
			}
			if other != 0 {
				return say.Errorf("已有默认托管项目，请先取消原默认项")
			}
		}
		b, _ := json.Marshal(p)
		value = string(b)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE projects SET policy_json=? WHERE id=?", value, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) HostedProjects(ctx context.Context) ([]HostedProject, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id,name,folders_json,policy_json FROM projects WHERE policy_json<>'' ORDER BY name,id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var list []HostedProject
	for rows.Next() {
		var p HostedProject
		var folders, policy string
		if err = rows.Scan(&p.ID, &p.Name, &folders, &policy); err != nil {
			return nil, err
		}
		var f []ProjectFolder
		if err = json.Unmarshal([]byte(policy), &p.ProjectPolicy); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(folders), &f); err != nil {
			return nil, err
		}
		for _, d := range f {
			if d.Path == p.Repository && d.NodeID == p.NodeID && d.VCS == "git" {
				list = append(list, p)
				break
			}
		}
	}
	return list, rows.Err()
}

// Match the deepest enclosing registered repository. Never choose an
// arbitrary project when two have the same claim or a node was specified.
func MatchProject(list []HostedProject, node domain.NodeID, paths []string) (HostedProject, bool) {
	var pick HostedProject
	depth := -1
	ambiguous := false
	for _, p := range list {
		if node != "" && node != p.NodeID {
			continue
		}
		score := -1
		if len(paths) == 0 && p.Default {
			score = 0
		}
		for _, dir := range paths {
			if !filepath.IsAbs(dir) {
				continue
			}
			if rel, e := filepath.Rel(p.Repository, dir); e == nil && filepath.IsLocal(rel) {
				score = len(p.Repository)
			}
		}
		if score < 0 {
			continue
		}
		if score > depth {
			pick, depth, ambiguous = p, score, false
		} else if score == depth && pick.ID != p.ID {
			ambiguous = true
		}
	}
	if ambiguous || depth < 0 {
		return HostedProject{}, false
	}
	return pick, true
}

// MissionControl is a projection on the existing mission_workspace. It has
// no lifecycle apart from the mission. The revision guards against stale
// callbacks and the generation guards against double answers.
type MissionControl struct {
	Command     string               `json:"command,omitempty"`
	Job         *protocol.ProjectJob `json:"job,omitempty"`
	Generation  string               `json:"generation"`
	Revision    int                  `json:"revision"`
	Phase       string               `json:"phase"`
	Thread      domain.ThreadID      `json:"thread_id,omitempty"`
	Node        domain.NodeID        `json:"node_id,omitempty"`
	CWD         string               `json:"cwd,omitempty"`
	Harness     domain.HarnessKind   `json:"harness,omitempty"`
	Detail      string               `json:"detail,omitempty"`
	Since       time.Time            `json:"since"`
	AskAt       time.Time            `json:"ask_at"`
	Asked       bool                 `json:"asked,omitempty"`
	WaitID      domain.TriggerID     `json:"wait_id,omitempty"`
	PutOff      bool                 `json:"put_off,omitempty"`  // only there because the owner had something put off in a conversation
	Dropped     bool                 `json:"dropped,omitempty"`  // that broke off once its time had come, and he does not want it any more
	Reminder    bool                 `json:"reminder,omitempty"` // that something being to tell him so once the time is up
	Attempt     int                  `json:"attempt,omitempty"`
	Rechecks    int                  `json:"rechecks,omitempty"`
	Evidence    []CheckResult        `json:"evidence,omitempty"`
	Reached     *Reached             `json:"reached,omitempty"`
	Uncommitted *Uncommitted         `json:"uncommitted,omitempty"`
	Unseen      []domain.SessionID   `json:"unseen,omitempty"` // whose turns may have left files that nobody looked at, to ask the device
	Blind       *Blind               `json:"blind,omitempty"`  // it was asked and cannot tell
	Gone        *Fate                `json:"gone,omitempty"`   // what became of its files, for a small thing that is closed in the next round
	Apart       bool                 `json:"apart,omitempty"`  // made in a conversation that goes on with another goal
	Word        domain.MessageID     `json:"word,omitempty"`   // the owner's sentence that closed it, or will when its turn is over
	Told        domain.MessageID     `json:"told,omitempty"`   // his sentence that was answered with what is left over

	Permission domain.PermissionMode `json:"permission,omitempty"` // of the turn in which the owner set the goal

	HalfDone // of what was put off, once its time has come
}

// LeftHalf tells whether what was put off has begun and is not done.
func (c MissionControl) LeftHalf() bool { return c.PutOff && len(c.Half) > 0 }

// Reached is how far a goal had got by its checks before what goes on now. Only
// another change undoes it, not what is said or looked at in between.
type Reached struct {
	Generation string               `json:"generation"` // of the state that waited for the owner's word
	Detail     string               `json:"detail"`
	Job        *protocol.ProjectJob `json:"job"`
	Evidence   []CheckResult        `json:"evidence"`
}
type CheckResult struct {
	Missing    bool      `json:"missing,omitempty"` // projected only, never counts as a receipt
	Commit     string    `json:"commit,omitempty"`
	BinaryHash string    `json:"binary_hash,omitempty"`
	Step       string    `json:"step"`
	Passed     bool      `json:"passed"`
	Detail     string    `json:"detail"`
	Exam       []string  `json:"exam,omitempty"` // see protocol.ProjectResult
	At         time.Time `json:"at"`
}

func (s *Store) Control(ctx context.Context, mid domain.MissionID) (MissionControl, error) {
	var raw string
	err := s.reader.QueryRowContext(ctx, "SELECT control_json FROM mission_workspace WHERE mission_id=?", mid).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return MissionControl{}, err
	}
	return ParseControl(raw)
}

func (s *Store) Controls(ctx context.Context) (map[domain.MissionID]MissionControl, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT w.mission_id,w.control_json FROM mission_workspace w
 JOIN missions m ON m.id=w.mission_id WHERE w.control_json<>'' AND m.status NOT IN ('completed','archived')`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	all := map[domain.MissionID]MissionControl{}
	for rows.Next() {
		var id domain.MissionID
		var raw string
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if all[id], err = ParseControl(raw); err != nil {
			return nil, err
		}
	}
	return all, rows.Err()
}

// AllowMore raises the tier that a goal is kept with, its steps under way, what is put
// off in this conversation and not due yet, and what he scheduled in it, where that is
// one of less.
func (s *Store) AllowMore(ctx context.Context, mid domain.MissionID, tid domain.ThreadID, tier domain.PermissionMode, less []domain.PermissionMode) error {
	raw, err := json.Marshal(less)
	if err != nil {
		return err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		`UPDATE mission_workspace SET control_json=json_set(control_json,'$.permission',?1) WHERE mission_id=?2 AND control_json<>''
			AND coalesce(json_extract(control_json,'$.permission'),'') IN (SELECT value FROM json_each(?3))`,
		`UPDATE mission_workspace SET control_json=json_set(control_json,'$.uncommitted.permission',?1) WHERE mission_id=?2 AND control_json<>''
			AND json_extract(control_json,'$.uncommitted.permission') IN (SELECT value FROM json_each(?3))`,
		`UPDATE instructions SET item=json_set(item,'$.permission',?1) WHERE mission_id=?2 AND source='mission' AND status IN ('pending','in_flight')
			AND (json_extract(item,'$.author_id')='coordinator' OR json_extract(item,'$.advance') IS NOT NULL)
			AND coalesce(json_extract(item,'$.permission'),'') IN (SELECT value FROM json_each(?3))`,
		`UPDATE triggers SET schedule_expr=json_set(schedule_expr,'$.permission',?1) WHERE mission_id=?2 AND kind='condition' AND enabled=1
			AND coalesce(json_extract(schedule_expr,'$.thread_id'),?4)=?4
			AND coalesce(json_extract(schedule_expr,'$.permission'),'') IN (SELECT value FROM json_each(?3))`,
		`UPDATE triggers SET state_json=json_set(state_json,'$.permission',?1) WHERE json_extract(nullif(state_json,''),'$.permission') IN (SELECT value FROM json_each(?3))
			AND asked_in IN (SELECT id FROM messages WHERE thread_id=?4)`,
	} {
		if _, err = tx.ExecContext(ctx, q, tier, mid, string(raw), tid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LeftBy names the other thing whose files lie in a checkout, also if it was
// closed.
func (s *Store) LeftBy(ctx context.Context, than domain.MissionID, node domain.NodeID, repo string, files []string) string {
	rows, err := s.reader.QueryContext(ctx, `SELECT m.title,w.control_json FROM mission_workspace w JOIN missions m ON m.id=w.mission_id
		WHERE m.id<>? AND json_extract(nullif(w.control_json,''),'$.uncommitted.node_id')=? AND json_extract(w.control_json,'$.uncommitted.change.repository')=? ORDER BY m.updated_at DESC`, than, node, repo)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var title, raw string
		if rows.Scan(&title, &raw) != nil {
			return ""
		}
		if c, err := ParseControl(raw); err == nil && c.Uncommitted != nil && len(within(files, c.Uncommitted.Files)) > 0 {
			return title
		}
	}
	return ""
}

var ErrStaleControl = say.Errorf("事项已有新进展，请刷新后再操作")
var ErrNothingWaits = say.Errorf("等待的条件已经满足，没有还在等的事")

// A control update may add a wait, finish a wait and enqueue exactly one
// successor, or simply extend the owner's deadline. All share one commit.
type ControlChange struct {
	Override   bool // the owner has spoken, so what Alex had lined up by itself is off
	Complete   bool
	Close      domain.MissionStatus // the same without proof: what it was made for is gone from the checkout
	Unlink     bool                 // and its conversation is on its own again
	State      MissionControl
	Wait       *domain.Trigger
	FinishWait domain.TriggerID
	Enqueue    *MissionMailboxItem
	Tell       string            // said in the conversation it works in
	Also       []domain.ThreadID // and in these
	Aside      bool              // only there, for the timeline has it from what did it
	Withdraw   bool              // takes back a wake that has not gone out
	Now        time.Time
}

// ResultSender marks what came of a change once it was checked.
const ResultSender = "hub-result"

// Listeners are the conversations that hear of a change.
func (op ControlChange) Listeners() []domain.ThreadID {
	all := []domain.ThreadID{}
	if op.Tell != "" {
		for _, tid := range append([]domain.ThreadID{op.State.Thread}, op.Also...) {
			if tid != "" && !slices.Contains(all, tid) {
				all = append(all, tid)
			}
		}
	}
	return all
}

// IntervenedWaits distinguishes an owner's replacement command from an
// automatic wake. Before wait_id was introduced the two timestamps were
// written from the same instant, sometimes in different time zones.
func (s *Store) IntervenedWaits(ctx context.Context, among ...domain.TriggerID) (map[domain.TriggerID]bool, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT t.id, t.last_run_at,
		coalesce(json_extract(i.item,'$.wait_id'),''), json_extract(i.item,'$.enqueued_at')
		FROM triggers t JOIN instructions i ON i.mission_id=t.mission_id
		WHERE t.kind='condition' AND t.enabled=0 AND t.last_run_at IS NOT NULL
		AND i.source='mission' AND json_extract(i.item,'$.control_revision')>0
		AND json_extract(i.item,'$.author_id')='owner'
		AND (json_extract(i.item,'$.wait_id')=t.id OR json_extract(i.item,'$.wait_id') IS NULL)
		AND t.id IN (SELECT value FROM json_each(?))`, jsonList(among))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make(map[domain.TriggerID]bool)
	for rows.Next() {
		var id domain.TriggerID
		var last, ref, queued string
		if err := rows.Scan(&id, &last, &ref, &queued); err != nil {
			return nil, err
		}
		if at := parseTime(queued); ref != "" || !at.IsZero() && at.Equal(parseTime(last)) {
			result[id] = true
		}
	}
	return result, rows.Err()
}

func (s *Store) ChangeControl(ctx context.Context, mid domain.MissionID, op ControlChange) (MissionControl, error) {
	c := op.State
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return c, err
	}
	defer func() { _ = tx.Rollback() }()
	var generation, status string
	var rev int
	if err = tx.QueryRowContext(ctx, `SELECT m.current_revision_no,m.status,coalesce(json_extract(nullif(w.control_json,''),'$.generation'),'')
 FROM missions m LEFT JOIN mission_workspace w ON w.mission_id=m.id WHERE m.id=?`, mid).Scan(&rev, &status, &generation); err != nil {
		return c, err
	}
	if status == string(domain.MissionArchived) || status == string(domain.MissionCompleted) || rev != c.Revision || generation != c.Generation {
		return c, ErrStaleControl
	}
	now := op.Now.UTC().Format(time.RFC3339Nano)
	if w := op.Wait; w != nil {
		if w.ID == "" || w.MissionID != mid || w.Kind != "condition" || w.Prompt == "" {
			return c, say.Errorf("等待条件不完整")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO triggers(id,agent_id,mission_id,name,kind,schedule_expr,prompt,target_node,enabled,next_run_at,last_error)
  VALUES(?,?,?,?,'condition',?,?,?,1,?,?)`, w.ID, w.AgentID, mid, w.Name, w.ScheduleExpr, w.Prompt, w.TargetNode, w.NextRunAt.UTC().Format(time.RFC3339Nano), w.LastError)
		if err != nil {
			return c, err
		}
		c.WaitID = w.ID
	}
	if op.FinishWait != "" {
		automatic := op.Enqueue != nil && !op.Override && op.Enqueue.AuthorID == "condition"
		res, e := tx.ExecContext(ctx, `UPDATE triggers SET enabled=0,last_run_at=?,run_count=run_count+?,last_error='' WHERE id=? AND mission_id=? AND kind='condition' AND enabled=1 AND paused_by_restore=0`, now, automatic, op.FinishWait, mid)
		if e != nil {
			return c, e
		}
		if count, _ := res.RowsAffected(); count != 1 {
			return c, ErrStaleControl
		}
		if op.Wait == nil {
			c.WaitID = ""
		}
	}
	if op.Withdraw {
		if err = stopPendingControl(ctx, tx, mid, say.T("本人取消了等待")); err != nil {
			return c, err
		}
		var n int
		if err = tx.QueryRowContext(ctx, `SELECT changes()`).Scan(&n); err != nil || n == 0 {
			return c, cmp.Or(err, ErrNothingWaits)
		}
	}
	var enqueued MissionMailboxItem
	if op.Override {
		if err = stopPendingControl(ctx, tx, mid, say.T("本人已给出新指令")); err != nil {
			return c, err
		}
	}
	if item := op.Enqueue; item != nil {
		items, e := loadMailboxTx(ctx, tx, mid)
		if e != nil {
			return c, e
		}
		for _, it := range items {
			if it.InDoubt() {
				return c, ErrMissionReview
			}
		}
		if _, e = pauseAdvance(ctx, tx, items, say.T("收到新的执行指令")); e != nil {
			return c, e
		}
		next := *item
		if next.ResultID != "" {
			if e = prepareRepair(ctx, tx, mid, c.Revision, &next); e != nil {
				return c, e
			}
		}
		next.ID = domain.NewID("mbx")
		next.MissionID = mid
		next.ControlRevision = c.Revision
		next.WaitID = op.FinishWait
		next.Status = "pending"
		next.EnqueuedAt = op.Now
		if next.RequestID == "" {
			next.RequestID = "control-" + generation
		}
		if e = saveMailboxTx(ctx, tx, mid, append(items, next)); e != nil {
			return c, e
		}
		enqueued = next
		if status == "paused" {
			if _, e = tx.ExecContext(ctx, "UPDATE missions SET status='active',updated_at=? WHERE id=?", now, mid); e != nil {
				return c, e
			}
			if _, e = tx.ExecContext(ctx, "DELETE FROM system_state WHERE key=?", missionFailuresKey(mid)); e != nil {
				return c, e
			}
		}
	}
	if op.Complete || op.Close != "" {
		if op.Complete && !c.VerifiedJob() || len(c.Unseen) > 0 {
			return c, ErrStaleControl
		}
		var busy int
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instructions WHERE mission_id=? AND (status IN ('pending','in_flight') OR source='mission' AND status='needs_review') AND json_extract(item,'$.others') IS NULL)
			OR EXISTS(SELECT 1 FROM tasks WHERE mission_id=? AND status<>'done')
			OR EXISTS(SELECT 1 FROM threads t WHERE t.mission_id=? AND (t.status IN ('starting','running','queued','waiting_approval') AND NOT `+TheirTurn+` OR `+TheyWrite+`))`, mid, mid, mid).Scan(&busy); err != nil {
			return c, err
		}
		if busy != 0 {
			return c, ErrStaleControl
		}
		if _, err = tx.ExecContext(ctx, `UPDATE missions SET status=?,updated_at=? WHERE id=?`, cmp.Or(op.Close, domain.MissionCompleted), now, mid); err != nil {
			return c, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE mission_workspace SET revision=?,checked_json=(
			SELECT json_group_array(v.key) FROM mission_revisions r JOIN json_each(r.milestones_json) v
			WHERE r.mission_id=? AND r.revision_no=? AND v.key IS NOT NULL) WHERE mission_id=?`, rev, mid, rev, mid); err != nil {
			return c, err
		}
		if op.Unlink {
			if _, err = tx.ExecContext(ctx, `UPDATE threads SET mission_id='' WHERE mission_id=?`, mid); err != nil {
				return c, err
			}
		}
	}
	for i, tid := range op.Listeners() {
		id := domain.NewID("msg")
		if _, err = tx.ExecContext(ctx, `INSERT INTO messages(id,chat_id,thread_id,session_id,sender_type,sender_id,direction,content,created_at)
		 SELECT ?,chat_id,id,'','system',?,'internal',?,? FROM threads WHERE id=?`, id, ResultSender, op.Tell, now, tid); err == nil && (i > 0 || op.Aside) {
			_, err = tx.ExecContext(ctx, `INSERT INTO system_state(key,value) VALUES(?,'1')`, repeatedKey+id)
		}
		if err != nil {
			return c, err
		}
	}
	c.Generation = domain.NewID("gen")
	raw, err := json.Marshal(c)
	if err != nil {
		return c, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO mission_workspace(mission_id,control_json) VALUES(?,?)
 ON CONFLICT(mission_id) DO UPDATE SET control_json=excluded.control_json`, mid, string(raw)); err != nil {
		return c, err
	}
	if err = tx.Commit(); err == nil && op.Enqueue != nil {
		*op.Enqueue = enqueued
	}
	return c, err
}

// Retire only coordinator work that has not crossed the dispatch boundary.
// Owner instructions and active/uncertain operations retain their receipts.
func stopPendingControl(ctx context.Context, tx *sql.Tx, mid domain.MissionID, reason string) error {
	now := nowRFC3339()
	_, err := tx.ExecContext(ctx, `UPDATE instructions SET updated_at=?,
		item=json_set(item,'$.status','cancelled','$.processed_at',?,'$.error',?)
		WHERE source='mission' AND mission_id=? AND status='pending' AND delivery=''
		AND json_extract(item,'$.author_id') IN ('condition','coordinator')
		AND (json_extract(item,'$.control_revision')>0 OR json_extract(item,'$.request_id') LIKE 'control-gen_%')`, now, now, reason, mid)
	return err
}
