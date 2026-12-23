package hub

import (
	"context"
	"encoding/json"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// Speak takes up the owner's language, once, before the Hub says anything.
// After that only UpdateRuntimeConfig changes it.
func (h *Hub) Speak(ctx context.Context) {
	say.Use(h.GetRuntimeConfig(ctx).Language)
}

func (h *Hub) UpdateRuntimeConfig(ctx context.Context, cfg domain.RuntimeConfig) (domain.RuntimeConfig, error) {
	pubURL, err := sanitizePublicHubURL(cfg.PublicHubURL)
	if err != nil {
		return domain.RuntimeConfig{}, err
	}
	clean := domain.RuntimeConfig{
		DefaultNode:       normalizeConfigValue(cfg.DefaultNode),
		DefaultHarness:    normalizeConfigValue(cfg.DefaultHarness),
		DefaultModel:      normalizeConfigValue(cfg.DefaultModel),
		DefaultEffort:     normalizeConfigValue(cfg.DefaultEffort),
		DefaultPermission: normalizeConfigValue(cfg.DefaultPermission),
		PublicHubURL:      pubURL,
	}
	if cfg.Language == "en" {
		clean.Language = "en"
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return domain.RuntimeConfig{}, err
	}
	if err := h.store.SetSystemState(ctx, runtimeConfigKey, string(b)); err != nil {
		return domain.RuntimeConfig{}, err
	}
	h.mu.Lock()
	h.publicHubURL = pubURL
	h.mu.Unlock()
	say.Use(clean.Language)
	h.bus.Publish("config.updated", clean)
	return clean, nil
}
