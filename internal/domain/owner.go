package domain

import "time"

// Canonical Brain relative paths for L0 Owner Kernel and evolution suggestions.
const (
	OwnerProfileBrainPath     = "me/profile.md"
	OwnerSuggestionsBrainPath = "me/suggestions.json"
)

// OwnerProfile holds the compact, human-editable L0 owner identity kernel stored in
// brain/me/profile.md. Strictly omits low-value job titles and ephemeral timestamps so
// Harness native static projections stay byte-stable for maximum Prefix Prompt Cache hit rate.
type OwnerProfile struct {
	Name             string    `json:"name"`
	Location         string    `json:"location"`
	Timezone         string    `json:"timezone"`
	Preferences      string    `json:"preferences"`
	ActiveProjects   string    `json:"active_projects"`
	DispatchPlaybook string    `json:"dispatch_playbook"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// OwnerSuggestionStatus tracks explicit owner review of candidate L0 profile updates.
type OwnerSuggestionStatus string

// OwnerSuggestionStatus values prevent silent drift of the L0 owner profile.
const (
	OwnerSuggestionPending   OwnerSuggestionStatus = "pending"
	OwnerSuggestionAccepted  OwnerSuggestionStatus = "accepted"
	OwnerSuggestionDismissed OwnerSuggestionStatus = "dismissed"
)

// OwnerProfileSuggestion represents a proposed update to L0 OwnerProfile discovered during
// topic sedimentation; never applied silently until explicitly accepted by the owner.
type OwnerProfileSuggestion struct {
	ID             string                `json:"id"`
	Field          string                `json:"field"` // preferences | active_projects | location | timezone
	ProposedText   string                `json:"proposed_text"`
	Reason         string                `json:"reason"`
	SourceThreadID string                `json:"source_thread_id,omitempty"`
	Status         OwnerSuggestionStatus `json:"status"`
	CreatedAt      time.Time             `json:"created_at"`
	ResolvedAt     *time.Time            `json:"resolved_at,omitempty"`
}
