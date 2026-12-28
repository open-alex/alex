package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// Speak takes up the owner's language, once, before the Hub says anything.
// After that only UpdateRuntimeConfig changes it.
func (h *Hub) Speak(ctx context.Context) {
	say.Use(h.GetRuntimeConfig(ctx).Language)
}

// GetRuntimeConfig returns the settings. An empty tier was never chosen, which
// is not the same as the owner having chosen to be asked.
func (h *Hub) GetRuntimeConfig(ctx context.Context) domain.RuntimeConfig {
	raw, err := h.store.GetSystemState(ctx, runtimeConfigKey)
	if errors.Is(err, sql.ErrNoRows) || err == nil && strings.TrimSpace(raw) == "" {
		return domain.RuntimeConfig{}
	}
	var cfg *domain.RuntimeConfig
	if err != nil || json.Unmarshal([]byte(raw), &cfg) != nil || cfg == nil {
		return domain.RuntimeConfig{DefaultPermission: string(domain.PermDefault)} // unreadable: ask first
	}
	if cfg.DefaultPermission != "" {
		tier := domain.NormalizePermissionMode(domain.PermissionMode(cfg.DefaultPermission))
		if tier == domain.PermPlan { // Alex uses it by itself, nobody can choose it for everything
			tier = domain.PermDefault
		}
		cfg.DefaultPermission = string(tier)
	}
	return *cfg
}

// ownerDefaults is what the page shows for new work. Keep the stored value
// empty until the owner actually picks a tier: other callers have no such default.
func ownerDefaults(cfg domain.RuntimeConfig) domain.RuntimeConfig {
	cfg.DefaultPermission = cmp.Or(cfg.DefaultPermission, string(domain.PermBypass))
	return cfg
}

// chosenTier reads the tier the owner picked in the settings. Names nobody can
// pick are refused, so that a slip does not end up as another tier.
func chosenTier(raw string) (string, error) {
	switch tier := domain.NormalizePermissionMode(domain.PermissionMode(raw)); tier {
	case domain.PermAuto, domain.PermBypass:
		return string(tier), nil
	case domain.PermDefault:
		if name := strings.ToLower(strings.TrimSpace(raw)); name == "default" || name == "ask" {
			return string(tier), nil
		}
	}
	return "", errNoSuchTier
}

var errNoSuchTier = errors.New("no such tier")

func (h *Hub) UpdateRuntimeConfig(ctx context.Context, cfg domain.RuntimeConfig) (domain.RuntimeConfig, error) {
	pubURL, err := sanitizePublicHubURL(cfg.PublicHubURL)
	if err != nil {
		return domain.RuntimeConfig{}, err
	}
	// Somebody who does not mention the tier did not mean to change it.
	tier := cmp.Or(strings.TrimSpace(cfg.DefaultPermission), h.GetRuntimeConfig(ctx).DefaultPermission)
	if tier != "" {
		if tier, err = chosenTier(tier); err != nil {
			return domain.RuntimeConfig{}, err
		}
	}
	clean := domain.RuntimeConfig{
		DefaultNode:       normalizeConfigValue(cfg.DefaultNode),
		DefaultHarness:    normalizeConfigValue(cfg.DefaultHarness),
		DefaultModel:      normalizeConfigValue(cfg.DefaultModel),
		DefaultEffort:     normalizeConfigValue(cfg.DefaultEffort),
		DefaultPermission: tier,
		PublicHubURL:      pubURL,
	}
	if cfg.Language == "en" {
		clean.Language = "en"
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return domain.RuntimeConfig{}, err
	}
	if narrower(domain.PermissionMode(ownerDefaults(clean).DefaultPermission), h.defaultTier(ctx)) {
		if err := noteNarrowed(ctx, h, ""); err != nil {
			return domain.RuntimeConfig{}, err
		}
	}
	if err := h.store.SetSystemState(ctx, runtimeConfigKey, string(b)); err != nil {
		return domain.RuntimeConfig{}, err
	}
	h.mu.Lock()
	h.publicHubURL = pubURL
	h.mu.Unlock()
	say.Use(clean.Language)
	h.bus.Publish("config.updated", ownerDefaults(clean))
	return clean, nil
}

func configHandlers(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/config", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, ownerDefaults(h.GetRuntimeConfig(r.Context())))
		case http.MethodPatch, http.MethodPut:
			var req struct {
				domain.RuntimeConfig
				Confirmed bool `json:"confirmed"` // the owner has read what full access means
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "invalid json", http.StatusBadRequest)
				return
			}
			tier, _ := chosenTier(req.DefaultPermission)
			// A program can send this in its own turn, and would give itself more room.
			was := h.GetRuntimeConfig(r.Context()).DefaultPermission
			// Older clients echo the displayed value when saving unrelated fields.
			// Echoing an implicit default never makes it an explicit setting.
			if was == "" && tier == string(domain.PermBypass) && !req.Confirmed && r.Header.Get(fromTheCommandLine) == "" {
				req.DefaultPermission = ""
			}
			if req.DefaultPermission != "" && tier != was && !byHisHand(h, r) {
				http.Error(w, errPermissionIsHis.Error(), http.StatusForbidden)
				return
			}
			if tier == string(domain.PermBypass) && !req.Confirmed && h.defaultTier(r.Context()) != domain.PermBypass {
				http.Error(w, say.T("换到「完全放开」之前要先确认"), http.StatusConflict)
				return
			}
			saved, err := h.UpdateRuntimeConfig(r.Context(), req.RuntimeConfig)
			if errors.Is(err, errNoSuchTier) {
				http.Error(w, say.T("只能选「询问」「自动」或「完全放开」"), http.StatusBadRequest)
				return
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, http.StatusOK, ownerDefaults(saved))
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}
