package sqlite

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// UpsertDocGraph atomically replaces the derived graph node and outgoing edges for (tenant_id, docPath).
func (s *SAG2Store) UpsertDocGraph(ctx context.Context, scope domain.AuthScope, docPath string, node *domain.SAG2GraphNode, edges []domain.SAG2GraphEdge) error {
	if s == nil || s.db == nil {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sag2.upsert_graph.begin: %w", err)
	}
	defer func() {
		if tx != nil {
			if rbErr := tx.Rollback(); rbErr != nil {
				return
			}
		}
	}()

	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_edges WHERE tenant_id = ? AND doc_path = ?`, scope.TenantID, docPath); err != nil {
		return fmt.Errorf("sag2.upsert_graph.clear_edges: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_nodes WHERE tenant_id = ? AND path = ?`, scope.TenantID, docPath); err != nil {
		return fmt.Errorf("sag2.upsert_graph.clear_nodes: %w", err)
	}
	if node != nil && strings.TrimSpace(node.EntityID) != "" {
		if err := insertGraphNodeTx(ctx, tx, scope.TenantID, *node); err != nil {
			return err
		}
	}
	for _, e := range edges {
		if err := insertGraphEdgeTx(ctx, tx, scope.TenantID, docPath, e); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sag2.upsert_graph.commit: %w", err)
	}
	tx = nil
	return nil
}

// ReplaceTenantGraph atomically swaps all derived graph nodes and edges for scope.TenantID.
func (s *SAG2Store) ReplaceTenantGraph(ctx context.Context, scope domain.AuthScope, nodes []domain.SAG2GraphNode, edges []domain.SAG2GraphEdge) error {
	if s == nil || s.db == nil {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("sag2.replace_graph.begin: %w", err)
	}
	defer func() {
		if tx != nil {
			if rbErr := tx.Rollback(); rbErr != nil {
				return
			}
		}
	}()

	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_edges WHERE tenant_id = ?`, scope.TenantID); err != nil {
		return fmt.Errorf("sag2.replace_graph.clear_edges: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sag2_nodes WHERE tenant_id = ?`, scope.TenantID); err != nil {
		return fmt.Errorf("sag2.replace_graph.clear_nodes: %w", err)
	}
	for _, n := range nodes {
		if strings.TrimSpace(n.EntityID) == "" || strings.TrimSpace(n.Path) == "" {
			continue
		}
		if err := insertGraphNodeTx(ctx, tx, scope.TenantID, n); err != nil {
			return err
		}
	}
	for _, e := range edges {
		docPath := strings.TrimSpace(e.DocPath)
		if docPath == "" {
			docPath = e.SrcID
		}
		if err := insertGraphEdgeTx(ctx, tx, scope.TenantID, docPath, e); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("sag2.replace_graph.commit: %w", err)
	}
	tx = nil
	return nil
}

func insertGraphNodeTx(ctx context.Context, tx *sql.Tx, tenantID string, n domain.SAG2GraphNode) error {
	tagsJSON := "[]"
	if len(n.Tags) > 0 {
		if raw, err := json.Marshal(n.Tags); err == nil {
			tagsJSON = string(raw)
		}
	}
	updatedAt := n.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT OR REPLACE INTO sag2_nodes(tenant_id, space_id, path, entity_id, entity_type, title, tags_json, revision, visibility, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, tenantID, n.SpaceID, n.Path, strings.ToLower(strings.TrimSpace(n.EntityID)), n.EntityType, n.Title, tagsJSON, n.Revision, string(n.Visibility), updatedAt.UTC().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("sag2.insert_node(%s): %w", n.Path, err)
	}
	return nil
}

func insertGraphEdgeTx(ctx context.Context, tx *sql.Tx, tenantID, docPath string, e domain.SAG2GraphEdge) error {
	src := strings.ToLower(strings.TrimSpace(e.SrcID))
	dst := strings.ToLower(strings.TrimSpace(e.DstID))
	rel := strings.ToLower(strings.TrimSpace(e.RelType))
	if src == "" || dst == "" || rel == "" {
		return nil
	}
	updatedAt := e.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	conf := e.Confidence
	if conf <= 0 {
		conf = 1.0
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT OR REPLACE INTO sag2_edges(tenant_id, space_id, doc_path, src_id, rel_type, dst_id, source, confidence, evidence, visibility, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, tenantID, e.SpaceID, docPath, src, rel, dst, e.Source, conf, e.Evidence, string(e.Visibility), updatedAt.UTC().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("sag2.insert_edge(%s->%s): %w", src, dst, err)
	}
	return nil
}

// LookupNodesByPaths resolves visible graph nodes for a set of Brain document paths.
func (s *SAG2Store) LookupNodesByPaths(ctx context.Context, scope domain.AuthScope, spaceID string, paths []string, vis domain.Visibility) ([]domain.SAG2GraphNode, error) {
	if s == nil || s.db == nil || len(paths) == 0 {
		return nil, nil
	}
	visList := allowedVisibilities(vis)
	if len(visList) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(paths)+len(visList)+2)
	args = append(args, scope.TenantID)
	pathPH := make([]string, 0, len(paths))
	for _, p := range paths {
		if clean := strings.TrimSpace(p); clean != "" {
			pathPH = append(pathPH, "?")
			args = append(args, clean)
		}
	}
	if len(pathPH) == 0 {
		return nil, nil
	}
	visPH := make([]string, 0, len(visList))
	for _, v := range visList {
		visPH = append(visPH, "?")
		args = append(args, string(v))
	}
	spaceClause := ""
	if cleanSpace := strings.TrimSpace(spaceID); cleanSpace != "" {
		spaceClause = " AND (space_id = ? OR space_id = 'shared')"
		args = append(args, cleanSpace)
	}
	query := fmt.Sprintf(`
		SELECT tenant_id, space_id, path, entity_id, entity_type, title, tags_json, revision, visibility, updated_at
		FROM sag2_nodes
		WHERE tenant_id = ?
		  AND path IN (%s)
		  AND visibility IN (%s)%s
	`, strings.Join(pathPH, ","), strings.Join(visPH, ","), spaceClause)
	return s.scanGraphNodes(ctx, query, args...)
}

// LookupChunksByPaths fetches the leading chunk(s) for a bounded list of Brain document paths
// under strict tenant, space_id (+ shared), and visibility filtering (used by graph Hop-2 expansion).
func (s *SAG2Store) LookupChunksByPaths(ctx context.Context, scope domain.AuthScope, spaceID string, paths []string, vis domain.Visibility, limit int) ([]domain.SAG2Chunk, error) {
	if s == nil || s.db == nil || len(paths) == 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 30 {
		limit = 6
	}
	visList := allowedVisibilities(vis)
	if len(visList) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(paths)+len(visList)+3)
	args = append(args, scope.TenantID)
	pathPH := make([]string, 0, len(paths))
	for _, p := range paths {
		if clean := strings.TrimSpace(p); clean != "" {
			pathPH = append(pathPH, "?")
			args = append(args, clean)
		}
	}
	if len(pathPH) == 0 {
		return nil, nil
	}
	visPH := make([]string, 0, len(visList))
	for _, v := range visList {
		visPH = append(visPH, "?")
		args = append(args, string(v))
	}
	spaceClause := ""
	if cleanSpace := strings.TrimSpace(spaceID); cleanSpace != "" {
		spaceClause = " AND (space_id = ? OR space_id = 'shared')"
		args = append(args, cleanSpace)
	}
	args = append(args, limit)
	query := fmt.Sprintf(`
		SELECT chunk_id, tenant_id, space_id, path, category, title, heading, visibility, aliases, body, updated_at
		FROM sag2_chunks
		WHERE tenant_id = ?
		  AND path IN (%s)
		  AND visibility IN (%s)%s
		ORDER BY chunk_id ASC
		LIMIT ?
	`, strings.Join(pathPH, ","), strings.Join(visPH, ","), spaceClause)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("sag2.lookup_chunks_by_paths: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			return
		}
	}()
	out := make([]domain.SAG2Chunk, 0, limit)
	for rows.Next() {
		var (
			c          domain.SAG2Chunk
			visRaw     string
			updatedRaw string
		)
		if err := rows.Scan(
			&c.ChunkID, &c.TenantID, &c.SpaceID, &c.Path, &c.Category, &c.Title, &c.Heading,
			&visRaw, &c.Aliases, &c.Body, &updatedRaw,
		); err != nil {
			return nil, fmt.Errorf("sag2.lookup_chunks_by_paths.scan: %w", err)
		}
		c.Visibility = domain.Visibility(visRaw)
		if ts, parseErr := time.Parse(time.RFC3339, updatedRaw); parseErr == nil {
			c.UpdatedAt = ts
		}
		c.BM25Score = 1.0
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sag2.lookup_chunks_by_paths.rows: %w", err)
	}
	return out, nil
}

// QueryGraphNeighbors traverses 1-2 hops from q.EntityID over sag2_nodes & sag2_edges under
// strict tenant_id, space_id (+ shared), and visibility ceiling isolation.
func (s *SAG2Store) QueryGraphNeighbors(ctx context.Context, scope domain.AuthScope, q domain.SAG2GraphQuery) (domain.SAG2GraphSubgraph, error) {
	rootID := strings.ToLower(strings.TrimSpace(q.EntityID))
	depth := q.Depth
	if depth <= 0 {
		depth = 1
	}
	if depth > 2 {
		depth = 2
	}
	direction := strings.ToLower(strings.TrimSpace(q.Direction))
	if direction != "in" && direction != "out" {
		direction = "both"
	}
	res := domain.SAG2GraphSubgraph{
		RootID:  rootID,
		SpaceID: strings.TrimSpace(q.SpaceID),
		Depth:   depth,
		Nodes:   []domain.SAG2GraphNode{},
		Edges:   []domain.SAG2GraphEdge{},
	}
	if s == nil || s.db == nil || rootID == "" {
		return res, nil
	}
	visList := allowedVisibilities(q.Visibility)
	if len(visList) == 0 {
		return res, nil
	}

	frontier := []string{rootID}
	visitedEntities := map[string]struct{}{rootID: {}}
	edgeSeen := make(map[string]struct{})
	collectedEdges := make([]domain.SAG2GraphEdge, 0, 16)

	for hop := 0; hop < depth && len(frontier) > 0; hop++ {
		hopEdges, err := s.queryEdgesForFrontier(ctx, scope.TenantID, q.SpaceID, frontier, direction, q.RelTypes, visList)
		if err != nil {
			return res, err
		}
		nextFrontier := make([]string, 0, len(hopEdges))
		for _, e := range hopEdges {
			key := e.SrcID + "|" + e.RelType + "|" + e.DstID + "|" + e.Source
			if _, dup := edgeSeen[key]; dup {
				continue
			}
			edgeSeen[key] = struct{}{}
			collectedEdges = append(collectedEdges, e)
			for _, endpoint := range []string{e.SrcID, e.DstID} {
				if _, seen := visitedEntities[endpoint]; !seen {
					visitedEntities[endpoint] = struct{}{}
					nextFrontier = append(nextFrontier, endpoint)
				}
			}
		}
		frontier = nextFrontier
	}

	entityList := make([]string, 0, len(visitedEntities))
	for eid := range visitedEntities {
		entityList = append(entityList, eid)
	}
	slices.Sort(entityList)

	visibleNodes, err := s.lookupNodesByEntityIDs(ctx, scope.TenantID, q.SpaceID, entityList, visList)
	if err != nil {
		return res, err
	}
	visibleSet := make(map[string]struct{}, len(visibleNodes))
	for _, n := range visibleNodes {
		visibleSet[n.EntityID] = struct{}{}
	}
	// Check if any referenced entity exists ONLY as a hidden (more restrictive visibility or foreign space) node;
	// if so, exclude edges pointing to/from that hidden node to guarantee zero metadata leakage.
	allKnownSet, err := s.lookupExistingEntityIDs(ctx, scope.TenantID, entityList)
	if err != nil {
		return res, err
	}
	filteredEdges := make([]domain.SAG2GraphEdge, 0, len(collectedEdges))
	for _, e := range collectedEdges {
		if _, exists := allKnownSet[e.SrcID]; exists {
			if _, visOK := visibleSet[e.SrcID]; !visOK {
				continue
			}
		}
		if _, exists := allKnownSet[e.DstID]; exists {
			if _, visOK := visibleSet[e.DstID]; !visOK {
				continue
			}
		}
		filteredEdges = append(filteredEdges, e)
	}

	res.Nodes = visibleNodes
	res.Edges = filteredEdges
	return res, nil
}

func (s *SAG2Store) queryEdgesForFrontier(
	ctx context.Context,
	tenantID, spaceID string,
	frontier []string,
	direction string,
	relTypes []string,
	visList []domain.Visibility,
) ([]domain.SAG2GraphEdge, error) {
	args := make([]any, 0, len(frontier)*2+len(visList)+len(relTypes)+2)
	args = append(args, tenantID)

	fPH := make([]string, 0, len(frontier))
	for range frontier {
		fPH = append(fPH, "?")
	}
	fIn := strings.Join(fPH, ",")

	var dirClause string
	switch direction {
	case "out":
		dirClause = fmt.Sprintf("src_id IN (%s)", fIn)
		for _, id := range frontier {
			args = append(args, id)
		}
	case "in":
		dirClause = fmt.Sprintf("dst_id IN (%s)", fIn)
		for _, id := range frontier {
			args = append(args, id)
		}
	default:
		dirClause = fmt.Sprintf("(src_id IN (%s) OR dst_id IN (%s))", fIn, fIn)
		for _, id := range frontier {
			args = append(args, id)
		}
		for _, id := range frontier {
			args = append(args, id)
		}
	}

	visPH := make([]string, 0, len(visList))
	for _, v := range visList {
		visPH = append(visPH, "?")
		args = append(args, string(v))
	}

	relClause := ""
	cleanRels := make([]string, 0, len(relTypes))
	for _, rt := range relTypes {
		if c := strings.ToLower(strings.TrimSpace(rt)); c != "" {
			cleanRels = append(cleanRels, c)
		}
	}
	if len(cleanRels) > 0 {
		rPH := make([]string, 0, len(cleanRels))
		for _, rt := range cleanRels {
			rPH = append(rPH, "?")
			args = append(args, rt)
		}
		relClause = fmt.Sprintf(" AND rel_type IN (%s)", strings.Join(rPH, ","))
	}

	spaceClause := ""
	if cleanSpace := strings.TrimSpace(spaceID); cleanSpace != "" {
		spaceClause = " AND (space_id = ? OR space_id = 'shared')"
		args = append(args, cleanSpace)
	}

	query := fmt.Sprintf(`
		SELECT tenant_id, space_id, src_id, rel_type, dst_id, source, confidence, evidence, visibility, updated_at
		FROM sag2_edges
		WHERE tenant_id = ?
		  AND %s
		  AND visibility IN (%s)%s%s
		ORDER BY CASE source WHEN 'deterministic' THEN 0 WHEN 'manual' THEN 1 ELSE 2 END ASC, confidence DESC, src_id ASC, dst_id ASC
		LIMIT 100
	`, dirClause, strings.Join(visPH, ","), relClause, spaceClause)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("sag2.query_edges: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			return
		}
	}()
	out := make([]domain.SAG2GraphEdge, 0, 16)
	for rows.Next() {
		var (
			e          domain.SAG2GraphEdge
			visRaw     string
			updatedRaw string
		)
		if err := rows.Scan(
			&e.TenantID, &e.SpaceID, &e.SrcID, &e.RelType, &e.DstID,
			&e.Source, &e.Confidence, &e.Evidence, &visRaw, &updatedRaw,
		); err != nil {
			return nil, fmt.Errorf("sag2.query_edges.scan: %w", err)
		}
		e.Visibility = domain.Visibility(visRaw)
		if ts, pErr := time.Parse(time.RFC3339, updatedRaw); pErr == nil {
			e.UpdatedAt = ts
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sag2.query_edges.rows: %w", err)
	}
	return out, nil
}

func (s *SAG2Store) lookupNodesByEntityIDs(
	ctx context.Context,
	tenantID, spaceID string,
	entityIDs []string,
	visList []domain.Visibility,
) ([]domain.SAG2GraphNode, error) {
	if len(entityIDs) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(entityIDs)+len(visList)+2)
	args = append(args, tenantID)
	ePH := make([]string, 0, len(entityIDs))
	for _, eid := range entityIDs {
		ePH = append(ePH, "?")
		args = append(args, eid)
	}
	visPH := make([]string, 0, len(visList))
	for _, v := range visList {
		visPH = append(visPH, "?")
		args = append(args, string(v))
	}
	spaceClause := ""
	if cleanSpace := strings.TrimSpace(spaceID); cleanSpace != "" {
		spaceClause = " AND (space_id = ? OR space_id = 'shared')"
		args = append(args, cleanSpace)
	}
	query := fmt.Sprintf(`
		SELECT tenant_id, space_id, path, entity_id, entity_type, title, tags_json, revision, visibility, updated_at
		FROM sag2_nodes
		WHERE tenant_id = ?
		  AND entity_id IN (%s)
		  AND visibility IN (%s)%s
		ORDER BY entity_id ASC
	`, strings.Join(ePH, ","), strings.Join(visPH, ","), spaceClause)
	return s.scanGraphNodes(ctx, query, args...)
}

func (s *SAG2Store) lookupExistingEntityIDs(ctx context.Context, tenantID string, entityIDs []string) (map[string]struct{}, error) {
	out := make(map[string]struct{}, len(entityIDs))
	if len(entityIDs) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(entityIDs)+1)
	args = append(args, tenantID)
	ePH := make([]string, 0, len(entityIDs))
	for _, eid := range entityIDs {
		ePH = append(ePH, "?")
		args = append(args, eid)
	}
	query := fmt.Sprintf(`SELECT DISTINCT entity_id FROM sag2_nodes WHERE tenant_id = ? AND entity_id IN (%s)`, strings.Join(ePH, ","))
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("sag2.lookup_existing_entities: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			return
		}
	}()
	for rows.Next() {
		var eid string
		if err := rows.Scan(&eid); err != nil {
			return nil, fmt.Errorf("sag2.lookup_existing_entities.scan: %w", err)
		}
		out[eid] = struct{}{}
	}
	return out, rows.Err()
}

func (s *SAG2Store) scanGraphNodes(ctx context.Context, query string, args ...any) ([]domain.SAG2GraphNode, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("sag2.scan_nodes: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			return
		}
	}()
	out := make([]domain.SAG2GraphNode, 0, 8)
	for rows.Next() {
		var (
			n          domain.SAG2GraphNode
			tagsJSON   string
			visRaw     string
			updatedRaw string
		)
		if err := rows.Scan(
			&n.TenantID, &n.SpaceID, &n.Path, &n.EntityID, &n.EntityType,
			&n.Title, &tagsJSON, &n.Revision, &visRaw, &updatedRaw,
		); err != nil {
			return nil, fmt.Errorf("sag2.scan_nodes.scan: %w", err)
		}
		if strings.TrimSpace(tagsJSON) != "" {
			if uErr := json.Unmarshal([]byte(tagsJSON), &n.Tags); uErr != nil {
				n.Tags = nil
			}
		}
		n.Visibility = domain.Visibility(visRaw)
		if ts, pErr := time.Parse(time.RFC3339, updatedRaw); pErr == nil {
			n.UpdatedAt = ts
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sag2.scan_nodes.rows: %w", err)
	}
	return out, nil
}
