package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// Project folders are references only. No checkout, sync or filesystem write
// happens when an owner creates or edits a project.
type ProjectFolder struct {
	RepositoryID string           `json:"repository_id,omitempty"`
	Remote       string           `json:"remote,omitempty"`
	WorkdirID    domain.WorkdirID `json:"workdir_id,omitempty"`
	VCS          string           `json:"vcs,omitempty"`
	GitRoot      string           `json:"git_root,omitempty"`
	NodeID       domain.NodeID    `json:"node_id"`
	Path         string           `json:"path"`
}
type Project struct {
	Repositories []RepositoryLink   `json:"repositories,omitempty"`
	Revision     string             `json:"revision,omitempty"`
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Description  string             `json:"description"`
	Folders      []ProjectFolder    `json:"folders"`
	MissionIDs   []domain.MissionID `json:"mission_ids"`
	HandIn       *HandIn            `json:"hand_in,omitempty"` // read only, see SetHandIn
}

func (s *Store) SaveProject(ctx context.Context, p Project) (string, error) {
	return s.saveProject(ctx, p, nil, false)
}

// CreateProjectFor files exactly the conversations the owner saw. If either has
// moved since, the whole operation, including creation, rolls back.
func (s *Store) CreateProjectFor(ctx context.Context, name string, ids []domain.ThreadID) (string, error) {
	return s.saveProject(ctx, Project{Name: name}, ids, false)
}

// EditProject changes only the name and description. It also works when a
// device is offline. Never accept folder or repository changes on this path.
func (s *Store) EditProject(ctx context.Context, p Project) (string, error) {
	if p.ID == "" || p.Revision == "" {
		return "", say.Errorf("无法核对原项目")
	}
	return s.saveProject(ctx, Project{ID: p.ID, Revision: p.Revision, Name: p.Name, Description: p.Description}, nil, true)
}

func (s *Store) saveProject(ctx context.Context, p Project, ids []domain.ThreadID, editOnly bool) (string, error) {
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || len(p.Name) > 240 || len(p.Folders) > 50 {
		return "", say.Errorf("请填写项目名称，每个项目最多关联 50 个目录")
	}
	used := map[[2]string]bool{}
	for i, f := range p.Folders {
		f.Path = strings.TrimSpace(f.Path)
		if f.NodeID == "" || !filepath.IsAbs(f.Path) || strings.ContainsAny(f.Path, "\x00\r\n") {
			return "", say.Errorf("请选择设备，并填写该设备上的绝对路径")
		}
		f.Path = filepath.Clean(f.Path)
		key := [2]string{string(f.NodeID), f.Path}
		if used[key] {
			return "", say.Errorf("请勿重复添加同一个目录")
		}
		used[key] = true
		p.Folders[i] = f
	}
	if p.Folders == nil {
		p.Folders = []ProjectFolder{}
	}
	if err := p.GroupRepositories(); err != nil {
		return "", err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	workdirs := p.Folders
	if p.ID != "" {
		var raw, policy string
		var old Project
		old.ID = p.ID
		if err = tx.QueryRowContext(ctx, "SELECT name,description,folders_json,policy_json FROM projects WHERE id=?", p.ID).Scan(&old.Name, &old.Description, &raw, &policy); err != nil || json.Unmarshal([]byte(raw), &old.Folders) != nil {
			return "", say.Errorf("无法核对原项目")
		}
		if err = readLinks(ctx, tx, &old); err != nil {
			return "", err
		}
		if p.Revision != "" && p.Revision != old.RevisionID() {
			return "", say.Errorf("项目已在其他位置更新，请刷新后重试")
		}
		if editOnly {
			if _, err := tx.ExecContext(ctx, "UPDATE projects SET name=?,description=? WHERE id=?", p.Name, p.Description, p.ID); err != nil {
				if strings.Contains(err.Error(), "UNIQUE") {
					return "", say.Errorf("项目名称已存在")
				}
				return "", err
			}
			return p.ID, tx.Commit()
		}
		// Removing links must not rewrite shared workdirs or require a retained
		// checkout's device to still be registered. Check the stored revision
		// and every retained reference inside the same transaction.
		fewer := len(p.Repositories) < len(old.Repositories) || len(p.Folders) < len(old.Folders)
		if p.Revision != "" && fewer && !slices.ContainsFunc(p.Folders, func(f ProjectFolder) bool {
			return !slices.Contains(old.Folders, f)
		}) {
			workdirs = nil
		}
		if policy != "" {
			var hosted ProjectPolicy
			if json.Unmarshal([]byte(policy), &hosted) != nil {
				return "", say.Errorf("无法核对托管策略")
			}
			stillBound := false
			for _, f := range p.Folders {
				if f.NodeID == hosted.NodeID && f.Path == hosted.Repository && f.VCS == "git" {
					stillBound = true
				}
			}
			if !stillBound {
				if _, err = tx.ExecContext(ctx, "UPDATE projects SET policy_json='' WHERE id=?", p.ID); err != nil {
					return "", err
				}
			}
		}
	}
	for i, f := range workdirs {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM nodes WHERE id=?)", f.NodeID).Scan(&exists); err != nil || !exists {
			return "", say.Errorf("目录对应的设备已不存在")
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO workdirs(id,node_id,abs_path,git_root,vcs_type,created_at)
    VALUES(?,?,?,?,?,?) ON CONFLICT(node_id,abs_path) DO UPDATE SET git_root=excluded.git_root,vcs_type=excluded.vcs_type RETURNING id`,
			domain.NewID("wrk"), f.NodeID, f.Path, f.GitRoot, f.VCS, nowRFC3339()).Scan(&p.Folders[i].WorkdirID); err != nil {
			return "", err
		}
	}
	raw, _ := json.Marshal(p.Folders)
	if p.ID == "" {
		p.ID = domain.NewID("prj")
		_, err = tx.ExecContext(ctx, `INSERT INTO projects(id,name,description,folders_json) VALUES(?,?,?,?)`, p.ID, p.Name, p.Description, string(raw))
	} else {
		var res sql.Result
		res, err = tx.ExecContext(ctx, `UPDATE projects SET name=?,description=?,folders_json=? WHERE id=?`, p.Name, p.Description, string(raw), p.ID)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				return "", say.Errorf("项目不存在")
			}
		}
	}
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return "", say.Errorf("项目名称已存在")
	}
	if err != nil {
		return "", err
	}
	if err = writeLinks(ctx, tx, p); err != nil {
		return "", err
	}
	for _, id := range ids {
		res, err := tx.ExecContext(ctx, `UPDATE threads SET project_id=?,project_by=? WHERE id=? AND project_by='' AND archived_at=''`, p.ID, ByOwner.By, id)
		if err != nil {
			return "", err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return "", say.Errorf("对话归属已变化，请刷新后再试")
		}
	}
	return p.ID, tx.Commit()
}

// DeleteProject takes away a project, and nothing that was in it. Its conversations are in
// none again, and may be put in another one. A goal goes on for itself, in the directory of
// the project if there was only one to choose. What runs keeps its session. A scheduled task
// would have nowhere to run, so the owner first says where. sql.ErrNoRows says that there is
// no such project.
func (s *Store) DeleteProject(ctx context.Context, id string, unused ...domain.MissionID) error {
	return s.inOneGo(ctx, func(tx *sql.Tx) error {
		var raw, tasks string
		var folders []ProjectFolder
		if err := tx.QueryRowContext(ctx, `SELECT folders_json,(SELECT coalesce(group_concat('「'||name||'」',''),'') FROM triggers WHERE project_id=projects.id AND enabled=1)
			FROM projects WHERE id=?`, id).Scan(&raw, &tasks); err != nil {
			return err
		}
		if tasks != "" {
			return say.Errorf("还有定时任务在这个项目里跑：%s。先到「自动化」里换个项目或停用，再删", tasks)
		}
		if err := json.Unmarshal([]byte(raw), &folders); err != nil {
			return err
		}
		var only ProjectFolder
		if len(folders) == 1 {
			only = folders[0]
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mission_workspace SET project_id=NULL,by_default=0,
			node_id=iif(cwd='' AND by_default=0 AND ?3<>'',?2,node_id),cwd=iif(cwd='' AND by_default=0,?3,cwd) WHERE project_id=?1`, id, string(only.NodeID), only.Path); err != nil {
			return err
		}
		for _, mid := range unused {
			if err := putAway(ctx, tx, mid, domain.MissionActive); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE threads SET project_id='',project_by='' WHERE project_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE device_sessions SET project_id='',project_by='',filed_at='' WHERE project_id=?`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE id=?`, id)
		return err
	})
}

func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT p.id,p.name,p.description,p.folders_json,p.handin_json,COALESCE(w.mission_id,'')
 FROM projects p LEFT JOIN mission_workspace w ON w.project_id=p.id AND NOT EXISTS(SELECT 1 FROM missions m WHERE m.id=w.mission_id AND `+missionState+`='archived') ORDER BY p.name COLLATE NOCASE,p.id,w.mission_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Project{}
	for rows.Next() {
		var p Project
		var raw, handIn string
		var mid domain.MissionID
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &raw, &handIn, &mid); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != p.ID {
			if err := json.Unmarshal([]byte(raw), &p.Folders); err != nil {
				return nil, err
			}
			if handIn != "" {
				if err := json.Unmarshal([]byte(handIn), &p.HandIn); err != nil {
					return nil, err
				}
			}
			p.MissionIDs = []domain.MissionID{}
			out = append(out, p)
		}
		if mid != "" {
			tail := &out[len(out)-1]
			tail.MissionIDs = append(tail.MissionIDs, mid)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	links, err := tx.QueryContext(ctx, "SELECT project_id,repository_id,alias,is_primary,name,remote,metadata_only,reason FROM project_repositories")
	if err != nil {
		return nil, err
	}
	defer func() { _ = links.Close() }()
	byProject := map[string][]RepositoryLink{}
	for links.Next() {
		var id string
		var r RepositoryLink
		if err = links.Scan(&id, &r.ID, &r.Alias, &r.Primary, &r.Name, &r.Remote, &r.MetadataOnly, &r.Reason); err != nil {
			return nil, err
		}
		byProject[id] = append(byProject[id], r)
	}
	if err = links.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Repositories = byProject[out[i].ID]
		if err = out[i].GroupRepositories(); err != nil {
			return nil, err
		}
		out[i].Revision = out[i].RevisionID()
	}
	return out, nil
}

type MissionWorkspace struct {
	ProjectID string        `json:"project_id"`
	Checked   []int         `json:"checked"`
	Node      domain.NodeID `json:"node_id,omitempty"` // with the directory in which it is to be done, if its project does not say so
	CWD       string        `json:"cwd,omitempty"`
}

func (s *Store) MissionWorkspace(ctx context.Context, mid domain.MissionID, revision int) (MissionWorkspace, error) {
	w := MissionWorkspace{Checked: []int{}}
	var raw string
	err := s.reader.QueryRowContext(ctx, `SELECT COALESCE(project_id,''),CASE WHEN revision=? THEN checked_json ELSE '[]' END,node_id,cwd FROM mission_workspace WHERE mission_id=?`, revision, mid).Scan(&w.ProjectID, &raw, &w.Node, &w.CWD)
	if errors.Is(err, sql.ErrNoRows) {
		return w, nil
	}
	if err != nil {
		return w, err
	}
	err = json.Unmarshal([]byte(raw), &w.Checked)
	return w, err
}

type MissionChange struct {
	ExpectedInput   *domain.MessageID `json:"expected_input,omitempty"`
	ExpectedWait    domain.TriggerID  `json:"expected_wait,omitempty"`
	ExpectedChecked *[]int            `json:"expected_checked,omitempty"`
	ResultID        domain.MessageID  `json:"result_id,omitempty"`
	Revision        int               `json:"revision"`
	ProjectID       *string           `json:"project_id"`
	Checked         *[]int            `json:"checked"`
	Action          string            `json:"action"`
	Leave           string            `json:"leave"` // the state in which the owner was told what it leaves uncommitted, and he wants it closed all the same
	Frees           domain.ThreadID   `json:"-"`     // a conversation that had to do with it only until now
	Word            *Word             `json:"-"`
}

// Word is the sentence that says a goal is done, if the owner said so instead of
// pressing the button. The turn that takes it in is still running.
type Word struct {
	Message    domain.MessageID
	Thread     domain.ThreadID
	Command    string
	Generation string // of the state he was told of
	Leave      bool   // he was told what it leaves uncommitted
	Only       bool   // only find out whether that is possible
}

// deletedKey holds what a mission was before the owner deleted it, for him to undo that.
const deletedKey = "mission_deleted:"

// mayDelete refuses while something is still under way for the mission. What it has
// left on a device stays there, and is no reason to keep it in his lists.
func mayDelete(ctx context.Context, tx *sql.Tx, mid domain.MissionID, rev int, c MissionControl) error {
	if c.Revision == rev {
		if c.WaitID != "" {
			return say.Errorf("它还在等一个条件，先取消等待再删除")
		}
		if why := c.Unfinished(); why != "" {
			return say.Errorf("%s。等有了结果再删除", why)
		}
	}
	items, err := loadMailboxTx(ctx, tx, mid)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.Status == "in_flight" || it.Status == "pending" {
			return say.Errorf("它还在执行，先停下再删除")
		}
	}
	var busy int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM threads t WHERE t.mission_id=? AND t.slot_state NOT IN ('idle','released')`, mid).Scan(&busy); err != nil {
		return err
	}
	if busy > 0 {
		return say.Errorf("有对话正在执行或等待审批，先停下再删除")
	}
	return nil
}

// putAway takes a mission out of every list. Its history cannot be deleted, see missions_no_delete.
func putAway(ctx context.Context, tx *sql.Tx, mid domain.MissionID, was domain.MissionStatus) error {
	if _, err := tx.ExecContext(ctx, `UPDATE triggers SET enabled=0 WHERE mission_id=? AND kind='condition'`, mid); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO system_state(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, deletedKey+string(mid), string(was)); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE missions SET status=?,updated_at=? WHERE id=?`, domain.MissionArchived, nowRFC3339(), mid)
	return err
}

func (s *Store) ChangeMission(ctx context.Context, mid domain.MissionID, c MissionChange) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var rev int
	var status, shown domain.MissionStatus
	var milestones, control string
	if err := tx.QueryRowContext(ctx, `SELECT m.current_revision_no,m.status,`+missionState+`,r.milestones_json,COALESCE(w.control_json,'') FROM missions m JOIN mission_revisions r ON m.current_revision_id=r.id LEFT JOIN mission_workspace w ON w.mission_id=m.id WHERE m.id=?`, mid).Scan(&rev, &status, &shown, &milestones, &control); err != nil {
		return err
	}
	if rev != c.Revision || (shown == domain.MissionArchived) != (c.Action == "restore") {
		return say.Errorf("事项已变更，请刷新页面")
	}
	if c.ExpectedInput != nil {
		// Batch actions can arrive after a new request in any linked conversation.
		var input domain.MessageID
		if err := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT q.id FROM threads t JOIN messages q ON q.rowid=(`+lastRequest+`) WHERE t.mission_id=? AND t.archived_at='' ORDER BY q.rowid DESC LIMIT 1),'')`, mid).Scan(&input); err != nil {
			return err
		}
		if input != *c.ExpectedInput {
			return ErrStaleControl
		}
	}
	if c.ExpectedChecked != nil {
		var raw string
		var current []int
		if err := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT checked_json FROM mission_workspace WHERE mission_id=? AND revision=?),'[]')`, mid, rev).Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(raw), &current); err != nil {
			return err
		}
		expected := slices.Clone(*c.ExpectedChecked)
		slices.Sort(expected)
		slices.Sort(current)
		if !slices.Equal(slices.Compact(expected), slices.Compact(current)) {
			return ErrStaleControl
		}
	}
	if c.ResultID != "" {
		if _, err := reviewOf(ctx, tx, mid, rev, c.ResultID, "", ""); err != nil {
			return err
		}
	}
	state, err := ParseControl(control)
	if err != nil {
		return err
	}
	if c.ExpectedInput != nil && state.WaitID != c.ExpectedWait {
		return ErrStaleControl
	}
	if c.ProjectID != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mission_workspace(mission_id,project_id) VALUES(?1,NULLIF(?2,'')) ON CONFLICT(mission_id) DO UPDATE SET project_id=excluded.project_id,by_default=0,
 node_id=iif(project_id IS excluded.project_id,node_id,''),cwd=iif(project_id IS excluded.project_id,cwd,'')`, mid, *c.ProjectID); err != nil {
			return say.Errorf("无法关联，请确认项目仍存在")
		}
	}
	if c.Checked != nil {
		if status == domain.MissionCompleted {
			return say.Errorf("请先重新打开事项")
		}
		var targets []string
		if err := json.Unmarshal([]byte(milestones), &targets); err != nil {
			return err
		}
		seen := map[int]bool{}
		for _, i := range *c.Checked {
			if i < 0 || i >= len(targets) || seen[i] {
				return say.Errorf("验收条件已变化")
			}
			seen[i] = true
		}
		if c.Action == "complete" && len(seen) != len(targets) {
			return say.Errorf("请逐项确认验收条件")
		}
		raw, _ := json.Marshal(*c.Checked)
		if _, err := tx.ExecContext(ctx, `INSERT INTO mission_workspace(mission_id,revision,checked_json) VALUES(?,?,?) ON CONFLICT(mission_id) DO UPDATE SET revision=excluded.revision,checked_json=excluded.checked_json`, mid, rev, string(raw)); err != nil {
			return err
		}
	}
	if c.Action != "" {
		switch c.Action {
		case "complete":
			if status == "paused" {
				return say.Errorf("它已自动暂停。要算做完，在原对话里说一声")
			}
			if c.Checked == nil || status != domain.MissionActive {
				return say.Errorf("请确认当前事项可以验收")
			}
			if state.Revision != rev {
				state = MissionControl{}
			}
			var word Word
			if c.Word != nil {
				word = *c.Word
				if state.WaitID != "" {
					return say.Errorf("它还在等一个条件。本人说不等了，先取消等待再确认")
				}
				if word.Generation == "" || word.Generation != state.Generation && word.Generation != state.Mark() && (state.Reached == nil || word.Generation != state.Reached.Generation) {
					return ErrStaleControl
				}
			}
			if why := state.Unfinished(); why != "" {
				return say.Errorf("%s。等有了结果再确认做完", why)
			}
			if left := state.Leftover(); left != "" && !word.Leave && (c.Leave == "" || c.Leave != state.Generation) {
				return say.Errorf("%s。算做完以后它们留在设备上不动。确定要这样，再确认一次", left)
			}
			items, err := loadMailboxTx(ctx, tx, mid)
			if err != nil {
				return err
			}
			for _, it := range items {
				if !it.Others && (it.Status == "needs_review" || it.Status == "in_flight" || it.Status == "pending") && it.ID != word.Command {
					return say.Errorf("仍有待执行的指令")
				}
			}
			var busy int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM threads t WHERE t.mission_id=? AND (t.id<>? AND t.slot_state NOT IN ('idle','released') AND NOT `+TheirTurn+` OR `+TheyWrite+`)`, mid, word.Thread).Scan(&busy); err != nil {
				return err
			}
			if busy > 0 {
				return say.Errorf("有对话正在执行或等待审批")
			}
			if word.Only {
				return nil
			}
			if _, err := tx.ExecContext(ctx, `UPDATE triggers SET enabled=0 WHERE mission_id=? AND kind='condition'`, mid); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE threads SET mission_id='' WHERE id=? AND mission_id=?`, string(c.Frees), mid); err != nil {
				return err
			}
			if c.Word != nil || state.Leftover() != "" {
				if state.Return(); state.Uncommitted.Open() {
					state.Phase, state.Asked = "review", false
				}
				state.Word, state.Generation = word.Message, domain.NewID("gen")
				raw, _ := json.Marshal(state)
				if _, err := tx.ExecContext(ctx, `UPDATE mission_workspace SET control_json=? WHERE mission_id=?`, string(raw), mid); err != nil {
					return err
				}
			}
			status = domain.MissionCompleted
		case "reopen":
			if status != domain.MissionCompleted {
				return say.Errorf("只能重新打开已完成事项")
			}
			now := time.Now()
			if _, err := tx.ExecContext(ctx, `UPDATE mission_workspace SET control_json=? WHERE mission_id=?`, state.Anew(rev, now, now.Add(StallAfter)), mid); err != nil {
				return err
			}
			status = domain.MissionActive
		case "shelve":
			if status == domain.MissionCompleted {
				return ErrStaleControl
			}
			// Only cancel the wake the owner saw. Do not clear a newer one.
			if c.ExpectedWait != "" && c.ExpectedWait == state.WaitID {
				if _, err := tx.ExecContext(ctx, `UPDATE triggers SET enabled=0 WHERE mission_id=? AND kind='condition'`, mid); err != nil {
					return err
				}
				state.WaitID = ""
			}
			if err := mayDelete(ctx, tx, mid, rev, state); err != nil {
				return err
			}
			status = domain.MissionArchived
		case "delete":
			if err := mayDelete(ctx, tx, mid, rev, state); err != nil {
				return err
			}
			if err := putAway(ctx, tx, mid, status); err != nil {
				return err
			}
			status = domain.MissionArchived
		case "restore":
			if shown != status {
				// Restore a projected archive through one conversation, not the entire history.
				if _, err := tx.ExecContext(ctx, `UPDATE threads SET archived_at='' WHERE id=(SELECT id FROM threads WHERE mission_id=? ORDER BY rtrim(archived_at,'Z') DESC,rowid DESC LIMIT 1)`, mid); err != nil {
					return err
				}
				break
			}
			err := tx.QueryRowContext(ctx, `DELETE FROM system_state WHERE key=? RETURNING value`, deletedKey+string(mid)).Scan(&status)
			if errors.Is(err, sql.ErrNoRows) { // put away in another way, by an owner who did not want it done
				now := time.Now()
				_, err = tx.ExecContext(ctx, `UPDATE mission_workspace SET control_json=? WHERE mission_id=?`, state.Anew(rev, now, now.Add(StallAfter)), mid)
				status = domain.MissionActive
			}
			if err != nil {
				return err
			}
		default:
			return say.Errorf("未知操作")
		}
		if status != domain.MissionActive { // where a check that passes ends the goal, he still has to answer
			if _, err := tx.ExecContext(ctx, `UPDATE owner_choices SET state=?, ended_at=? WHERE state='open' AND thread_id IN (SELECT id FROM threads WHERE mission_id=?)`, ChoiceClosed, timeText(time.Now()), mid); err != nil {
				return err
			}
			if err := dropLimitWaits(ctx, tx, mid, state.Uncommitted); err != nil {
				return err
			}
		}
		now := nowRFC3339()
		if c.Action == "shelve" || c.Action == "complete" && c.Word == nil && c.Frees == "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO system_state(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, deskClosed+string(mid), now); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE missions SET status=?,updated_at=? WHERE id=?", status, now, mid); err != nil {
			return err
		}
	}
	return tx.Commit()
}
