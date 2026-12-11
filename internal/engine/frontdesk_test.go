package engine_test

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

type stubClassifier struct {
	fn    func(prompt string, candidates []engine.TriageCandidate, recent int) engine.ClassifierOutput
	calls int
}

func (s *stubClassifier) Classify(_ context.Context, prompt string, candidates []engine.TriageCandidate, recent int) (engine.ClassifierOutput, error) {
	s.calls++
	return s.fn(prompt, candidates, recent), nil
}

type stubGenerator struct {
	quickReply string
	subtasks   []engine.SplitSubtask
	title      string
}

func (s *stubGenerator) AnswerQuick(_ context.Context, _, _, _ string) (string, error) {
	return s.quickReply, nil
}
func (s *stubGenerator) SplitAndTitle(_ context.Context, _ string) ([]engine.SplitSubtask, error) {
	return s.subtasks, nil
}
func (s *stubGenerator) GenerateTitle(_ context.Context, _ string) (string, error) {
	return s.title, nil
}

func TestFrontDeskFiveLanesAndLayer0DirectRoute(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)

	// Seed an AgentProfile with default harness "agy" on the main thread (mirrors real personal-alex setup).
	enabledTrue := true
	if _, err := eng.CreateAgentProfile(ctx, scope, engine.CreateAgentProfileInput{
		ID:              "personal-alex",
		SpaceID:         domain.DefaultSpaceID,
		Name:            "Alex",
		Role:            domain.AgentRoleRouter,
		DefaultHarness:  "agy",
		ReadOnlyDefault: true,
		Enabled:         &enabledTrue,
	}); err != nil {
		t.Fatalf("CreateAgentProfile: %v", err)
	}
	mainTh, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	agentID := "personal-alex"
	if _, err := eng.UpdateThread(ctx, scope, mainTh.ID, engine.UpdateThreadInput{AgentID: &agentID}); err != nil {
		t.Fatalf("UpdateThread bind agent: %v", err)
	}

	// Seed two active streams: feishu-timeout (working) and redis-sre.
	feishu, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: domain.DefaultSpaceID,
		Title:   "修复飞书卡片回调超时",
		AgentID: agentID,
	})
	if err != nil {
		t.Fatalf("CreateThread feishu: %v", err)
	}
	now := time.Now().UTC()
	if err := st.Threads().UpdateThreadStatusLine(ctx, scope, feishu.ID, "正在跑 go test -race (3/4)", now); err != nil {
		t.Fatalf("UpdateThreadStatusLine: %v", err)
	}
	redis, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: domain.DefaultSpaceID,
		Title:   "Redis 内存飙升止损",
		AgentID: agentID,
	})
	if err != nil {
		t.Fatalf("CreateThread redis: %v", err)
	}

	cls := &stubClassifier{}
	gen := &stubGenerator{
		quickReply: "当前飞书回调修复正在跑回归测试，Redis 待你拍板。",
		title:      "Nginx 限流配置方案",
		subtasks: []engine.SplitSubtask{
			{Title: "Nginx 限流配置方案", Prompt: "起草一份 Nginx 限流方案"},
			{Title: "linux-devbox 磁盘巡检", Prompt: "检查 linux-devbox 磁盘剩余空间"},
		},
	}
	eng.SetTriageTestHooks(cls, gen)

	// 1. Layer 0: Explicit @topic routing bypasses classifier (0 calls).
	directRes, err := eng.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{
		SpaceID:        domain.DefaultSpaceID,
		Prompt:         "把重试上限改成 3 次",
		TargetThreadID: feishu.ID,
	})
	if err != nil || directRes.Lane != domain.TriageLaneDirectRoute || cls.calls != 0 {
		t.Fatalf("expected Layer-0 direct_route with 0 classifier calls, got lane=%s calls=%d err=%v", directRes.Lane, cls.calls, err)
	}
	feishuRunsBefore, _ := st.Runs().ListRunsByThread(ctx, scope, feishu.ID)
	if len(feishuRunsBefore) != 1 {
		t.Fatalf("expected 1 run on feishu thread after direct route, got %d", len(feishuRunsBefore))
	}

	// 2. Lane 2: Status inquiry answers from snapshot WITHOUT disturbing or enqueueing on the working worker.
	cls.fn = func(_ string, _ []engine.TriageCandidate, _ int) engine.ClassifierOutput {
		return engine.ClassifierOutput{
			Backend:          "jev-test",
			TargetChoice:     feishu.ID,
			TargetConfidence: 0.94,
			CandidateProbs:   map[string]float64{feishu.ID: 0.94, redis.ID: 0.03},
			IsStatusInquiry:  0.95,
			NeedsHeavyTools:  0.10,
		}
	}
	statusRes, err := eng.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{
		SpaceID: domain.DefaultSpaceID,
		Prompt:  "飞书卡片超时修得怎么样了？",
	})
	if err != nil || statusRes.Lane != domain.TriageLaneReadStatus {
		t.Fatalf("expected read_status lane, got %+v err=%v", statusRes, err)
	}
	inboxAfterStatus, _ := st.Threads().ListQueuedThreadInbox(ctx, scope, feishu.ID, 10)
	if len(inboxAfterStatus) != 0 {
		t.Fatalf("read_status must NEVER disturb or queue on worker thread, got %d queued items", len(inboxAfterStatus))
	}

	// 3. Lane 4b: High-entropy ambiguity (0.49 vs 0.44) refuses to guess and opens persistent disambiguation.
	cls.fn = func(_ string, _ []engine.TriageCandidate, _ int) engine.ClassifierOutput {
		return engine.ClassifierOutput{
			Backend:          "jev-test",
			TargetChoice:     feishu.ID,
			TargetConfidence: 0.49,
			CandidateProbs:   map[string]float64{feishu.ID: 0.49, redis.ID: 0.44},
		}
	}
	ambigRes, err := eng.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{
		SpaceID: domain.DefaultSpaceID,
		Prompt:  "把那个超时从 10 秒改到 30 秒",
	})
	if err != nil || ambigRes.Lane != domain.TriageLaneDisambiguate || ambigRes.Disambiguation == nil {
		t.Fatalf("expected disambiguate lane, got %+v err=%v", ambigRes, err)
	}
	if len(ambigRes.Disambiguation.Options) != 3 {
		t.Fatalf("expected 3 options (top1 + top2 + new), got %+v", ambigRes.Disambiguation.Options)
	}
	// Resolve ambiguity to redis thread.
	resolvedRes, err := eng.ResolveFrontDeskDisambiguation(ctx, scope, ambigRes.Disambiguation.ID, redis.ID)
	if err != nil || resolvedRes.RoutedStream == nil || resolvedRes.RoutedStream.ThreadID != redis.ID {
		t.Fatalf("ResolveFrontDeskDisambiguation failed: %+v err=%v", resolvedRes, err)
	}

	// 4. Lane 5: Multi-intent splits into 2 concurrent streams.
	cls.fn = func(_ string, _ []engine.TriageCandidate, _ int) engine.ClassifierOutput {
		return engine.ClassifierOutput{
			Backend:         "jev-test",
			TargetChoice:    "__new_stream__",
			IsMultiIntent:   0.96,
			NeedsHeavyTools: 0.92,
		}
	}
	splitRes, err := eng.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{
		SpaceID: domain.DefaultSpaceID,
		Prompt:  "起草一份 Nginx 限流方案，另外看下 linux-devbox 磁盘剩余空间",
	})
	if err != nil || splitRes.Lane != domain.TriageLaneSpawnStreams || len(splitRes.SpawnedStreams) != 2 {
		t.Fatalf("expected 2 spawned concurrent streams, got %+v err=%v", splitRes, err)
	}

	// 5. Lane 1 + Auto-Crystallize after 3 focused direct-answer turns.
	cls.fn = func(_ string, _ []engine.TriageCandidate, recent int) engine.ClassifierOutput {
		cryst := 0.1
		if recent >= 2 {
			cryst = 0.90
		}
		return engine.ClassifierOutput{
			Backend:           "jev-test",
			TargetChoice:      "__ephemeral__",
			NeedsHeavyTools:   0.10,
			ShouldCrystallize: cryst,
		}
	}
	for i := range 2 {
		qRes, qErr := eng.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{
			SpaceID: domain.DefaultSpaceID,
			Prompt:  "关于自然结晶边界的问题 #" + string(rune('1'+i)),
		})
		if qErr != nil || qRes.Lane != domain.TriageLaneDirectAnswer {
			t.Fatalf("turn %d expected direct_answer, got %+v err=%v", i+1, qRes, qErr)
		}
	}
	crystRes, err := eng.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{
		SpaceID: domain.DefaultSpaceID,
		Prompt:  "那第 3 轮触发结晶怎么防止把寒暄误迁？",
	})
	if err != nil || crystRes.Lane != domain.TriageLaneCrystallize || len(crystRes.SpawnedStreams) != 1 {
		t.Fatalf("3rd focused turn expected crystallize lane, got %+v err=%v", crystRes, err)
	}
}

func TestJevClassifierWireContract(t *testing.T) {
	t.Parallel()
	var sawAuth string
	var sawModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		var req map[string]any
		_ = json.UnmarshalRead(r.Body, &req)
		if m, ok := req["model"].(string); ok {
			sawModel = m
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model": "jev-1.13.0",
			"answers": {
				"target_stream": {
					"type": "choice",
					"choice": "th-1",
					"confidence": 0.91,
					"probabilities": {"th-1": 0.91, "th-2": 0.05, "__new_stream__": 0.04}
				},
				"is_status_inquiry": {"type": "noul", "noul": 0.88},
				"needs_heavy_tools": {"type": "noul", "noul": 0.12},
				"is_one_shot_lookup": {"type": "noul", "noul": 0.10},
				"is_multi_intent": {"type": "noul", "noul": 0.02}
			}
		}`))
	}))
	defer srv.Close()

	cls := &engine.JevClassifier{
		Endpoint: srv.URL,
		Model:    "jev-latest",
		APIKey:   "jev_test_secret",
		Client:   srv.Client(),
	}
	out, err := cls.Classify(context.Background(), "飞书那个修得怎么样了？", []engine.TriageCandidate{
		{ThreadID: "th-1", Title: "修复飞书卡片超时", StatusLine: "running tests"},
		{ThreadID: "th-2", Title: "Redis 止损", StatusLine: "waiting gate"},
	}, 0)
	if err != nil {
		t.Fatalf("JevClassifier.Classify: %v", err)
	}
	if sawAuth != "Bearer jev_test_secret" || sawModel != "jev-latest" {
		t.Fatalf("unexpected request auth=%q model=%q", sawAuth, sawModel)
	}
	if out.TargetChoice != "th-1" || out.TargetConfidence < 0.9 || out.IsStatusInquiry < 0.85 || !strings.Contains(out.Backend, "jev-1.13.0") {
		t.Fatalf("unexpected parsed Jev output: %+v", out)
	}
}

func TestFrontDesk_CustomRulesAndWorkerDelegation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	st, eng := openThreadTestEngine(t)

	// Create a Worker profile and a Router profile delegating to that Worker.
	if _, err := eng.CreateAgentProfile(ctx, scope, engine.CreateAgentProfileInput{
		ID:              "code-worker",
		SpaceID:         domain.DefaultSpaceID,
		Name:            "研发执行 Worker",
		Role:            domain.AgentRoleWorker,
		DefaultHarness:  "agy",
		ReadOnlyDefault: false,
	}); err != nil {
		t.Fatalf("create worker profile: %v", err)
	}
	if _, err := eng.CreateAgentProfile(ctx, scope, engine.CreateAgentProfileInput{
		ID:               "personal-alex",
		SpaceID:          domain.DefaultSpaceID,
		Name:             "Alex",
		Role:             domain.AgentRoleRouter,
		DefaultHarness:   "agy",
		DelegateWorkerID: "code-worker",
		ReadOnlyDefault:  true,
	}); err != nil {
		t.Fatalf("create router profile: %v", err)
	}

	// Verify PromoteThreadToMatter binds and auto-dispatches the delegated worker.
	routerTh, err := eng.CreateThread(ctx, scope, engine.CreateThreadInput{
		SpaceID: domain.DefaultSpaceID,
		Title:   "Router Entry",
		AgentID: "personal-alex",
	})
	if err != nil {
		t.Fatalf("create router thread: %v", err)
	}
	_, forkedTh, err := eng.PromoteThreadToMatter(ctx, scope, routerTh.ID, engine.PromoteThreadInput{
		Title:        "重构设置页",
		Intent:       "重构设置页并跑测试",
		Fork:         true,
		AutoDispatch: true,
	})
	if err != nil {
		t.Fatalf("promote thread: %v", err)
	}
	if forkedTh.AgentID != "personal-alex" {
		t.Fatalf("expected forked matter thread to preserve origin agent_id=personal-alex, got %q", forkedTh.AgentID)
	}
	forkedTurns, err := st.Threads().ListTurnsByThread(ctx, scope, forkedTh.ID, 10)
	if err != nil || len(forkedTurns) == 0 {
		t.Fatalf("expected auto-dispatched initial turn on delegated worker thread, got %d err=%v", len(forkedTurns), err)
	}

	// Verify 0ms custom rules (direct_answer prefix + spawn_with_worker keyword).
	zero := 0
	eng.SetTriageConfig(domain.TriageConfig{
		Mode:                  domain.TriageModeAuto,
		DisambiguateThreshold: 0.70,
		AutoCrystallizeTurns:  &zero,
		Rules: []domain.TriageRule{
			{
				ID:         "r-direct",
				Name:       "随口问直答",
				Enabled:    true,
				MatchKind:  domain.TriageRuleMatchPrefix,
				MatchValue: "随口问：",
				Action:     domain.TriageRuleActionDirectAnswer,
			},
			{
				ID:            "r-worker",
				Name:          "代码任务派工",
				Enabled:       true,
				MatchKind:     domain.TriageRuleMatchKeywordAny,
				MatchValue:    "重构,修Bug",
				Action:        domain.TriageRuleActionSpawnWithWorker,
				TargetAgentID: "code-worker",
			},
		},
	})

	directRes, err := eng.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{
		Prompt: "随口问：今天需要处理啥？",
	})
	if err != nil {
		t.Fatalf("custom direct_answer rule: %v", err)
	}
	if directRes.Lane != domain.TriageLaneDirectAnswer || directRes.Trace == nil || directRes.Trace.LatencyMS != 0 {
		t.Fatalf("expected 0ms direct_answer rule hit, got lane=%s trace=%+v", directRes.Lane, directRes.Trace)
	}

	workerRes, err := eng.SendFrontDeskMessage(ctx, scope, engine.SendFrontDeskInput{
		Prompt:            "帮我把 Alex 菜单重构一下",
		HarnessInstanceID: "agy",
	})
	if err != nil {
		t.Fatalf("custom spawn_with_worker rule: %v", err)
	}
	if workerRes.Lane != domain.TriageLaneSpawnStreams || len(workerRes.SpawnedStreams) != 1 {
		t.Fatalf("expected spawn_streams with 1 stream, got %+v", workerRes)
	}
	spawnedTh, err := st.Threads().GetThread(ctx, scope, workerRes.SpawnedStreams[0].ThreadID)
	if err != nil {
		t.Fatalf("get spawned thread: %v", err)
	}
	if spawnedTh.AgentID != "code-worker" {
		t.Fatalf("expected spawned stream agent_id=code-worker, got %q", spawnedTh.AgentID)
	}
}
