package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// MilestoneReport is the executor's account only. Neither owner checks nor
// independent delivery receipts can be supplied through this type.
type MilestoneReport struct {
	Number   int      `json:"number"`
	Evidence string   `json:"evidence,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Products []string `json:"products,omitempty"` // that were recorded as proof of it
}

type MilestoneItem struct {
	Text string `json:"text"`
	MilestoneReport
	// What it rests on, for him to open. It is looked up each time: when none of these
	// stands any more, neither does the evidence.
	Made []MilestoneProof `json:"made,omitempty"`
	Lost bool             `json:"lost,omitempty"`
}

type MilestoneProof struct {
	ID      string `json:"id"`
	Result  string `json:"result_id,omitempty"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Known   bool   `json:"known,omitempty"` // Alex found the state out
	Version string `json:"version,omitempty"`

	commit, url, path string
}

func (p MilestoneProof) stands() bool {
	return !slices.Contains([]string{ProductReplaced, "dropped", "failed", "held"}, p.State)
}

var (
	commitWord = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`)
	pathWord   = regexp.MustCompile(`[\w.@~-]*(?:/[\w.@-]+)+`)
)

// namedIn tells whether these words name that very product: its commit, its address or its
// file. What only looks alike does not count.
func (p MilestoneProof) namedIn(words string) bool {
	if p.commit != "" {
		for _, id := range commitWord.FindAllString(words, -1) {
			if strings.HasPrefix(p.commit, id) {
				return true
			}
		}
	}
	if p.url != "" {
		for rest := words; ; {
			_, after, found := strings.Cut(rest, p.url)
			if !found {
				break
			}
			if after == "" || strings.HasSuffix(p.url, "/") || !addressGoesOn(after[0]) {
				return true
			}
			rest = after
		}
	}
	if p.path == "" {
		return false
	}
	return strings.Contains(words, p.path) || slices.ContainsFunc(pathWord.FindAllString(words, -1), func(word string) bool {
		return strings.HasSuffix(p.path, "/"+strings.Trim(strings.TrimPrefix(word, "./"), "."))
	})
}

func addressGoesOn(c byte) bool {
	return c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

// restOn puts the products beside each criterion that they were recorded for, and those that
// its evidence names. Evidence whose products are all replaced, dropped or did not go live is
// none any more.
func restOn(items []MilestoneItem, made []MilestoneProof) {
	for i := range items {
		item := &items[i]
		var past []MilestoneProof
		for _, p := range made {
			if !slices.Contains(item.Products, p.ID) && !p.namedIn(item.Evidence) {
				continue
			}
			if p.stands() {
				item.Made = append(item.Made, p)
			} else {
				past = append(past, p)
			}
		}
		if len(item.Made) == 0 && len(past) > 0 {
			item.Made, item.Lost, item.Evidence = past, true, ""
		}
	}
}

const proofFields = `SELECT mission_id,id,result_id,kind,title,state,known,version,commit_id,url,path FROM products WHERE mission_id`

func readProofs(rows *sql.Rows, err error) (map[domain.MissionID][]MilestoneProof, error) {
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.MissionID][]MilestoneProof{}
	for rows.Next() {
		var mid domain.MissionID
		var p MilestoneProof
		if err := rows.Scan(&mid, &p.ID, &p.Result, &p.Kind, &p.Title, &p.State, &p.Known, &p.Version, &p.commit, &p.url, &p.path); err != nil {
			return nil, err
		}
		out[mid] = append(out[mid], p)
	}
	return out, rows.Err()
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
	made, err := readProofs(tx.QueryContext(ctx, proofFields+`=? ORDER BY created_at,rowid`, mid))
	if err != nil {
		return nil, err
	}
	for _, r := range reports {
		if r.Number > 0 && r.Number <= len(items) && (r.Evidence != "" || r.Reason != "") {
			// What was recorded for it before goes on counting, except what does not stand any more.
			for _, p := range made[mid] {
				if slices.Contains(items[r.Number-1].Products, p.ID) && p.stands() && !slices.Contains(r.Products, p.ID) {
					r.Products = append(r.Products, p.ID)
				}
			}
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
	restOn(items, made[mid])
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
	made, err := readProofs(s.reader.QueryContext(ctx, proofFields+` IN (SELECT value FROM json_each(?)) ORDER BY created_at,rowid`, string(ids)))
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
		restOn(reports.Items, made[mid])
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
