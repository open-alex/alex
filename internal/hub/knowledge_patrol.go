package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

const patrolKey = "knowledge-patrol-v1:"
const knowledgeReportLimit = 30

type knowledgeReceipt struct {
	At        time.Time `json:"at"`
	Checked   int       `json:"checked"`
	Changes   int       `json:"changes"`
	Archived  int       `json:"archived"`
	Conflicts int       `json:"conflicts"`
	Weekly    bool      `json:"weekly"`
	Monthly   bool      `json:"monthly"`
}
type knowledgePatrol struct {
	Meter          preferenceMeter             `json:"meter"`
	Classifier     *localClassifier            `json:"classifier,omitempty"`
	Reviews        map[string]preferenceReview `json:"reviews,omitempty"`
	ReviewVersion  int                         `json:"review_version"`
	ProfileVersion string                      `json:"profile_version,omitempty"`
	Since          time.Time                   `json:"since"`
	LastWeekly     time.Time                   `json:"last_weekly"`
	LastMonthly    time.Time                   `json:"last_monthly"`
	Reports        []knowledgeReceipt          `json:"reports"`
	Suggestions    []string                    `json:"suggestions"`
	Conflicts      []string                    `json:"conflicts"`
	MissingSources int                         `json:"missing_sources"`
	LastError      string                      `json:"last_error,omitempty"`
}

type patrolState struct {
	knowledgePatrol
	Versions   map[string]string
	Classified map[string]classification
}

func (h *Hub) patrolState(ctx context.Context, id domain.AgentID) (patrolState, error) {
	var state patrolState
	raw, e := h.store.GetSystemState(ctx, patrolKey+string(id))
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return state, e
	}
	if raw != "" {
		if e = json.Unmarshal([]byte(raw), &state); e != nil {
			return state, e
		}
	}
	return state, nil
}

func (h *Hub) savePatrol(ctx context.Context, id domain.AgentID, s patrolState) error {
	s.Classifier = nil
	b, e := json.Marshal(s)
	if e != nil {
		return e
	}
	return h.store.SetSystemState(ctx, patrolKey+string(id), string(b))
}

// Admission is explicit and forward-only. Never sweep archived v2 messages,
// projects from another agent or the user's pre-enrollment task history.
func (h *Hub) archiveCompleted(ctx context.Context, id domain.AgentID, idx *sag2.Index, since time.Time) (int, error) {
	if since.IsZero() {
		return 0, nil
	}
	rows, e := h.store.Reader().QueryContext(ctx, `SELECT m.id, m.title, m.current_revision_no,r.id,r.goal,r.reason,m.updated_at
 FROM missions m JOIN mission_revisions r ON r.id=m.current_revision_id AND r.mission_id=m.id
 WHERE m.agent_id=? AND m.status='completed' AND m.updated_at>=?
 AND NOT EXISTS(SELECT 1 FROM system_state s WHERE s.key='knowledge-archived:'||r.id)
 AND NOT EXISTS(SELECT 1 FROM threads t JOIN chats c ON t.chat_id=c.id WHERE t.mission_id=m.id AND c.trust_domain LIKE 'ext:%')
 ORDER BY m.updated_at,m.id LIMIT 100`, id, since.UTC().Format(time.RFC3339Nano))
	if e != nil {
		return 0, e
	}
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		var mid, title, rid, goal, reason, at string
		var rev int
		if e = rows.Scan(&mid, &title, &rev, &rid, &goal, &reason, &at); e != nil {
			return n, e
		}
		stamp, err := time.Parse(time.RFC3339Nano, at)
		if err != nil {
			return n, err
		}
		if stamp.Before(since) {
			continue
		}
		key := "knowledge-archived:" + rid
		docID := "archive_" + domain.ComputeHash(string(id), mid, rid)
		ref := "mission:" + mid + "#" + rid
		// Reconcile a crash between writing the archive and saving its receipt.
		existing, err := idx.ReadDoc(ctx, docID, domain.VisibilityPrivate)
		if errors.Is(err, sql.ErrNoRows) {
			body := say.T("事项标记完成 · 第 %d 版 · %s\n\n目标 · %s", rev, at, store.RedactAndBoundPreview(goal, 2000))
			if reason != "" && reason != "initial mission creation" {
				body += say.T("\n\n修订依据 · %s", store.RedactAndBoundPreview(reason, 800))
			}
			body += say.T("\n\n此处保留当时的目标。交付结果以原事项验收记录为准。")
			_, _, err = idx.WriteDoc(ctx, sag2.Document{AgentID: string(id), ID: docID, Kind: "archive", Title: store.RedactAndBoundPreview(title, 256), Body: body, VisibilityRank: domain.VisibilityPrivate, TrustOrigin: domain.TrustDomainOwner, SourceRef: ref}, 1)
			if err != nil {
				return n, err
			}
			n++
		} else if err != nil {
			return n, err
		} else if existing.AgentID != string(id) || existing.SourceRef != ref {
			return n, errors.New("archive receipt mismatch")
		}
		if e = h.store.SetSystemState(ctx, key, docID); e != nil {
			return n, e
		}
	}
	return n, rows.Err()
}

func (h *Hub) inspectKnowledge(ctx context.Context, agent domain.AgentID, idx *sag2.Index, state *patrolState) error {
	now := h.now().UTC()
	r := knowledgeReceipt{At: now, Weekly: now.Sub(state.LastWeekly) >= 7*24*time.Hour, Monthly: state.LastMonthly.IsZero() || !now.Before(state.LastMonthly.AddDate(0, 1, 0))}
	n, err := h.archiveCompleted(ctx, agent, idx, state.Since)
	if err != nil {
		return err
	}
	r.Archived = n
	entries, err := idx.Inventory(ctx, string(agent))
	if err != nil {
		return err
	}
	versions := map[string]string{}
	byTitle := map[string]string{}
	conflict := map[string]bool{}
	missing := 0
	for _, d := range entries {
		if d.Status != "active" || d.Shared {
			continue
		}
		r.Checked++
		versions[d.ID] = d.Version
		if state.Versions[d.ID] != d.Version {
			r.Changes++
		}
		if d.Source == "" {
			missing++
		}
		if d.Kind != "memory" || !d.Editable {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(d.Title))
		if prior, ok := byTitle[k]; ok && prior != d.Content {
			conflict[k] = true
		}
		byTitle[k] = d.Content
	}
	for id := range state.Versions {
		if _, ok := versions[id]; !ok {
			r.Changes++
		}
	}
	if r.Monthly {
		if err = idx.CheckRebuild(ctx, string(agent)); err != nil {
			return err
		}
		state.LastMonthly = now
	}
	if r.Weekly {
		state.LastWeekly = now
	}
	// Suggestions contain record IDs only. Re-reading the active entry in the
	// owner view prevents old summaries from exposing a forgotten preference.
	// One the owner accepted or put off stays on the list, whoever put it there.
	state.Suggestions = nil
	for _, d := range entries {
		if r := state.Reviews[d.ID]; r.Revision == versions[d.ID] && (r.Action == "accept" || r.Action == "later") {
			state.Suggestions = append(state.Suggestions, d.ID)
		}
	}
	state.Versions = versions
	if err := h.classifyPreferences(ctx, agent, state, entries, conflict); err != nil {
		return err
	}
	for id, review := range state.Reviews {
		if versions[id] != review.Revision {
			delete(state.Reviews, id)
			state.ReviewVersion++
			if review.Action == "accept" {
				state.ProfileVersion = domain.NewID("pref")
			}
		}
	}
	state.Conflicts = nil
	for title := range conflict {
		state.Conflicts = append(state.Conflicts, title)
	}
	sort.Strings(state.Conflicts)
	r.Conflicts = len(conflict)
	state.MissingSources = missing
	state.Reports = append([]knowledgeReceipt{r}, state.Reports...)
	if len(state.Reports) > knowledgeReportLimit {
		state.Reports = state.Reports[:knowledgeReportLimit]
	}
	state.LastError = ""
	return nil
}

// Local maintenance continues even when optional classification is paused.
func (h *Hub) patrolKnowledge(ctx context.Context, manual bool) (knowledgePatrol, error) {
	h.knowledgeMu.Lock()
	defer h.knowledgeMu.Unlock()
	ag, err := h.store.GetAgentByName(ctx, h.cfg.DefaultAgent)
	if err != nil {
		return knowledgePatrol{}, err
	}
	idx := h.gateway.sag2()
	if idx == nil {
		return knowledgePatrol{}, say.Errorf("知识索引暂不可用")
	}
	s, err := h.patrolState(ctx, ag.ID)
	if err != nil {
		return knowledgePatrol{}, err
	}
	if !manual && s.LastError == "" && len(s.Reports) > 0 && h.now().Before(s.Reports[0].At.Add(24*time.Hour)) {
		return s.knowledgePatrol, nil
	}
	if err = h.inspectKnowledge(ctx, ag.ID, idx, &s); err != nil {
		s.LastError = say.T("检查没有完成，上次的结果还在。请稍后再试。")
		_ = h.savePatrol(ctx, ag.ID, s)
		return s.knowledgePatrol, err
	}
	return s.knowledgePatrol, h.savePatrol(ctx, ag.ID, s)
}

func (h *Hub) knowledgePatrolHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		http.Error(w, say.T("未找到主助理"), http.StatusServiceUnavailable)
		return
	}
	if r.Method == http.MethodPost {
		result, e := h.patrolKnowledge(ctx, true)
		if e != nil {
			http.Error(w, say.T("检查没有完成，请稍后再试"), http.StatusServiceUnavailable)
			return
		}
		result.Classifier = onThisMachine(ctx, h)
		writeJSON(w, http.StatusOK, result.shown())
		return
	}
	h.knowledgeMu.Lock()
	defer h.knowledgeMu.Unlock()
	s, err := h.patrolState(ctx, ag.ID)
	if err != nil {
		http.Error(w, say.T("无法读取维护记录"), http.StatusServiceUnavailable)
		return
	}
	s.Classifier = onThisMachine(ctx, h)
	switch r.Method {
	case http.MethodGet:
	case http.MethodPatch:
		h.reviewPreference(w, r, ag.ID, s)
		return
	case http.MethodPut:
		var in struct {
			Enabled *bool  `json:"enabled"`
			Limit   *int   `json:"daily_calls"`
			Pin     string `json:"pin"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in) != nil || (in.Enabled == nil) == (in.Limit == nil) {
			http.Error(w, say.T("需要明确设置归档范围"), http.StatusBadRequest)
			return
		}
		if in.Limit != nil {
			if *in.Limit < 0 || *in.Limit > 5 || *in.Limit > 0 && (s.Classifier == nil || in.Pin != s.Classifier.Pin) {
				http.Error(w, say.T("仅支持已确认的本机模型，每天最多 5 次"), http.StatusBadRequest)
				return
			}
			s.Meter.Limit = *in.Limit
			s.Meter.Pin = ""
			if *in.Limit > 0 {
				s.Meter.Pin = s.Classifier.Pin
			}
			if s.Meter.Issue == issueModel {
				s.Meter.Issue = ""
			}
		} else if *in.Enabled && s.Since.IsZero() {
			s.Since = h.now().UTC()
		} else if !*in.Enabled {
			s.Since = time.Time{}
		}
		if err = h.savePatrol(ctx, ag.ID, s); err != nil {
			http.Error(w, say.T("设置保存失败"), http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, s.shown())
}
