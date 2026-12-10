package sqlite_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func BenchmarkQueryEventsFTS5(b *testing.B) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(b.TempDir(), "bench.db"), obs.NewMetrics())
	if err != nil {
		b.Fatalf("sqlite.Open: %v", err)
	}
	defer func() {
		if cErr := st.Close(); cErr != nil {
			b.Errorf("close store: %v", cErr)
		}
	}()

	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()
	for i := range 250 {
		summary := fmt.Sprintf("event %d normal background log line", i)
		if i%17 == 0 {
			summary = fmt.Sprintf("redis-cluster-01 payment timeout incident #%d", i)
		}
		if err := st.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:    domain.DefaultSpaceID,
			Visibility: domain.VisibilityPrivate,
			Source:     "bench",
			Kind:       "log",
			Summary:    summary,
			OccurredAt: now.Add(time.Duration(i) * time.Millisecond),
		}); err != nil {
			b.Fatalf("AppendEvent: %v", err)
		}
	}

	q := domain.EventQuery{
		SearchText: "redis-cluster-01 timeout",
		Limit:      20,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		hits, err := st.Events().QueryEvents(ctx, scope, q)
		if err != nil || len(hits) == 0 {
			b.Fatalf("QueryEvents: hits=%d err=%v", len(hits), err)
		}
	}
}
