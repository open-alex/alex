package domain

import "time"

// QuotaBucket represents a single rate-limit or subscription quota window
// reported natively by an authorized Harness CLI (e.g. agy 5h/weekly or codex local rate_limits).
type QuotaBucket struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Window            string  `json:"window"`             // "5h" | "weekly" | "primary" | "secondary"
	RemainingFraction float64 `json:"remaining_fraction"` // 0..1; negative when unknown
	UsedPercent       float64 `json:"used_percent"`       // 0..100
	ResetTime         string  `json:"reset_time,omitempty"`
	Description       string  `json:"description,omitempty"`
}

// QuotaGroup groups related model buckets under a provider quota pool (e.g. "Gemini Models").
type QuotaGroup struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Buckets     []QuotaBucket `json:"buckets,omitempty"`
}

// HarnessQuotaSnapshot is the latest subscription quota snapshot sampled on a Node
// via an authorized Harness CLI or local session state.
type HarnessQuotaSnapshot struct {
	HarnessInstanceID string       `json:"harness_instance_id"`
	Kind              string       `json:"kind"`   // "agy" | "codex" | "claude-code" | ...
	Status            string       `json:"status"` // "ok" | "unavailable" | "error"
	PlanType          string       `json:"plan_type,omitempty"`
	ErrorMessage      string       `json:"error_message,omitempty"`
	FetchedAt         time.Time    `json:"fetched_at"`
	Groups            []QuotaGroup `json:"groups,omitempty"`
}
