package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	sag2BreakerThreshold = 3
	sag2BreakerCooldown  = 120 * time.Second
	sag2MinChunkRunes    = 300
	sag2MaxChunkRunes    = 600
	sag2Hop1TopK         = 8
	sag2Hop2TopK         = 6
)

type sag2CircuitBreaker struct {
	failures  int
	openUntil time.Time
}

func (cb *sag2CircuitBreaker) allow(now time.Time) bool {
	if cb.openUntil.IsZero() {
		return true
	}
	return !now.Before(cb.openUntil)
}

func (cb *sag2CircuitBreaker) state(now time.Time, configured bool) string {
	if !configured {
		return "unconfigured"
	}
	if cb.openUntil.IsZero() {
		return "closed"
	}
	if now.Before(cb.openUntil) {
		return "open"
	}
	return "half_open"
}

func (cb *sag2CircuitBreaker) recordSuccess() {
	cb.failures = 0
	cb.openUntil = time.Time{}
}

func (cb *sag2CircuitBreaker) recordFailure(now time.Time) {
	cb.failures++
	if cb.failures >= sag2BreakerThreshold {
		cb.openUntil = now.Add(sag2BreakerCooldown)
	}
}

// SetSAG2Index binds the rebuildable derived SQLite SAG2 index ($ALEX_HOME/hubs/<id>/cache/sag2.db).
func (s *Service) SetSAG2Index(idx domain.SAG2Index) {
	s.sag2Mu.Lock()
	s.sag2Index = idx
	s.sag2Mu.Unlock()
}

// SetSAG2Providers injects optional EvidenceScorer (Jev) and KnowledgeLLMHelper (Flash Lite / local)
// overrides — primarily for deterministic testing; in production they resolve dynamically from TriageConfig.
func (s *Service) SetSAG2Providers(scorer EvidenceScorer, helper KnowledgeLLMHelper) {
	s.sag2Mu.Lock()
	s.sag2Scorer = scorer
	s.sag2LLM = helper
	s.sag2Mu.Unlock()
}

func (s *Service) resolveSAG2Providers(ctx context.Context, scope domain.AuthScope) (EvidenceScorer, KnowledgeLLMHelper, bool, bool) {
	s.sag2Mu.Lock()
	explicitScorer := s.sag2Scorer
	explicitLLM := s.sag2LLM
	s.sag2Mu.Unlock()

	if explicitScorer != nil || explicitLLM != nil {
		return explicitScorer, explicitLLM, explicitScorer != nil, explicitLLM != nil
	}

	s.triageMu.RLock()
	cfg := s.triageCfg
	s.triageMu.RUnlock()

	mode := cfg.Mode
	if mode == "" {
		mode = domain.TriageModeAuto
	}
	if mode == domain.TriageModeOff {
		return nil, nil, false, false
	}

	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	var scorer EvidenceScorer
	var helper KnowledgeLLMHelper

	if mode != domain.TriageModeLocalOnly && s.secretStore != nil {
		if rawKey, err := s.secretStore.ResolveSecret(ctx, scope, TriageSecretSpace, SecretNameJevAPIKey); err == nil {
			key := strings.TrimSpace(string(rawKey))
			clear(rawKey)
			if key != "" {
				scorer = &JevClassifier{
					Endpoint: cfg.JevURL,
					Model:    cfg.JevModel,
					APIKey:   key,
					Client:   newShortHTTPClient(timeout),
				}
			}
		}
	}

	if strings.TrimSpace(cfg.LocalURL) != "" && strings.TrimSpace(cfg.LocalModel) != "" {
		var localKey string
		if s.secretStore != nil {
			if rawKey, err := s.secretStore.ResolveSecret(ctx, scope, TriageSecretSpace, SecretNameLocalLLMAPIKey); err == nil {
				localKey = strings.TrimSpace(string(rawKey))
				clear(rawKey)
			}
		}
		helper = &OpenAICompatClient{
			Endpoint: cfg.LocalURL,
			Model:    cfg.LocalModel,
			APIKey:   localKey,
			Client:   newShortHTTPClient(timeout + 2*time.Second),
		}
	}
	return scorer, helper, scorer != nil, helper != nil
}

// isSAG2ExcludedPath keeps internal persona files, channel operating masks, and structured JSON
// queues out of knowledge retrieval so search candidates contain genuine knowledge documents only.
func isSAG2ExcludedPath(rawPath string) bool {
	clean := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(rawPath), "/"))
	if clean == "" || strings.HasSuffix(clean, ".json") {
		return true
	}
	return strings.HasPrefix(clean, "agents/") ||
		strings.HasPrefix(clean, "masks/") ||
		clean == strings.ToLower(domain.OwnerSuggestionsBrainPath)
}

// IndexBrainDoc incrementally chunks and upserts one Brain Markdown document into sag2.db.
func (s *Service) IndexBrainDoc(ctx context.Context, scope domain.AuthScope, doc domain.BrainDoc) error {
	s.sag2WriteMu.Lock()
	defer s.sag2WriteMu.Unlock()

	s.sag2Mu.Lock()
	idx := s.sag2Index
	s.sag2Mu.Unlock()
	if idx == nil {
		return nil
	}
	if isSAG2ExcludedPath(doc.Path) {
		return nil
	}
	chunks := ChunkBrainMarkdown(scope.TenantID, doc)
	if err := idx.UpsertDocChunks(ctx, scope, doc.Path, chunks); err != nil {
		return err
	}
	node, edges := ExtractBrainDocGraph(scope.TenantID, doc)
	return idx.UpsertDocGraph(ctx, scope, doc.Path, node, edges)
}

// RebuildSAG2Index atomically snapshots brain/ Markdown files and replaces the tenant's derived
// SAG2 FTS5 index inside a single transaction so concurrent readers never observe an empty index.
func (s *Service) RebuildSAG2Index(ctx context.Context, scope domain.AuthScope) (domain.SAG2Status, error) {
	s.sag2WriteMu.Lock()
	s.sag2Mu.Lock()
	idx := s.sag2Index
	s.sag2Mu.Unlock()
	if idx == nil || s.brain == nil {
		s.sag2WriteMu.Unlock()
		return s.GetSAG2Status(ctx, scope)
	}
	docs, err := s.brain.ListDocs(ctx, scope, "", domain.VisibilityPrivate)
	if err != nil {
		s.sag2WriteMu.Unlock()
		return domain.SAG2Status{}, fmt.Errorf("sag2.rebuild.list_docs: %w", err)
	}
	allChunks := make([]domain.SAG2Chunk, 0, len(docs)*2)
	allNodes := make([]domain.SAG2GraphNode, 0, len(docs))
	allEdges := make([]domain.SAG2GraphEdge, 0, len(docs)*2)
	for _, doc := range docs {
		if isSAG2ExcludedPath(doc.Path) {
			continue
		}
		allChunks = append(allChunks, ChunkBrainMarkdown(scope.TenantID, doc)...)
		if node, edges := ExtractBrainDocGraph(scope.TenantID, doc); node != nil {
			allNodes = append(allNodes, *node)
			allEdges = append(allEdges, edges...)
		}
	}
	if err := idx.ReplaceTenantChunks(ctx, scope, allChunks); err != nil {
		s.sag2WriteMu.Unlock()
		return domain.SAG2Status{}, fmt.Errorf("sag2.rebuild.replace: %w", err)
	}
	if err := idx.ReplaceTenantGraph(ctx, scope, allNodes, allEdges); err != nil {
		s.sag2WriteMu.Unlock()
		return domain.SAG2Status{}, fmt.Errorf("sag2.rebuild.replace_graph: %w", err)
	}
	s.sag2WriteMu.Unlock()
	return s.GetSAG2Status(ctx, scope)
}

// GetSAG2Status reports derived SAG2 index stats and circuit breaker health for Jev / Flash Lite.
func (s *Service) GetSAG2Status(ctx context.Context, scope domain.AuthScope) (domain.SAG2Status, error) {
	_, _, jevCfg, llmCfg := s.resolveSAG2Providers(ctx, scope)
	now := s.now()

	s.sag2Mu.Lock()
	idx := s.sag2Index
	jevState := s.sag2JevCB.state(now, jevCfg)
	llmState := s.sag2LLMCB.state(now, llmCfg)
	s.sag2Mu.Unlock()

	st := domain.SAG2Status{
		Available:  idx != nil,
		JevBreaker: jevState,
		LLMBreaker: llmState,
	}
	switch {
	case jevState == "closed" && llmState == "closed":
		st.DegradationHint = "Level 0 · 全能模式（CJK BM25 + Jev 并行证据评估 + 快速模型查询改写）"
	case jevState == "closed":
		st.DegradationHint = "Level 1 · Jev 证据精排 + 本地 CJK BM25（无查询改写）"
	case llmState == "closed":
		st.DegradationHint = "Level 2 · 快速模型改写 + 本地 CJK BM25（Jev 降级）"
	default:
		st.DegradationHint = "Level 3 · 0ms 纯本地 CJK BM25 + Agentic 多跳（零外部模型依赖）"
	}
	if idx == nil {
		return st, nil
	}
	docs, chunks, lastUpdated, err := idx.Stats(ctx, scope)
	if err != nil {
		return st, err
	}
	st.IndexedDocs = docs
	st.IndexedChunks = chunks
	if !lastUpdated.IsZero() {
		ts := lastUpdated
		st.LastIndexedAt = &ts
	}
	return st, nil
}

// SearchSAG2 executes modified SAG2 multi-hop knowledge retrieval with hard Space & Visibility
// isolation, <= 2 hops, short circuit breakers, and 4-level deterministic degradation down to
// 0ms pure-local CJK BM25 + Agentic related_paths hints.
func (s *Service) SearchSAG2(ctx context.Context, scope domain.AuthScope, spaceID, query string, vis domain.Visibility, limit int) (domain.SAG2SearchResult, error) {
	cleanQuery := strings.TrimSpace(query)
	if limit <= 0 || limit > 30 {
		limit = 8
	}
	res := domain.SAG2SearchResult{
		Query: cleanQuery,
		Level: 3,
		Hops:  1,
		Hits:  []domain.SAG2Hit{},
	}
	if cleanQuery == "" {
		res.Backend = "local_bm25"
		return res, nil
	}

	s.sag2Mu.Lock()
	idx := s.sag2Index
	s.sag2Mu.Unlock()

	// Fallback cleanly to BrainStore linear scan if sag2.db is not initialized.
	if idx == nil {
		if s.brain == nil {
			res.Backend = "unavailable"
			return res, nil
		}
		hits, err := s.brain.SearchDocs(ctx, scope, spaceID, cleanQuery, vis, limit)
		if err != nil {
			return res, err
		}
		res.Backend = "brain_linear_fallback"
		res.DegradedReason = "sag2 index not initialized"
		for _, h := range hits {
			res.Hits = append(res.Hits, domain.SAG2Hit{
				Path:       h.Path,
				SpaceID:    h.SpaceID,
				Category:   h.Category,
				Title:      h.Title,
				Visibility: h.Visibility,
				Snippet:    h.Snippet,
				BM25Score:  float64(h.Score),
				Hop:        1,
				UpdatedAt:  h.UpdatedAt,
			})
		}
		res.RelatedPaths = uniqueHitPaths(res.Hits)
		return res, nil
	}

	scorer, llmHelper, jevConfigured, llmConfigured := s.resolveSAG2Providers(ctx, scope)
	now := s.now()

	s.sag2Mu.Lock()
	jevAllowed := jevConfigured && s.sag2JevCB.allow(now)
	llmAllowed := llmConfigured && s.sag2LLMCB.allow(now)
	s.sag2Mu.Unlock()

	var degradedNotes []string
	if jevConfigured && !jevAllowed {
		degradedNotes = append(degradedNotes, "jev circuit open")
	}
	if llmConfigured && !llmAllowed {
		degradedNotes = append(degradedNotes, "llm circuit open")
	}

	// --- Hop 1: pure-local CJK BM25 ---
	hop1Chunks, err := idx.SearchBM25(ctx, scope, spaceID, cleanQuery, vis, sag2Hop1TopK)
	if err != nil {
		return res, fmt.Errorf("sag2.hop1_bm25: %w", err)
	}
	seenIDs := make(map[string]struct{}, len(hop1Chunks)+8)
	candidates := make([]domain.SAG2Hit, 0, len(hop1Chunks)+8)
	for _, c := range hop1Chunks {
		seenIDs[c.ChunkID] = struct{}{}
		candidates = append(candidates, chunkToHit(c, 1))
	}

	// On-demand fast-model Query Rewrite ONLY when Hop-1 BM25 hits are sparse (< 2 hits or weak top score).
	usedLLM := false
	weakHop1 := len(candidates) < 2 || (len(candidates) > 0 && candidates[0].BM25Score < 1.2)
	if weakHop1 && llmAllowed && llmHelper != nil {
		rewritten, rErr := llmHelper.ExpandSearchQueries(ctx, cleanQuery)
		if rErr != nil {
			s.sag2Mu.Lock()
			s.sag2LLMCB.recordFailure(s.now())
			s.sag2Mu.Unlock()
			obs.Logger(ctx).Warn("sag2 llm query rewrite failed; degrading", "err", rErr)
			degradedNotes = append(degradedNotes, "llm rewrite failed")
			llmAllowed = false
		} else {
			s.sag2Mu.Lock()
			s.sag2LLMCB.recordSuccess()
			s.sag2Mu.Unlock()
			usedLLM = true
			if len(rewritten) > 0 {
				expandedQuery := strings.Join(rewritten, " ")
				if extra, eErr := idx.SearchBM25(ctx, scope, spaceID, expandedQuery, vis, sag2Hop1TopK); eErr == nil {
					for _, c := range extra {
						if _, exists := seenIDs[c.ChunkID]; exists {
							continue
						}
						seenIDs[c.ChunkID] = struct{}{}
						candidates = append(candidates, chunkToHit(c, 1))
					}
				}
			}
		}
	}

	// Parallel Jev Evidence Scoring over Hop-1 candidates.
	usedJev := false
	if len(candidates) > 0 && jevAllowed && scorer != nil {
		if scored, ok := s.scoreWithJev(ctx, scorer, cleanQuery, candidates, hop1Chunks); ok {
			usedJev = true
			candidates = scored
		} else {
			degradedNotes = append(degradedNotes, "jev scoring failed")
			jevAllowed = false
		}
	}

	sortSAG2Hits(candidates)

	// --- Hop 2 (hard cap <= 2 hops): prefer true graph neighbor expansion, supplemented by salient term expansion ---
	if len(candidates) > 0 {
		seedHits := candidates[:min(len(candidates), 3)]
		var (
			hop2Hits []domain.SAG2Hit
			hop2Raw  []domain.SAG2Chunk
		)
		graphHits, graphRaw := s.expandSAG2GraphHop2(ctx, idx, scope, spaceID, vis, seedHits, seenIDs, sag2Hop2TopK)
		hop2Hits = append(hop2Hits, graphHits...)
		hop2Raw = append(hop2Raw, graphRaw...)

		if rem := sag2Hop2TopK - len(hop2Hits); rem > 0 {
			hop2Terms := extractHop2QueryTerms(cleanQuery, seedHits)
			if hop2Terms != "" {
				if termRaw, hErr := idx.SearchBM25(ctx, scope, spaceID, hop2Terms, vis, rem); hErr == nil {
					for _, c := range termRaw {
						if _, exists := seenIDs[c.ChunkID]; exists {
							continue
						}
						seenIDs[c.ChunkID] = struct{}{}
						hop2Hits = append(hop2Hits, chunkToHit(c, 2))
						hop2Raw = append(hop2Raw, c)
					}
				}
			}
		}
		if len(hop2Hits) > 0 {
			res.Hops = 2
			if jevAllowed && scorer != nil {
				if scored2, ok := s.scoreWithJev(ctx, scorer, cleanQuery, hop2Hits, hop2Raw); ok {
					usedJev = true
					hop2Hits = scored2
				} else {
					degradedNotes = append(degradedNotes, "jev hop2 failed")
				}
			}
			candidates = append(candidates, hop2Hits...)
			sortSAG2Hits(candidates)
		}
	}

	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	res.Hits = candidates
	res.RelatedPaths = uniqueHitPaths(candidates)

	switch {
	case usedJev && (usedLLM || llmAllowed):
		res.Level = 0
		res.Backend = "sag2_full (jev+llm+bm25)"
	case usedJev:
		res.Level = 1
		res.Backend = "sag2_jev (jev+bm25)"
	case usedLLM:
		res.Level = 2
		res.Backend = "sag2_llm_bm25 (llm+bm25)"
	default:
		res.Level = 3
		res.Backend = "sag2_local_bm25 (0ms offline)"
	}
	if len(degradedNotes) > 0 {
		res.DegradedReason = strings.Join(degradedNotes, "; ")
	}
	return res, nil
}

func (s *Service) scoreWithJev(ctx context.Context, scorer EvidenceScorer, query string, hits []domain.SAG2Hit, rawChunks []domain.SAG2Chunk) ([]domain.SAG2Hit, bool) {
	evCands := make([]EvidenceCandidate, 0, len(hits))
	for i, h := range hits {
		id := fmt.Sprintf("h%d", i)
		snippet := h.Snippet
		if i < len(rawChunks) && rawChunks[i].Body != "" {
			snippet = rawChunks[i].Body
		}
		evCands = append(evCands, EvidenceCandidate{
			ID:      id,
			Title:   h.Title,
			Heading: h.Heading,
			Snippet: snippet,
		})
	}
	scores, err := scorer.ScoreEvidence(ctx, query, evCands)
	if err != nil {
		s.sag2Mu.Lock()
		s.sag2JevCB.recordFailure(s.now())
		s.sag2Mu.Unlock()
		obs.Logger(ctx).Warn("sag2 jev evidence scoring failed; degrading", "candidates", len(evCands), "err", err)
		return hits, false
	}
	s.sag2Mu.Lock()
	s.sag2JevCB.recordSuccess()
	s.sag2Mu.Unlock()

	out := slices.Clone(hits)
	for i := range out {
		if sc, ok := scores[fmt.Sprintf("h%d", i)]; ok {
			out[i].EvidenceScore = sc
		}
	}
	return out, true
}

func sortSAG2Hits(hits []domain.SAG2Hit) {
	slices.SortFunc(hits, func(a, b domain.SAG2Hit) int {
		sa := combinedSAG2Score(a)
		sb := combinedSAG2Score(b)
		if sa > sb {
			return -1
		}
		if sa < sb {
			return 1
		}
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		if a.UpdatedAt.Before(b.UpdatedAt) {
			return 1
		}
		return strings.Compare(a.Path, b.Path)
	})
}

func combinedSAG2Score(h domain.SAG2Hit) float64 {
	if h.EvidenceScore > 0 {
		// Calibrated Jev evidence probability (0..1) dominates, with BM25 as tie-breaker.
		return h.EvidenceScore*10.0 + min(h.BM25Score, 5.0)*0.2
	}
	return h.BM25Score
}

func chunkToHit(c domain.SAG2Chunk, hop int) domain.SAG2Hit {
	return domain.SAG2Hit{
		Path:       c.Path,
		SpaceID:    c.SpaceID,
		Category:   c.Category,
		Title:      c.Title,
		Heading:    c.Heading,
		Visibility: c.Visibility,
		Snippet:    truncateRunes(strings.ReplaceAll(strings.TrimSpace(c.Body), "\n", " "), 260),
		BM25Score:  c.BM25Score,
		Hop:        hop,
		UpdatedAt:  c.UpdatedAt,
	}
}

func uniqueHitPaths(hits []domain.SAG2Hit) []string {
	seen := make(map[string]struct{}, len(hits))
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		if h.Path == "" {
			continue
		}
		if _, ok := seen[h.Path]; ok {
			continue
		}
		seen[h.Path] = struct{}{}
		out = append(out, h.Path)
	}
	return out
}

func extractHop2QueryTerms(origQuery string, topHits []domain.SAG2Hit) string {
	origLow := strings.ToLower(origQuery)
	var terms []string
	addIfNew := func(candidate string) {
		c := strings.TrimSpace(candidate)
		if len([]rune(c)) < 2 {
			return
		}
		if strings.Contains(origLow, strings.ToLower(c)) {
			return
		}
		if !slices.Contains(terms, c) {
			terms = append(terms, c)
		}
	}
	for _, hit := range topHits {
		// Prioritize backticked concrete identifiers/hostnames/entities first.
		snippet := hit.Snippet
		for len(terms) < 4 {
			start := strings.IndexByte(snippet, '`')
			if start < 0 {
				break
			}
			rest := snippet[start+1:]
			end := strings.IndexByte(rest, '`')
			if end < 0 {
				break
			}
			addIfNew(rest[:end])
			snippet = rest[end+1:]
		}
	}
	if len(terms) < 4 && len(topHits) > 0 {
		if topHits[0].Heading != "" {
			addIfNew(topHits[0].Heading)
		}
		if topHits[0].Title != "" {
			addIfNew(topHits[0].Title)
		}
	}
	if len(terms) == 0 {
		return ""
	}
	return strings.Join(terms, " ")
}

// ChunkBrainMarkdown splits a Brain Markdown document by headings into 300-600 rune chunks
// and extracts optional `aliases:` lines for higher synonym/entity recall.
func ChunkBrainMarkdown(tenantID string, doc domain.BrainDoc) []domain.SAG2Chunk {
	body := strings.ReplaceAll(doc.Body, "\r\n", "\n")
	aliasParts := make([]string, 0, 1+len(doc.Aliases)+len(doc.Tags))
	if bodyAliases := extractMarkdownAliases(body); bodyAliases != "" {
		aliasParts = append(aliasParts, bodyAliases)
	}
	aliasParts = append(aliasParts, doc.Aliases...)
	aliasParts = append(aliasParts, doc.Tags...)
	aliases := strings.TrimSpace(strings.Join(aliasParts, " "))

	type rawSection struct {
		heading string
		text    string
	}
	var sections []rawSection
	var curHeading string
	var curLines []string
	flushSection := func() {
		txt := strings.TrimSpace(strings.Join(curLines, "\n"))
		if txt != "" {
			sections = append(sections, rawSection{heading: curHeading, text: txt})
		}
		curLines = curLines[:0]
	}

	for line := range strings.SplitSeq(body, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "## ") || strings.HasPrefix(trim, "### ") {
			flushSection()
			curHeading = strings.TrimSpace(strings.TrimLeft(trim, "#"))
			continue
		}
		curLines = append(curLines, line)
	}
	flushSection()

	if len(sections) == 0 {
		sections = append(sections, rawSection{heading: "", text: strings.TrimSpace(doc.Title)})
	}

	var out []domain.SAG2Chunk
	chunkIdx := 0
	for _, sec := range sections {
		pieces := splitRunesBounded(sec.text, sag2MinChunkRunes, sag2MaxChunkRunes)
		for _, piece := range pieces {
			if strings.TrimSpace(piece) == "" {
				continue
			}
			chunkIdx++
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d", tenantID, doc.Path, chunkIdx)))
			out = append(out, domain.SAG2Chunk{
				ChunkID:    hex.EncodeToString(sum[:12]),
				TenantID:   tenantID,
				SpaceID:    doc.SpaceID,
				Path:       doc.Path,
				Category:   doc.Category,
				Title:      doc.Title,
				Heading:    sec.heading,
				Visibility: doc.Visibility,
				Aliases:    aliases,
				Body:       piece,
				UpdatedAt:  doc.UpdatedAt,
			})
		}
	}
	return out
}

func extractMarkdownAliases(body string) string {
	var found []string
	for line := range strings.SplitSeq(body, "\n") {
		trim := strings.TrimSpace(line)
		low := strings.ToLower(trim)
		if strings.HasPrefix(low, "aliases:") || strings.HasPrefix(low, "关键词:") || strings.HasPrefix(low, "别名:") {
			_, val, _ := strings.Cut(trim, ":")
			val = strings.Trim(strings.TrimSpace(val), "[]")
			for part := range strings.SplitSeq(val, ",") {
				clean := strings.Trim(strings.TrimSpace(part), `"' `)
				if clean != "" {
					found = append(found, clean)
				}
			}
		}
	}
	return strings.Join(found, " ")
}

func splitRunesBounded(text string, minR, maxR int) []string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= maxR {
		return []string{string(runes)}
	}
	var out []string
	for len(runes) > 0 {
		if len(runes) <= maxR {
			out = append(out, strings.TrimSpace(string(runes)))
			break
		}
		cut := maxR
		// Try breaking cleanly at paragraph/sentence boundary between minR and maxR.
		for i := maxR; i >= minR; i-- {
			r := runes[i-1]
			if r == '\n' || r == '。' || r == '.' || r == '!' || r == '?' || r == '；' || unicode.IsSpace(r) {
				cut = i
				break
			}
		}
		out = append(out, strings.TrimSpace(string(runes[:cut])))
		runes = runes[cut:]
	}
	return out
}

func newShortHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return &http.Client{Timeout: timeout}
}
