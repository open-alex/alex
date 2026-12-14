package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/obs"
)

func TestSQLiteA10HubTokenPartialIndexQueryPlanUsesSearch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	st, err := Open(ctx, filepath.Join(t.TempDir(), "a10-plan.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Opus A10 P2-8: verify GetChannelInstanceByHubTokenID's SQL predicate uses the partial index
	// idx_channel_instances_hub_token via SEARCH rather than a full table SCAN.
	rows, err := st.readerSQL.QueryContext(
		ctx,
		`EXPLAIN QUERY PLAN SELECT * FROM channel_instances WHERE tenant_id = ? AND hub_token_id = ? AND hub_token_id <> '' ORDER BY id LIMIT 1`,
		"default", "tok-123",
	)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var details []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if sErr := rows.Scan(&id, &parent, &notused, &detail); sErr != nil {
			t.Fatalf("scan query plan: %v", sErr)
		}
		details = append(details, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows err: %v", err)
	}
	joined := strings.Join(details, " | ")
	if !strings.Contains(joined, "SEARCH") || !strings.Contains(joined, "idx_channel_instances_hub_token") {
		t.Fatalf("expected SEARCH using idx_channel_instances_hub_token, got query plan: %s", joined)
	}
}
