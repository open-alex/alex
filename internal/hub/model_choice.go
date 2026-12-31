package hub

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// A quick edit replaces just one reference. In particular, undo must never
// restore another tab's old fallback chain, device scope or exclusions.
type modelEdit struct {
	Purpose   string                        `json:"purpose"`
	Tier      string                        `json:"tier"`
	Before    domain.ModelCandidate         `json:"before"`
	Choice    domain.ModelCandidate         `json:"choice"`
	Desk      string                        `json:"desk_tier"`
	Executors map[domain.HarnessKind]string `json:"executor_models"`
}

func modelChoiceHandler(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var edit modelEdit
		if err := json.NewDecoder(r.Body).Decode(&edit); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		tiers, err := editModels(r.Context(), h, edit)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tiers": spoken(tiers)})
	}
}

func editModels(ctx context.Context, h *Hub, e modelEdit) ([]domain.ModelTier, error) {
	defer meetTurn(h, modelTiersKey)()
	tiers := savedModels(ctx, h)
	stale := say.Errorf("默认模型或对话已变，请刷新后重新选择")
	index := slices.IndexFunc(tiers, func(t domain.ModelTier) bool { return t.ID == e.Tier })
	if index < 0 {
		return nil, stale
	}
	tier := &tiers[index]
	old := &tier.Candidates[0]
	switch e.Purpose {
	case "exceptions":
		if tier.ID != "workhorse" || e.Desk != "" && e.Desk != "default" && !slices.Contains(validTierIDs, e.Desk) {
			return nil, stale
		}
		if e.Desk != "" {
			tier.DeskTier = e.Desk
		}
		if tier.ExecutorModels == nil {
			tier.ExecutorModels = make(map[domain.HarnessKind]string)
		}
		maps.Copy(tier.ExecutorModels, e.Executors)
		return persistModels(ctx, h, tiers, tier.ID)
	case "daily":
		if !tier.IsDefault {
			return nil, stale
		}
		if tier.Daily != nil {
			old = tier.Daily
		}
	case "light":
		if tier.ID != "fast" {
			return nil, stale
		}
	default:
		return nil, errors.New("unknown model purpose")
	}
	if e.Before.Follow != old.Follow || old.Follow == "" && (old.Harness != e.Before.Harness || old.Model != e.Before.Model || old.Effort != e.Before.Effort) {
		return nil, stale
	}
	c := e.Choice
	c.Model = strings.TrimSpace(c.Model)
	c.AllowedNodeIDs = old.AllowedNodeIDs
	c.InheritedNodeIDs = nil
	if strings.TrimSpace(string(c.Harness)) == "" {
		return nil, errors.New("candidate harness required")
	}
	switch c.Follow {
	case "default", "executor":
		if c.Follow == "default" && e.Purpose != "light" {
			return nil, stale
		}
		c.Model, c.Listed = "", false
	case "":
	default:
		return nil, errors.New("unknown model reference")
	}
	switch {
	case e.Purpose == "daily" && tier.ID != "workhorse":
		tier.Daily = &c
	case e.Purpose == "light" && tier.IsDefault && tier.Daily == nil:
		was := *old
		tier.Daily = &was
		*old = c
	default:
		*old = c
	}
	return persistModels(ctx, h, tiers, tier.ID)
}
