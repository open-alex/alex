package engine

import (
	"context"
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

var reWikiLink = regexp.MustCompile(`\[\[([^\[\]|#]+)(?:[#|][^\[\]]*)?\]\]`)

// ExtractBrainDocGraph converts a Brain Markdown document's frontmatter metadata, typed relations,
// and inline [[wikilink]] references into derived sag2_nodes / sag2_edges records.
func ExtractBrainDocGraph(tenantID string, doc domain.BrainDoc) (*domain.SAG2GraphNode, []domain.SAG2GraphEdge) {
	if isSAG2ExcludedPath(doc.Path) {
		return nil, nil
	}
	entityID := canonicalBrainEntityID(doc)
	if entityID == "" {
		return nil, nil
	}
	entityType := strings.ToLower(strings.TrimSpace(doc.EntityType))
	if entityType == "" {
		entityType = strings.ToLower(strings.TrimSpace(doc.Category))
		if entityType == "" {
			entityType = "document"
		}
	}
	vis := doc.Visibility
	if vis == "" {
		vis = domain.VisibilitySpace
	}
	node := &domain.SAG2GraphNode{
		TenantID:   tenantID,
		SpaceID:    doc.SpaceID,
		EntityID:   entityID,
		EntityType: entityType,
		Path:       doc.Path,
		Title:      doc.Title,
		Tags:       doc.Tags,
		Revision:   doc.Revision,
		Visibility: vis,
		UpdatedAt:  doc.UpdatedAt,
	}

	edges := make([]domain.SAG2GraphEdge, 0, len(doc.Relations)+4)
	seen := make(map[string]struct{})
	addEdge := func(relType, dstID, source string, conf float64, evidence string) {
		rt := strings.ToLower(strings.TrimSpace(relType))
		dst := strings.ToLower(strings.TrimSpace(dstID))
		if rt == "" || dst == "" || dst == entityID {
			return
		}
		key := rt + "|" + dst
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		src := strings.ToLower(strings.TrimSpace(source))
		if src == "" {
			src = "manual"
		}
		if conf <= 0 {
			conf = 1.0
		}
		edges = append(edges, domain.SAG2GraphEdge{
			TenantID:   tenantID,
			SpaceID:    doc.SpaceID,
			DocPath:    doc.Path,
			SrcID:      entityID,
			RelType:    rt,
			DstID:      dst,
			Source:     src,
			Confidence: conf,
			Evidence:   strings.TrimSpace(evidence),
			Visibility: vis,
			UpdatedAt:  doc.UpdatedAt,
		})
	}

	// Frontmatter relations obey deterministic > manual > inferred precedence.
	for _, tier := range []string{"deterministic", "manual", "inferred"} {
		for _, r := range doc.Relations {
			src := strings.ToLower(strings.TrimSpace(r.Source))
			if src == "" {
				src = "manual"
			}
			if src != tier {
				continue
			}
			ev := r.Evidence
			if strings.TrimSpace(ev) == "" {
				ev = doc.Path
			}
			addEdge(r.Type, r.Target, src, r.Confidence, ev)
		}
	}

	// Body [[slug]] wikilinks become manual 'references' edges.
	for _, m := range reWikiLink.FindAllStringSubmatch(doc.Body, 40) {
		if len(m) < 2 {
			continue
		}
		target := resolveWikiLinkEntityID(m[1])
		if target != "" {
			addEdge("references", target, "manual", 1.0, doc.Path)
		}
	}

	return node, edges
}

func canonicalBrainEntityID(doc domain.BrainDoc) string {
	if explicit := strings.ToLower(strings.TrimSpace(doc.EntityID)); explicit != "" {
		return explicit
	}
	slug := strings.ToLower(strings.TrimSpace(doc.Slug))
	if slug == "" {
		return ""
	}
	cat := strings.ToLower(strings.TrimSpace(doc.Category))
	switch {
	case cat == "repos":
		repoSlug, docName, hasSlash := strings.Cut(slug, "/")
		if hasSlash && repoSlug != "" {
			if docName == "" || docName == "index" {
				return "repo:" + repoSlug
			}
			return "repo:" + repoSlug + "/" + docName
		}
		return "repo:" + slug
	case strings.HasPrefix(slug, "repo-") && cat == "knowledge":
		return "repo:" + strings.TrimPrefix(slug, "repo-")
	case cat == "projects":
		return "project:" + slug
	case cat == "adrs":
		return "adr:" + slug
	case cat == "postmortems":
		return "postmortem:" + slug
	default:
		return "doc:" + slug
	}
}

func resolveWikiLinkEntityID(raw string) string {
	clean := strings.ToLower(strings.TrimSpace(raw))
	clean = strings.TrimSuffix(clean, ".md")
	if clean == "" {
		return ""
	}
	if strings.Contains(clean, ":") {
		return clean
	}
	if strings.HasPrefix(clean, "repo-") {
		return "repo:" + strings.TrimPrefix(clean, "repo-")
	}
	if strings.HasPrefix(clean, "project-") {
		return "project:" + strings.TrimPrefix(clean, "project-")
	}
	if strings.HasPrefix(clean, "adr-") {
		return "adr:" + clean
	}
	return "doc:" + clean
}

// QueryGraphNeighbors executes a Space- and Visibility-isolated 1-2 hop neighborhood query
// over the derived sag2_nodes and sag2_edges tables.
func (s *Service) QueryGraphNeighbors(ctx context.Context, scope domain.AuthScope, q domain.SAG2GraphQuery) (domain.SAG2GraphSubgraph, error) {
	s.sag2Mu.Lock()
	idx := s.sag2Index
	s.sag2Mu.Unlock()
	if idx == nil {
		return domain.SAG2GraphSubgraph{
			RootID:  strings.ToLower(strings.TrimSpace(q.EntityID)),
			SpaceID: strings.TrimSpace(q.SpaceID),
			Depth:   max(1, min(q.Depth, 2)),
			Nodes:   []domain.SAG2GraphNode{},
			Edges:   []domain.SAG2GraphEdge{},
		}, nil
	}
	return idx.QueryGraphNeighbors(ctx, scope, q)
}

// expandSAG2GraphHop2 follows 1-hop typed relations from top Hop-1 Brain hit documents to fetch
// directly linked upstream/downstream repo profiles, projects, and ADRs under strict visibility isolation.
func (s *Service) expandSAG2GraphHop2(
	ctx context.Context,
	idx domain.SAG2Index,
	scope domain.AuthScope,
	spaceID string,
	vis domain.Visibility,
	topHits []domain.SAG2Hit,
	seenIDs map[string]struct{},
	limit int,
) ([]domain.SAG2Hit, []domain.SAG2Chunk) {
	if idx == nil || len(topHits) == 0 || limit <= 0 {
		return nil, nil
	}
	seedPaths := make([]string, 0, len(topHits))
	seedPathSet := make(map[string]struct{}, len(topHits))
	for _, h := range topHits {
		if _, dup := seedPathSet[h.Path]; dup {
			continue
		}
		seedPathSet[h.Path] = struct{}{}
		seedPaths = append(seedPaths, h.Path)
	}
	seedNodes, err := idx.LookupNodesByPaths(ctx, scope, spaceID, seedPaths, vis)
	if err != nil || len(seedNodes) == 0 {
		return nil, nil
	}

	neighborPaths := make([]string, 0, limit)
	neighborPathSet := make(map[string]struct{})
	for _, sn := range seedNodes {
		sub, gErr := idx.QueryGraphNeighbors(ctx, scope, domain.SAG2GraphQuery{
			SpaceID:    spaceID,
			EntityID:   sn.EntityID,
			Direction:  "both",
			Depth:      1,
			Visibility: vis,
		})
		if gErr != nil {
			continue
		}
		for _, n := range sub.Nodes {
			if n.Path == "" {
				continue
			}
			if _, isSeed := seedPathSet[n.Path]; isSeed {
				continue
			}
			if _, dup := neighborPathSet[n.Path]; dup {
				continue
			}
			neighborPathSet[n.Path] = struct{}{}
			neighborPaths = append(neighborPaths, n.Path)
		}
	}
	if len(neighborPaths) == 0 {
		return nil, nil
	}
	chunks, err := idx.LookupChunksByPaths(ctx, scope, spaceID, neighborPaths, vis, limit)
	if err != nil || len(chunks) == 0 {
		return nil, nil
	}
	hits := make([]domain.SAG2Hit, 0, len(chunks))
	raw := make([]domain.SAG2Chunk, 0, len(chunks))
	for _, c := range chunks {
		if _, exists := seenIDs[c.ChunkID]; exists {
			continue
		}
		seenIDs[c.ChunkID] = struct{}{}
		hits = append(hits, chunkToHit(c, 2))
		raw = append(raw, c)
	}
	return hits, raw
}
