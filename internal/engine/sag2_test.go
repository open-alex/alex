package engine_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

type stubEvidenceScorer struct {
	scores map[string]float64
	err    error
	calls  int
}

func (s *stubEvidenceScorer) ScoreEvidence(_ context.Context, _ string, cands []engine.EvidenceCandidate) (map[string]float64, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	out := make(map[string]float64, len(cands))
	for _, c := range cands {
		if sc, ok := s.scores[c.Title]; ok {
			out[c.ID] = sc
		} else {
			out[c.ID] = 0.2
		}
	}
	return out, nil
}

type stubKnowledgeLLM struct {
	queries []string
	err     error
	calls   int
}

func (l *stubKnowledgeLLM) ExpandSearchQueries(_ context.Context, _ string) ([]string, error) {
	l.calls++
	if l.err != nil {
		return nil, l.err
	}
	return l.queries, nil
}

func (l *stubKnowledgeLLM) DistillTopic(_ context.Context, title, _ string) (engine.DistilledTopic, error) {
	return engine.DistilledTopic{Title: title, Summary: "distilled"}, nil
}

func setupSAG2Fixture(t *testing.T) (*engine.Service, *fsroot.BrainStore, domain.AuthScope, func()) {
	t.Helper()
	dir := t.TempDir()
	home, err := fsroot.ResolveHome(dir)
	if err != nil {
		t.Fatalf("resolve home: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("open hub: %v", err)
	}
	idx, err := sqlite.OpenSAG2(context.Background(), filepath.Join(dir, "sag2.db"))
	if err != nil {
		hubRoot.Close()
		t.Fatalf("open sag2: %v", err)
	}
	brain := fsroot.NewBrainStore(hubRoot)
	eng := engine.NewService(nil, obs.NewMetrics())
	eng.SetBrainStore(brain)
	eng.SetSAG2Index(idx)
	brain.SetOnWriteHook(func(ctx context.Context, scope domain.AuthScope, doc domain.BrainDoc) {
		_ = eng.IndexBrainDoc(ctx, scope, doc)
	})
	scope := domain.DefaultAuthScope()
	ctx := context.Background()

	docs := []domain.BrainDoc{
		{
			SpaceID:    "personal",
			Category:   "knowledge",
			Slug:       "homelab-network",
			Title:      "家庭实验室网络拓扑",
			Visibility: domain.VisibilityPrivate,
			Body:       "aliases: [实验室, 网关, 代理]\n\n## 网络架构\n家庭实验室通过 `edge-gw` 网关提供透明代理与局域网服务发现。\n\n## 下游依赖\n相关推理节点详见 `gpu-worker-1` 显存规划。",
		},
		{
			SpaceID:    "personal",
			Category:   "knowledge",
			Slug:       "gpu-node",
			Title:      "gpu-worker-1 推理节点配置",
			Visibility: domain.VisibilitySpace,
			Body:       "## 硬件资源\n`gpu-worker-1` 配备 16GB 显存显卡，适合运行小参数路由与检索辅助模型。",
		},
		{
			SpaceID:    "work",
			Category:   "adrs",
			Slug:       "work-secret-adr",
			Title:      "工作空间私有架构方案",
			Visibility: domain.VisibilityPrivate,
			Body:       "## 隔离\n这是 work 空间专用文档，严禁在 personal 或 external_safe 检索中泄露。",
		},
	}
	for _, d := range docs {
		if _, err := brain.WriteDoc(ctx, scope, d); err != nil {
			t.Fatalf("write brain doc %s: %v", d.Slug, err)
		}
	}

	return eng, brain, scope, func() {
		_ = idx.Close()
		_ = hubRoot.Close()
	}
}

func TestSAG2FourLevelDegradationAndIsolation(t *testing.T) {
	t.Parallel()
	eng, _, scope, cleanup := setupSAG2Fixture(t)
	defer cleanup()
	ctx := context.Background()

	// Level 0: Full (Jev + LLM + CJK BM25 + 2-hop into gpu-worker-1).
	jev := &stubEvidenceScorer{scores: map[string]float64{"家庭实验室网络拓扑": 0.95, "gpu-worker-1 推理节点配置": 0.88}}
	llm := &stubKnowledgeLLM{queries: []string{"实验室", "edge-gw"}}
	eng.SetSAG2Providers(jev, llm)

	res0, err := eng.SearchSAG2(ctx, scope, "personal", "家庭实验室透明代理", domain.VisibilityPrivate, 5)
	if err != nil {
		t.Fatalf("level 0 search: %v", err)
	}
	if res0.Level != 0 {
		t.Fatalf("expected level 0, got %d (%s)", res0.Level, res0.Backend)
	}
	if len(res0.Hits) == 0 || !strings.Contains(res0.Hits[0].Title, "家庭实验室") {
		t.Fatalf("expected homelab doc ranked #1, got %+v", res0.Hits)
	}
	if res0.Hops != 2 {
		t.Fatalf("expected 2-hop expansion into gpu-worker-1, got hops=%d hits=%+v", res0.Hops, res0.Hits)
	}
	// Space isolation check: work space doc MUST NOT leak into personal query.
	for _, h := range res0.Hits {
		if h.SpaceID == "work" {
			t.Fatalf("space isolation violated: work doc leaked into personal search: %+v", h)
		}
	}

	// Visibility isolation check: external_safe must not see private/space docs.
	resExt, err := eng.SearchSAG2(ctx, scope, "personal", "家庭实验室", domain.VisibilityExternalSafe, 5)
	if err != nil {
		t.Fatalf("external_safe search: %v", err)
	}
	if len(resExt.Hits) != 0 {
		t.Fatalf("visibility isolation violated: expected 0 external_safe hits, got %+v", resExt.Hits)
	}

	// Level 2: Jev fails, sparse query triggers LLM rewrite -> graceful degradation without error.
	eng.SetSAG2Providers(&stubEvidenceScorer{err: errors.New("jev 503")}, &stubKnowledgeLLM{queries: []string{"实验室", "网关"}})
	res2, err := eng.SearchSAG2(ctx, scope, "personal", "家里上网出不去", domain.VisibilityPrivate, 5)
	if err != nil {
		t.Fatalf("level 2 search: %v", err)
	}
	if res2.Level != 2 || len(res2.Hits) == 0 {
		t.Fatalf("expected level 2 with hits via LLM rewrite, got level=%d hits=%d", res2.Level, len(res2.Hits))
	}

	// Level 3: Both Jev and LLM offline -> 0ms pure-local CJK BM25 + Agentic related_paths.
	eng.SetSAG2Providers(&stubEvidenceScorer{err: errors.New("jev down")}, &stubKnowledgeLLM{err: errors.New("llm down")})
	res3, err := eng.SearchSAG2(ctx, scope, "personal", "实验室网关", domain.VisibilityPrivate, 5)
	if err != nil {
		t.Fatalf("level 3 search: %v", err)
	}
	if res3.Level != 3 || len(res3.Hits) == 0 || len(res3.RelatedPaths) == 0 {
		t.Fatalf("expected level 3 local hits + related_paths, got %+v", res3)
	}
}

func TestSAG2CircuitBreakerTripsAfterThreeFailures(t *testing.T) {
	t.Parallel()
	eng, _, scope, cleanup := setupSAG2Fixture(t)
	defer cleanup()
	ctx := context.Background()

	failingJev := &stubEvidenceScorer{err: errors.New("timeout")}
	eng.SetSAG2Providers(failingJev, nil)

	// Trigger 3 consecutive failures -> breaker opens.
	for range 3 {
		if _, err := eng.SearchSAG2(ctx, scope, "personal", "家庭实验室", domain.VisibilityPrivate, 3); err != nil {
			t.Fatalf("search failed unexpectedly: %v", err)
		}
	}
	callsAfterTrip := failingJev.calls
	if callsAfterTrip < 3 {
		t.Fatalf("expected at least 3 Jev calls before trip, got %d", callsAfterTrip)
	}

	// 4th call must short-circuit immediately without touching Jev!
	res, err := eng.SearchSAG2(ctx, scope, "personal", "家庭实验室", domain.VisibilityPrivate, 3)
	if err != nil {
		t.Fatalf("4th search: %v", err)
	}
	if failingJev.calls != callsAfterTrip {
		t.Fatalf("expected circuit breaker to short-circuit Jev (calls=%d -> %d)", callsAfterTrip, failingJev.calls)
	}
	if res.Level != 3 || !strings.Contains(res.DegradedReason, "jev circuit open") {
		t.Fatalf("expected level 3 with jev circuit open reason, got %+v", res)
	}
	st, err := eng.GetSAG2Status(ctx, scope)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.JevBreaker != "open" || st.IndexedDocs < 3 || st.IndexedChunks < 3 {
		t.Fatalf("unexpected sag2 status: %+v", st)
	}
	_ = time.Second
}

func TestSAG2ReplaceTenantChunksAtomicRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	idx, err := sqlite.OpenSAG2(ctx, filepath.Join(t.TempDir(), "sag2.db"))
	if err != nil {
		t.Fatalf("OpenSAG2: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC()
	initial := []domain.SAG2Chunk{{
		ChunkID:    "chunk-1",
		TenantID:   scope.TenantID,
		SpaceID:    "personal",
		Path:       "spaces/personal/knowledge/keep.md",
		Category:   "knowledge",
		Title:      "BaselineDoc",
		Visibility: domain.VisibilitySpace,
		Body:       "ATOMIC_BASELINE_MARKER must remain searchable on failed rebuild",
		UpdatedAt:  now,
	}}
	if err := idx.ReplaceTenantChunks(ctx, scope, initial); err != nil {
		t.Fatalf("initial ReplaceTenantChunks: %v", err)
	}

	// Duplicate chunk_id forces a PRIMARY KEY error mid-transaction; prior snapshot must stay intact.
	broken := []domain.SAG2Chunk{
		{
			ChunkID:    "dup-id",
			TenantID:   scope.TenantID,
			SpaceID:    "personal",
			Path:       "spaces/personal/knowledge/new.md",
			Category:   "knowledge",
			Title:      "NewDoc",
			Visibility: domain.VisibilitySpace,
			Body:       "PARTIAL_SHOULD_ROLLBACK",
			UpdatedAt:  now,
		},
		{
			ChunkID:    "dup-id",
			TenantID:   scope.TenantID,
			SpaceID:    "personal",
			Path:       "spaces/personal/knowledge/new2.md",
			Category:   "knowledge",
			Title:      "NewDoc2",
			Visibility: domain.VisibilitySpace,
			Body:       "PARTIAL_SHOULD_ROLLBACK_2",
			UpdatedAt:  now,
		},
	}
	if err := idx.ReplaceTenantChunks(ctx, scope, broken); err == nil {
		t.Fatal("expected duplicate chunk_id error from ReplaceTenantChunks")
	}
	hits, err := idx.SearchBM25(ctx, scope, "personal", "ATOMIC_BASELINE_MARKER", domain.VisibilityPrivate, 5)
	if err != nil || len(hits) != 1 || hits[0].ChunkID != "chunk-1" {
		t.Fatalf("expected original snapshot preserved after rollback, got hits=%+v err=%v", hits, err)
	}
}

func TestJevScoreEvidenceUsesNoulInstructionsAndCriteria(t *testing.T) {
	t.Parallel()
	var captured struct {
		Model     string                    `json:"model"`
		State     string                    `json:"state"`
		Questions map[string]map[string]any `json:"questions"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if err := r.Body.Close(); err != nil {
				t.Errorf("close body: %v", err)
			}
		}()
		if err := json.UnmarshalRead(r.Body, &captured); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"model":"jev-test","answers":{"chunk_0":{"noul":0.91}}}`)); err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	defer srv.Close()

	client := &engine.JevClassifier{
		Endpoint: srv.URL,
		Model:    "jev-latest",
		APIKey:   "test-key",
		Client:   srv.Client(),
	}
	scores, err := client.ScoreEvidence(context.Background(), "Alex architecture", []engine.EvidenceCandidate{
		{ID: "h0", Title: "Architecture", Heading: "Hub", Snippet: "Hub owns SQLite state."},
	})
	if err != nil {
		t.Fatalf("ScoreEvidence: %v", err)
	}
	if scores["h0"] != 0.91 {
		t.Fatalf("expected score 0.91, got %+v", scores)
	}
	q := captured.Questions["chunk_0"]
	if q["type"] != "noul" {
		t.Fatalf("expected noul type, got %+v", q)
	}
	if _, hasGoal := q["goal"]; hasGoal {
		t.Fatalf("Jev noul question must not send unsupported field 'goal': %+v", q)
	}
	if inst, _ := q["instructions"].(string); !strings.Contains(inst, "chunk_0") {
		t.Fatalf("expected non-empty instructions referencing chunk_0, got %+v", q)
	}
	crit, ok := q["criteria"].(map[string]any)
	if !ok || crit["true"] == "" || crit["false"] == "" {
		t.Fatalf("expected criteria with true/false strings, got %+v", q)
	}
}

func TestSAG2ExcludesAgentsMasksAndOwnerSuggestions(t *testing.T) {
	t.Parallel()
	eng, brain, scope, cleanup := setupSAG2Fixture(t)
	defer cleanup()
	ctx := context.Background()

	// Write excluded internal persona/role/queue documents.
	excluded := []domain.BrainDoc{
		{
			Path:       "agents/legacy-bot/MEMORY.md",
			SpaceID:    "personal",
			Category:   "agents",
			Title:      "Legacy Persona Memory",
			Visibility: domain.VisibilityPrivate,
			Body:       "UNIQUE_NOISE_AGENT_TOKEN_7788",
		},
		{
			Path:       "masks/oncall/soul.md",
			SpaceID:    "personal",
			Category:   "masks",
			Title:      "Oncall Role Soul",
			Visibility: domain.VisibilityPrivate,
			Body:       "UNIQUE_NOISE_MASK_TOKEN_7788",
		},
		{
			Path:       domain.OwnerSuggestionsBrainPath,
			SpaceID:    "personal",
			Category:   "me",
			Title:      "Owner Suggestions",
			Visibility: domain.VisibilityPrivate,
			Body:       "UNIQUE_NOISE_SUGGESTION_TOKEN_7788",
		},
	}
	for _, doc := range excluded {
		if _, err := brain.WriteDoc(ctx, scope, doc); err != nil {
			t.Fatalf("write excluded doc %s: %v", doc.Path, err)
		}
	}

	// Verify incremental indexing skipped them.
	for _, tok := range []string{"UNIQUE_NOISE_AGENT_TOKEN_7788", "UNIQUE_NOISE_MASK_TOKEN_7788", "UNIQUE_NOISE_SUGGESTION_TOKEN_7788"} {
		res, err := eng.SearchSAG2(ctx, scope, "personal", tok, domain.VisibilityPrivate, 5)
		if err != nil {
			t.Fatalf("search %s: %v", tok, err)
		}
		if len(res.Hits) != 0 {
			t.Fatalf("expected incremental SAG2 to exclude %s, got %+v", tok, res.Hits)
		}
	}

	// Verify full rebuild also excludes them while retaining genuine knowledge docs.
	st, err := eng.RebuildSAG2Index(ctx, scope)
	if err != nil {
		t.Fatalf("rebuild sag2: %v", err)
	}
	if st.IndexedDocs != 3 || st.IndexedChunks == 0 {
		t.Fatalf("expected rebuild to index exactly 3 genuine knowledge docs, got docs=%d chunks=%d", st.IndexedDocs, st.IndexedChunks)
	}
	for _, tok := range []string{"UNIQUE_NOISE_AGENT_TOKEN_7788", "UNIQUE_NOISE_MASK_TOKEN_7788", "UNIQUE_NOISE_SUGGESTION_TOKEN_7788"} {
		res, err := eng.SearchSAG2(ctx, scope, "personal", tok, domain.VisibilityPrivate, 5)
		if err != nil {
			t.Fatalf("search after rebuild %s: %v", tok, err)
		}
		if len(res.Hits) != 0 {
			t.Fatalf("expected rebuilt SAG2 to exclude %s, got %+v", tok, res.Hits)
		}
	}
}
