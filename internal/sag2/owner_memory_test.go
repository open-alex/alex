package sag2

import (
	"path/filepath"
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
