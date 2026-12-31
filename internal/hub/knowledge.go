package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// Only settingsHandler can reach this endpoint, after verified owner browser checks.
// Never accept an Agent, file path, authority or visibility from the client.
func (h *Hub) knowledgeHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ag, _, err := h.EnsureDefaults(ctx)
	idx := h.gateway.sag2()
	if err != nil || idx == nil {
		http.Error(w, say.T("知识索引不可用，请稍后重试"), http.StatusServiceUnavailable)
		return
	}
	agent := string(ag.ID)
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var in struct {
			Action, ID, Revision, Content, Confirm string
			ValidUntil                             *string `json:"valid_until"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || in.ID == "" {
			http.Error(w, say.T("请求格式无效"), http.StatusBadRequest)
			return
		}
		switch in.Action {
		case "correct":
			in.Content = strings.TrimSpace(in.Content)
			if in.Content == "" || utf8.RuneCountInString(in.Content) > 12000 || store.RedactAndBoundPreview(in.Content, len(in.Content)) != in.Content {
				http.Error(w, say.T("请移除凭据，正文需在 1 至 12000 字之间"), http.StatusBadRequest)
				return
			}
			_, err = idx.Revise(ctx, agent, in.ID, in.Revision, in.Content, in.ValidUntil)
		case "publish", "keep":
			err = idx.Publish(ctx, agent, in.ID, in.Revision, in.Action == "publish")
		case "purge":
			if in.Confirm != say.T("彻底清理") {
				http.Error(w, say.T("请输入确认文字"), http.StatusBadRequest)
				return
			}
			err = idx.PurgeForgotten(ctx, agent, in.ID, in.Revision)
		case "forget":
			err = idx.ForgetOwned(ctx, agent, in.ID, in.Revision)
		case "restore":
			err = idx.Restore(ctx, agent, in.ID)
		default:
			http.Error(w, say.T("未知操作"), http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, say.T("操作未完成，记录可能已变更或超过恢复期限。请刷新核对。"), http.StatusConflict)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	list, err := idx.Inventory(ctx, agent)
	if err != nil {
		http.Error(w, say.T("读取知识失败，请核对索引与原文"), http.StatusServiceUnavailable)
		return
	}
	list = slices.DeleteFunc(list, func(d sag2.Entry) bool {
		return d.Kind == "archive" && d.Status != "forgotten" && !h.visibleArchive(ctx, ag.ID, d.Source)
	})
	writeJSON(w, http.StatusOK, list)
}

// A native transcript can retain a forgotten fact even when retrieval no
// longer finds it. Never resume or hand off that transcript after invalidation.
func (h *Hub) knowledgeGeneration(ctx context.Context) (string, error) {
	if idx := h.gateway.sag2(); idx != nil {
		rev, e := idx.Generation(ctx)
		if e != nil {
			return "", e
		}
		personal, e := h.store.GetSystemState(ctx, "personal-knowledge-change")
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return "", e
		}
		if personal != "" {
			rev = domain.ComputeHash(rev, personal)
		}
		return h.profileGeneration(ctx, rev)
	}
	return "", nil
}
func (h *Hub) staleKnowledge(ctx context.Context, id domain.SessionID, revision string) (bool, error) {
	old, err := h.store.GetSystemState(ctx, "knowledge-generation:"+string(id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, say.Errorf("无法验证知识版本: %w", err)
	}
	return old != revision, nil
}
