package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"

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

const archiveEligible = ` FROM knowledge_completions k JOIN mission_revisions r ON r.id=k.revision JOIN missions m ON m.id=r.mission_id
 WHERE m.agent_id=? AND m.status<>'archived' AND r.author_id='owner' AND rtrim(k.finished,'Z')>=rtrim(?,'Z')
 AND NOT EXISTS(SELECT 1 FROM system_state s WHERE s.key='knowledge-archived:'||r.id)
 AND NOT EXISTS(SELECT 1 FROM threads t JOIN chats c ON t.chat_id=c.id WHERE t.mission_id=m.id AND (c.trust_domain LIKE 'ext:%' OR c.external_chat_id LIKE 'ext:%'))
`

// Admission is explicit and forward-only. Never sweep archived v2 messages,
// projects from another agent or the user's pre-enrollment task history.
func (h *Hub) archiveCompleted(ctx context.Context, id domain.AgentID, idx *sag2.Index, since time.Time) (int, error) {
	if since.IsZero() {
		return 0, nil
	}
	rows, e := h.store.Reader().QueryContext(ctx, `SELECT m.id, m.title, r.revision_no,r.id,r.goal,r.reason,k.finished,k.reply
`+archiveEligible+` ORDER BY k.attempt,k.finished,m.id LIMIT 100`, id, since.UTC().Format(time.RFC3339Nano))
	if e != nil {
		return 0, e
	}
	// Close the cursor before checking replies or writing receipts. A single
	// reader must suffice, even when other requests are waiting for a reader.
	type candidate struct {
		mid, title, rid, goal, reason, at, reply string
		rev                                      int
	}
	var batch []candidate
	for rows.Next() {
		var c candidate
		if e = rows.Scan(&c.mid, &c.title, &c.rev, &c.rid, &c.goal, &c.reason, &c.at, &c.reply); e != nil {
			_ = rows.Close()
			return 0, e
		}
		batch = append(batch, c)
	}
	if e = rows.Close(); e != nil {
		return 0, e
	}
	if e = rows.Err(); e != nil {
		return 0, e
	}
	n := 0
	archive := func(c candidate) error {
		stamp, err := time.Parse(time.RFC3339Nano, c.at)
		if err != nil {
			return err
		}
		if stamp.Before(since) {
			return nil
		}
		key := "knowledge-archived:" + c.rid
		docID := "archive_" + domain.ComputeHash(string(id), c.mid, c.rid)
		ref := "mission:" + c.mid + "#" + c.rid
		// Reconcile a crash between writing the archive and saving its receipt.
		existing, err := idx.ReadDoc(ctx, docID, domain.VisibilityPrivate)
		if errors.Is(err, sql.ErrNoRows) {
			body := say.T("事项标记完成 · 第 %d 版 · %s\n\n目标 · %s", c.rev, stamp.Local().Format("2006-01-02 15:04 MST"), store.RedactAndBoundPreview(c.goal, 2000))
			if c.reason != "" && c.reason != "initial mission creation" {
				body += say.T("\n\n修订依据 · %s", store.RedactAndBoundPreview(c.reason, 800))
			}
			var it store.MissionMailboxItem
			var lookupErr error
			if c.reply != "" {
				it, lookupErr = h.archiveReply(ctx, id, domain.MissionID(c.mid), c.rid, domain.MessageID(c.reply))
			}
			if lookupErr != nil {
				return lookupErr
			}
			if it.ReplyID != "" {
				ref += "/" + string(it.ThreadID) + "/" + string(it.ReplyID)
				body += say.T("\n\n最终回复摘录 · %s", it.Result)
			} else {
				body += say.T("\n\n没有可核验的最终回复，请查看原事项。")
			}
			written, writeErr := idx.ArchiveOnce(ctx, sag2.Document{
				AgentID: string(id), ID: docID, Kind: "archive", Title: store.RedactAndBoundPreview(c.title, 256),
				Body: body, VisibilityRank: domain.VisibilityPrivate, TrustOrigin: domain.TrustDomainOwner, SourceRef: ref,
			})
			if writeErr != nil {
				return writeErr
			}
			if written {
				n++
			}
		} else if err != nil {
			return err
		} else if existing.AgentID != string(id) || existing.Kind != "archive" || (existing.SourceRef != ref && !strings.HasPrefix(existing.SourceRef, ref+"/")) {
			return errors.New("archive receipt mismatch")
		}
		return h.store.SetSystemState(ctx, key, docID)
	}
	var runErr error
	for _, c := range batch {
		if err := archive(c); err != nil {
			runErr = errors.Join(runErr, err)
			if ctx.Err() != nil {
				break
			}
			_, _ = h.store.Writer().ExecContext(ctx, "UPDATE knowledge_completions SET attempt=attempt+1 WHERE revision=?", c.rid)
		}
	}
	return n, runErr
}

func (h *Hub) inspectKnowledge(ctx context.Context, agent domain.AgentID, idx *sag2.Index, state *patrolState) error {
	now := h.now().UTC()
	r := knowledgeReceipt{At: now, Weekly: now.Sub(state.LastWeekly) >= 7*24*time.Hour, Monthly: state.LastMonthly.IsZero() || !now.Before(state.LastMonthly.AddDate(0, 1, 0))}
	n, err := h.archiveCompleted(ctx, agent, idx, state.Since)
	if err != nil {
		if n > 0 {
			r.Archived = n
			state.Reports = append([]knowledgeReceipt{r}, state.Reports[:min(len(state.Reports), knowledgeReportLimit-1)]...)
		}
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

// sweepForgotten keeps the promise that what the owner forgets is gone after a day,
// whether or not he ever looks at the trash.
func sweepForgotten(ctx context.Context, h *Hub) {
	if idx := h.gateway.sag2(); idx != nil {
		if _, err := idx.SweepForgotten(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Printf("alex hub: clearing forgotten knowledge: %v", err)
		}
	}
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
		if s.Since.IsZero() {
			return s.knowledgePatrol, nil
		}
		var due bool
		err = h.store.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+archiveEligible+`)`, ag.ID, s.Since.UTC().Format(time.RFC3339Nano)).Scan(&due)
		if err != nil || !due {
			return s.knowledgePatrol, err
		}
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
