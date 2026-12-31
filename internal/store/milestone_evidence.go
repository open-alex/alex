package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
)

// MilestoneReport is the executor's account only. Neither owner checks nor
// independent delivery receipts can be supplied through this type.
type MilestoneReport struct {
	Number   int    `json:"number"`
	Evidence string `json:"evidence,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

type MilestoneItem struct {
	Text string `json:"text"`
	MilestoneReport
}

// Match identical wording in occurrence order, so moving a criterion preserves
// its evidence and repeating it does not turn one report into two.
func matchReports(texts, saved string) ([]MilestoneItem, error) {
	var names []string
	var previous []MilestoneItem
	if err := json.Unmarshal([]byte(texts), &names); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(saved), &previous); err != nil {
		return nil, err
	}
	byText := make(map[string][]MilestoneReport)
	for _, item := range previous {
		byText[item.Text] = append(byText[item.Text], item.MilestoneReport)
	}
	items := make([]MilestoneItem, len(names))
	for i, text := range names {
		items[i].Text = text
		if old := byText[text]; len(old) > 0 {
			items[i].MilestoneReport, byText[text] = old[0], old[1:]
		}
		items[i].Number = i + 1
	}
	return items, nil
}

const currentStandards = ` FROM missions m JOIN mission_revisions r ON r.id=m.current_revision_id
 LEFT JOIN milestone_reports e ON e.mission_id=m.id
 WHERE r.author_id<>? AND json_array_length(r.milestones_json)>0 AND `

// RecordMilestones serializes partial updates and the single reminder for a
// turn. A second call can supply just what the first left out.
func (s *Store) RecordMilestones(ctx context.Context, mid domain.MissionID, automatic, turn string, reports []MilestoneReport) ([]MilestoneItem, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var names, saved string
	err = tx.QueryRowContext(ctx, `SELECT r.milestones_json,coalesce(e.items,'[]')`+currentStandards+`m.id=?`, automatic, mid).Scan(&names, &saved)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	items, err := matchReports(names, saved)
	if err != nil {
		return nil, err
	}
	for _, r := range reports {
		if r.Number > 0 && r.Number <= len(items) && (r.Evidence != "" || r.Reason != "") {
			items[r.Number-1].MilestoneReport = r
		}
	}
	if len(reports) > 0 {
		data, err := json.Marshal(items)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO milestone_reports(mission_id,items) VALUES(?,?) ON CONFLICT(mission_id) DO UPDATE SET items=excluded.items`, mid, string(data)); err != nil {
			return nil, err
		}
	}
	var missing []MilestoneItem
	for _, item := range items {
		if item.Evidence == "" {
			missing = append(missing, item)
		}
	}
	if len(missing) > 0 {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO system_state(key,value) VALUES(?, '1')`, "milestone-reminder:"+string(mid)+":"+turn)
		if err != nil {
			return nil, err
		}
		if n, err := res.RowsAffected(); err != nil {
			return nil, err
		} else if n == 0 {
			missing = nil
		}
	}
	return missing, tx.Commit()
}

// LiveCommit comes from release tracking, never from a milestone report.
type LiveCommit struct {
	Commit  string `json:"commit"`
	Version string `json:"version"`
}

type MissionReports struct {
	Items   []MilestoneItem
	Control MissionControl
	Live    []LiveCommit
}

// MilestoneReports reads the current lists together for a whole desk refresh.
func (s *Store) MilestoneReports(ctx context.Context, mids []domain.MissionID, automatic string) (map[domain.MissionID]MissionReports, error) {
	if len(mids) == 0 {
		return nil, nil
	}
	ids, err := json.Marshal(mids)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, `SELECT m.id,m.current_revision_no,r.milestones_json,coalesce(e.items,'[]'),
  coalesce((SELECT control_json FROM mission_workspace w WHERE w.mission_id=m.id),''),
  (SELECT json_group_array(DISTINCT json_object('commit',p.commit_id,'version',p.version))
   FROM products p WHERE p.mission_id=m.id AND p.known=1 AND p.state='live' AND p.commit_id<>'')`+currentStandards+`m.id IN (SELECT value FROM json_each(?))`, automatic, string(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MissionID]MissionReports{}
	for rows.Next() {
		var mid domain.MissionID
		var names, saved, control, live string
		var reports MissionReports
		var revision int
		if err := rows.Scan(&mid, &revision, &names, &saved, &control, &live); err != nil {
			return nil, err
		}
		if reports.Items, err = matchReports(names, saved); err != nil {
			return nil, err
		}
		// The workspace's checkboxes can be on a different revision from the job.
		if c, err := ParseControl(control); err == nil && c.Revision == revision {
			reports.Control = c
		}
		if err = json.Unmarshal([]byte(live), &reports.Live); err != nil {
			return nil, err
		}
		out[mid] = reports
	}
	return out, rows.Err()
}
