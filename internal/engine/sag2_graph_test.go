package engine_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestSAG2GraphIndexingTraversalIsolationAndTrueGraphHop2(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := context.Background()
	home, err := fsroot.ResolveHome(dir)
	if err != nil {
		t.Fatalf("resolve home: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("open hub: %v", err)
	}
	defer hubRoot.Close()

	idx, err := sqlite.OpenSAG2(ctx, filepath.Join(dir, "sag2.db"))
	if err != nil {
		t.Fatalf("open sag2: %v", err)
	}
	defer idx.Close()

	brain := fsroot.NewBrainStore(hubRoot)
	eng := engine.NewService(nil, obs.NewMetrics())
	defer eng.Close()
	eng.SetBrainStore(brain)
	eng.SetSAG2Index(idx)
	brain.SetOnWriteHook(func(ctx context.Context, scope domain.AuthScope, doc domain.BrainDoc) {
		_ = eng.IndexBrainDoc(ctx, scope, doc)
	})

	scope := domain.DefaultAuthScope()
	docs := []domain.BrainDoc{
		{
			SpaceID:    "default",
			Category:   "knowledge",
			Slug:       "repo-gateway",
			Title:      "Gateway 仓库画像",
			Visibility: domain.VisibilitySpace,
			EntityID:   "repo:gateway",
			EntityType: "repository",
			Tags:       []string{"go", "http"},
			Relations: []domain.BrainRelation{
				{Type: "depends_on", Target: "repo:auth-core", Source: "deterministic", Evidence: "go.mod"},
				{Type: "calls", Target: "repo:secret-vault", Source: "inferred", Confidence: 0.8, Evidence: "adr-1.md"},
			},
			Body: "Handles ingress traffic for UNIQUE_GATEWAY_TERM_9911 and references [[adr-cache-policy]].\n",
		},
		{
			SpaceID:    "default",
			Category:   "knowledge",
			Slug:       "repo-auth-core",
			Title:      "Auth Core 仓库画像",
			Visibility: domain.VisibilitySpace,
			EntityID:   "repo:auth-core",
			EntityType: "repository",
			Tags:       []string{"go", "oauth"},
			Relations: []domain.BrainRelation{
				{Type: "depends_on", Target: "repo:crypto-lib", Source: "deterministic", Evidence: "go.mod"},
			},
			Body: "Issues OAuth2 tokens and verifies session signatures.\n",
		},
		{
			SpaceID:    "default",
			Category:   "knowledge",
			Slug:       "repo-crypto-lib",
			Title:      "Crypto Lib 仓库画像",
			Visibility: domain.VisibilityExternalSafe,
			EntityID:   "repo:crypto-lib",
			EntityType: "repository",
			Body:       "Pure Go XChaCha20-Poly1305 helper.\n",
		},
		{
			SpaceID:    "default",
			Category:   "adrs",
			Slug:       "adr-cache-policy",
			Title:      "ADR Cache Policy",
			Visibility: domain.VisibilitySpace,
			EntityID:   "adr:adr-cache-policy",
			EntityType: "adr",
			Body:       "Never inject volatile timestamps into static L0 prompts.\n",
		},
		{
			SpaceID:    "default",
			Category:   "knowledge",
			Slug:       "repo-secret-vault",
			Title:      "Private Secret Vault",
			Visibility: domain.VisibilityPrivate,
			EntityID:   "repo:secret-vault",
			EntityType: "repository",
			Body:       "Strictly private key custody service.\n",
		},
		{
			SpaceID:    "work",
			Category:   "knowledge",
			Slug:       "repo-work-only",
			Title:      "Work Only Repo",
			Visibility: domain.VisibilitySpace,
			EntityID:   "repo:work-only",
			EntityType: "repository",
			Relations: []domain.BrainRelation{
				{Type: "depends_on", Target: "repo:gateway", Source: "deterministic", Evidence: "go.mod"},
			},
			Body: "Foreign space repo.\n",
		},
	}
	for _, d := range docs {
		if _, err := brain.WriteDoc(ctx, scope, d); err != nil {
			t.Fatalf("write %s: %v", d.Slug, err)
		}
	}

	// 1. 1-hop query from repo:gateway under Space visibility:
	//    - sees repo:auth-core (depends_on) & adr:adr-cache-policy ([[wikilink]] references)
	//    - MUST NOT see repo:secret-vault (VisibilityPrivate > VisibilitySpace)
	//    - MUST NOT see repo:work-only (foreign Space)
	sub1, err := eng.QueryGraphNeighbors(ctx, scope, domain.SAG2GraphQuery{
		SpaceID:    "default",
		EntityID:   "repo:gateway",
		Direction:  "both",
		Depth:      1,
		Visibility: domain.VisibilitySpace,
	})
	if err != nil {
		t.Fatalf("QueryGraphNeighbors depth=1: %v", err)
	}
	nodeIDs1 := make(map[string]bool, len(sub1.Nodes))
	for _, n := range sub1.Nodes {
		nodeIDs1[n.EntityID] = true
	}
	if !nodeIDs1["repo:gateway"] || !nodeIDs1["repo:auth-core"] || !nodeIDs1["adr:adr-cache-policy"] {
		t.Fatalf("expected gateway, auth-core, and wikilink adr in 1-hop subgraph, got nodes=%+v edges=%+v", sub1.Nodes, sub1.Edges)
	}
	if nodeIDs1["repo:secret-vault"] {
		t.Fatalf("visibility leak: private node appeared in space-visibility graph query")
	}
	if nodeIDs1["repo:work-only"] {
		t.Fatalf("space leak: work space node appeared in default space graph query")
	}
	for _, e := range sub1.Edges {
		if e.DstID == "repo:secret-vault" || e.SrcID == "repo:work-only" {
			t.Fatalf("leak in graph edges: %+v", e)
		}
	}

	// 2. 2-hop outgoing depends_on query reaches repo:crypto-lib!
	sub2, err := eng.QueryGraphNeighbors(ctx, scope, domain.SAG2GraphQuery{
		SpaceID:    "default",
		EntityID:   "repo:gateway",
		RelTypes:   []string{"depends_on"},
		Direction:  "out",
		Depth:      2,
		Visibility: domain.VisibilitySpace,
	})
	if err != nil {
		t.Fatalf("QueryGraphNeighbors depth=2: %v", err)
	}
	foundCrypto := false
	for _, n := range sub2.Nodes {
		if n.EntityID == "repo:crypto-lib" {
			foundCrypto = true
		}
	}
	if !foundCrypto {
		t.Fatalf("expected 2-hop depends_on to reach repo:crypto-lib, got %+v", sub2.Nodes)
	}

	// 3. Full RebuildSAG2Index reconstructs graph cleanly from brain/ Markdown.
	if _, err := eng.RebuildSAG2Index(ctx, scope); err != nil {
		t.Fatalf("RebuildSAG2Index: %v", err)
	}

	// 4. True graph Hop-2 in SearchSAG2: querying UNIQUE_GATEWAY_TERM_9911 (only in gateway)
	//    MUST pull repo-auth-core and adr-cache-policy as Hop-2 hits via graph edges!
	searchRes, err := eng.SearchSAG2(ctx, scope, "default", "UNIQUE_GATEWAY_TERM_9911", domain.VisibilitySpace, 8)
	if err != nil {
		t.Fatalf("SearchSAG2: %v", err)
	}
	if searchRes.Hops != 2 {
		t.Fatalf("expected hops=2 via graph expansion, got hops=%d hits=%+v", searchRes.Hops, searchRes.Hits)
	}
	foundAuthHop2 := false
	for _, h := range searchRes.Hits {
		if strings.HasSuffix(h.Path, "repo-auth-core.md") && h.Hop == 2 {
			foundAuthHop2 = true
		}
		if strings.HasSuffix(h.Path, "repo-secret-vault.md") {
			t.Fatalf("visibility leak in SearchSAG2 graph hop2: %+v", h)
		}
	}
	if !foundAuthHop2 {
		t.Fatalf("expected repo-auth-core.md as Hop-2 graph hit, got %+v", searchRes.Hits)
	}
}
