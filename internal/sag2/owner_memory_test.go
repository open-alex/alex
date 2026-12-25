package sag2

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestOwnerMemoryScope(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	idx, err := Open(ctx, filepath.Join(dir, "index.db"), filepath.Join(dir, "knowledge"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	for _, rec := range []struct{ id, agent, kind, trust, status string }{
		{"current", "primary", "memory", "owner", "active"},
		{"superseded", "primary", "memory", "owner", "superseded"},
		{"other", "another", "memory", "owner", "active"},
		{"shared", "shared", "memory", "owner", "active"},
		{"outside", "primary", "memory", "external", "active"},
		{"ordinary", "primary", "doc", "owner", "active"},
	} {
		_, _, err := idx.WriteDoc(ctx, Document{ID: rec.id, AgentID: rec.agent, Kind: rec.kind, TrustOrigin: rec.trust, Status: rec.status, Title: "北极星", Body: "北极星 " + rec.id, VisibilityRank: domain.VisibilityPrivate}, 1)
		if err != nil {
			t.Fatal(err)
		}
	}
	hits, err := idx.OwnerMemories(ctx, "primary", "北极星的情况")
	if err != nil || len(hits) != 1 || !strings.Contains(hits[0], "current") {
		t.Fatalf("wrong scope: %v %v", hits, err)
	}
}

// What the owner said last under a title counts. Both used to be left out, as if he
// had said nothing.
func TestTheLatestOfTwoMemoriesCounts(t *testing.T) {
	ctx := t.Context()
	idx, err := Open(ctx, filepath.Join(t.TempDir(), "index.db"), filepath.Join(t.TempDir(), "knowledge"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	write := func(d Document) {
		t.Helper()
		d.AgentID, d.Kind, d.VisibilityRank = "alex", "memory", max(d.VisibilityRank, domain.VisibilityInternal)
		if _, _, err := idx.WriteDoc(ctx, d, 1); err != nil {
			t.Fatal(err)
		}
	}
	const private = domain.VisibilityPrivate
	want := func(seen int, bodies ...string) {
		t.Helper()
		if seen == private {
			if got, err := idx.OwnerMemories(ctx, "alex", "例会"); err != nil || !slices.Equal(got, bodies) {
				t.Errorf("a conversation is told %q, want %q %v", got, bodies, err)
			}
		}
		found, err := idx.Search(ctx, SearchRequest{AgentID: "alex", Query: "例会", MaxVisibilityRank: seen})
		var got []string
		for _, h := range found.Hits {
			if h.TrustOrigin == domain.TrustDomainOwner {
				got = append(got, h.Snippet)
			}
		}
		if err != nil || !slices.Equal(got, bodies) {
			t.Errorf("a search finds %q, want %q %v", got, bodies, err)
		}
	}
	write(Document{ID: "mem_z", Title: "Alex 例会", Body: "周一开会"})
	write(Document{ID: "mem_y", Title: " alex 例会", Body: "周五开会", VisibilityRank: private})
	want(private, "周五开会")
	want(domain.VisibilityInternal, "周一开会") // and nobody learns of a private one by what is missing
	write(Document{ID: "mem_x", Title: "Alex 例会", Body: "周日开会", TrustOrigin: "external", VisibilityRank: private})
	want(private, "周五开会")
	write(Document{ID: "mem_w", Title: "Alex 例会", Body: "这周改到周三", ValidUntil: "2026-01-01T00:00:00Z", VisibilityRank: private})
	want(private, "周五开会")
	write(Document{ID: "mem_z", Title: "Alex 例会", Body: "周二开会"})
	want(private, "周二开会")
	if _, err := idx.Forget(ctx, "mem_z"); err != nil {
		t.Fatal(err)
	}
	want(private, "周五开会")
}
