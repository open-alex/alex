package domain

import (
	"context"
	"time"
)

// SAG2Chunk is a heading-aware chunk (300-600 runes) derived from a Brain Markdown document
// and stored in the rebuildable $ALEX_HOME/hubs/<hub_id>/cache/sag2.db index.
type SAG2Chunk struct {
	ChunkID    string
	TenantID   string
	SpaceID    string
	Path       string
	Category   string
	Title      string
	Heading    string
	Visibility Visibility
	Aliases    string
	Body       string
	Tokens     string
	BM25Score  float64
	UpdatedAt  time.Time
}

// SAG2Hit is one ranked knowledge chunk returned by the modified SAG2 multi-hop search engine.
type SAG2Hit struct {
	Path          string     `json:"path"`
	SpaceID       string     `json:"space_id"`
	Category      string     `json:"category"`
	Title         string     `json:"title"`
	Heading       string     `json:"heading,omitempty"`
	Visibility    Visibility `json:"visibility"`
	Snippet       string     `json:"snippet"`
	BM25Score     float64    `json:"bm25_score"`
	EvidenceScore float64    `json:"evidence_score,omitempty"`
	Hop           int        `json:"hop"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// SAG2SearchResult captures ranked Brain hits along with degradation telemetry and
// Agentic multi-hop hints (RelatedPaths) when operating offline.
type SAG2SearchResult struct {
	Query          string    `json:"query"`
	Level          int       `json:"level"`   // 0=Full(Jev+LLM+BM25), 1=Jev+BM25, 2=LLM+BM25, 3=Local BM25 only
	Backend        string    `json:"backend"` // human-readable active pipeline summary
	Hops           int       `json:"hops"`
	DegradedReason string    `json:"degraded_reason,omitempty"`
	Hits           []SAG2Hit `json:"hits"`
	RelatedPaths   []string  `json:"related_paths,omitempty"`
}

// SAG2Status summarizes the health and size of the derived SAG2 index and upstream breakers.
type SAG2Status struct {
	Available       bool       `json:"available"`
	IndexedDocs     int        `json:"indexed_docs"`
	IndexedChunks   int        `json:"indexed_chunks"`
	LastIndexedAt   *time.Time `json:"last_indexed_at,omitempty"`
	JevBreaker      string     `json:"jev_breaker"` // closed | open | half_open | unconfigured
	LLMBreaker      string     `json:"llm_breaker"` // closed | open | half_open | unconfigured
	DegradationHint string     `json:"degradation_hint"`
}

// SAG2Index is the narrow persistence port implemented by internal/store/sqlite on a separate
// derived SQLite database ($ALEX_HOME/hubs/<hub_id>/cache/sag2.db) so indexing never competes
// with hot operational writes on db/alex.db.
type SAG2Index interface {
	UpsertDocChunks(ctx context.Context, scope AuthScope, docPath string, chunks []SAG2Chunk) error
	DeleteDoc(ctx context.Context, scope AuthScope, docPath string) error
	SearchBM25(ctx context.Context, scope AuthScope, spaceID, query string, vis Visibility, limit int) ([]SAG2Chunk, error)
	Stats(ctx context.Context, scope AuthScope) (docs int, chunks int, lastUpdated time.Time, err error)
	ReplaceTenantChunks(ctx context.Context, scope AuthScope, chunks []SAG2Chunk) error
	ResetTenant(ctx context.Context, scope AuthScope) error
	Close() error
}
