package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// Reviews reference a single owner-authored revision. Do not copy the body
// into owner.md, the audit log, or a second store that can survive forgetting.
type preferenceReview struct {
	Revision string     `json:"revision"`
	Action   string     `json:"action"`
	At       time.Time  `json:"at"`
	Next     *time.Time `json:"next,omitempty"`
}
type reviewRequest struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	Action   string `json:"action"`
	Expected int    `json:"expected"`
}

func personalMemory(d sag2.Entry) bool {
	return d.Editable && !d.Shared && d.Kind == "memory" && d.Status == "active" && d.Source == "local-settings" && d.Visibility == domain.VisibilityPrivate
}

func (h *Hub) reviewPreference(w http.ResponseWriter, r *http.Request, id domain.AgentID, s patrolState) {
	var q reviewRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || q.ID == "" || q.Revision == "" || !slices.Contains([]string{"accept", "dismiss", "later", "revoke"}, q.Action) {
		http.Error(w, say.T("请指定记录、版本与处理方式"), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	stale := func() { http.Error(w, say.T("这条记忆刚变过，请刷新后再试"), http.StatusConflict) }
	// The owner may take any note of his. Every other decision answers a suggestion.
	suggested := q.Revision == s.Versions[q.ID] && slices.Contains(s.Suggestions, q.ID)
	if q.Expected != s.ReviewVersion || !suggested && q.Action != "accept" {
		stale()
		return
	}
	idx := h.gateway.sag2()
	if idx == nil {
		stale()
		return
	}
	d, e := idx.ProfileSource(ctx, string(id), q.ID, q.Revision)
	if e != nil || !personalMemory(d) {
		stale()
		return
	}
	old := s.Reviews[q.ID]
	active := old.Revision == d.Version && old.Action == "accept"
	if q.Action == "revoke" && !active || active && (q.Action == "dismiss" || q.Action == "later") {
		stale()
		return
	}
	now := h.now().UTC()
	decision := preferenceReview{Action: q.Action, At: now, Revision: d.Version}
	if q.Action == "accept" || q.Action == "later" {
		next := now.Add(7 * 24 * time.Hour)
		decision.Next = &next
	}
	if s.Reviews == nil {
		s.Reviews = map[string]preferenceReview{}
	}
	s.Reviews[q.ID] = decision
	if q.Action == "accept" {
		if utf8.RuneCountInString(d.Content) > 500 || store.RedactAndBoundPreview(d.Content, len(d.Content)) != d.Content {
			http.Error(w, say.T("请先将原记忆改写为 500 字以内的无凭据偏好"), http.StatusBadRequest)
			return
		}
		if len(s.approvedIDs()) > 8 {
			http.Error(w, say.T("画像最多引用 8 条偏好，请先撤销旧引用"), http.StatusConflict)
			return
		}
	}
	if !suggested {
		if s.Versions == nil {
			s.Versions = map[string]string{}
		}
		s.Versions[q.ID] = d.Version
		s.Suggestions = append(slices.DeleteFunc(s.Suggestions, func(id string) bool { return id == q.ID }), q.ID)
	}
	s.ReviewVersion++
	if active != (q.Action == "accept") {
		s.ProfileVersion = domain.NewID("pref")
	}
	if q.Action == "revoke" {
		e = noteForgotten(ctx, h)
	}
	if e != nil || h.savePatrol(ctx, id, s) != nil {
		http.Error(w, say.T("保存决定失败"), http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, s.shown())
}

// approvedIDs are the notes the owner accepted. Whether one still says the same
// is for ProfileSource to tell, not for the list of suggestions.
func (s patrolState) approvedIDs() []string {
	var ids []string
	for id, v := range s.Reviews {
		if v.Action == "accept" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
func (h *Hub) confirmedPreferences(ctx context.Context, id domain.AgentID, idx *sag2.Index) []string {
	s, e := h.patrolState(ctx, id)
	if e != nil {
		return nil
	}
	var result []string
	for _, key := range s.approvedIDs() {
		d, e := idx.ProfileSource(ctx, string(id), key, s.Reviews[key].Revision)
		if e == nil && personalMemory(d) && !slices.Contains(result, d.Content) {
			result = append(result, d.Content)
		}
	}
	return result
}
func (h *Hub) profileGeneration(ctx context.Context, generation string) (string, error) {
	var err error
	generation, err = h.personalGeneration(generation)
	if err != nil {
		return "", err
	}
	var rev string
	e := h.store.Reader().QueryRowContext(ctx, "SELECT coalesce(json_extract(value,'$.profile_version'),'') FROM system_state WHERE key=?||(SELECT id FROM agents WHERE name=?)", patrolKey, h.cfg.DefaultAgent).Scan(&rev)
	if errors.Is(e, sql.ErrNoRows) || e == nil && rev == "" {
		return generation, nil
	}
	if e != nil {
		return "", e
	}
	return domain.ComputeHash(generation, rev), nil
}
