package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

type w6b1StubClassifier struct {
	mu             sync.Mutex
	calls          int
	lastPrompt     string
	lastCandidates []TriageCandidate
	fn             func(prompt string, candidates []TriageCandidate) (ClassifierOutput, error)
}

func (c *w6b1StubClassifier) Classify(_ context.Context, prompt string, candidates []TriageCandidate, _ int) (ClassifierOutput, error) {
	c.mu.Lock()
	c.calls++
	c.lastPrompt = prompt
	c.lastCandidates = append([]TriageCandidate(nil), candidates...)
	fn := c.fn
	c.mu.Unlock()
	if fn != nil {
		return fn(prompt, candidates)
	}
	return ClassifierOutput{Backend: "stub-jev", TargetChoice: choiceEphemeral, NeedsHeavyTools: 0.1}, nil
}

func (c *w6b1StubClassifier) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *w6b1StubClassifier) reset(fn func(prompt string, candidates []TriageCandidate) (ClassifierOutput, error)) {
	c.mu.Lock()
	c.calls = 0
	c.lastPrompt = ""
	c.lastCandidates = nil
	c.fn = fn
	c.mu.Unlock()
}

func TestW6B1RoutingPriorityStack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w6b1-stack.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := NewService(st, obs.NewMetrics())
	svc.now = func() time.Time { return now }
	cls := &w6b1StubClassifier{}
	svc.SetTriageTestHooks(cls, nil)

	baseIn := func(text string) RouteInboundChannelInput {
		return RouteInboundChannelInput{
			Channel:      "feishu:work",
			SessionKey:   "oc_p2p_1",
			ChatID:       "oc_p2p_1",
			ChatType:     "p2p",
			SpaceID:      domain.DefaultSpaceID,
			P2PMode:      "dedicated",
			DefaultTitle: "默认对话",
			MessageText:  text,
		}
	}

	// Bootstrap initial binding -> creates canonical default thread.
	initRes, err := svc.ResolveInboundRoute(ctx, scope, baseIn("你好"))
	if err != nil {
		t.Fatalf("initial ResolveInboundRoute: %v", err)
	}
	defaultID := initRes.Thread.ID
	if cls.callCount() != 0 {
		t.Fatalf("initial binding creation must not call classifier, got %d", cls.callCount())
	}

	// Case 1: Feature flag OFF (default) -> zero classifier calls, stays on active thread.
	resOff, err := svc.ResolveInboundRoute(ctx, scope, baseIn("帮我重构一下分布式订单锁和超时重试机制，需要改三个服务"))
	if err != nil {
		t.Fatalf("feature disabled: %v", err)
	}
	if resOff.Thread.ID != defaultID || resOff.DecisionRule != "feature_disabled" || cls.callCount() != 0 {
		t.Fatalf("feature_disabled: thread=%s rule=%s calls=%d", resOff.Thread.ID, resOff.DecisionRule, cls.callCount())
	}

	// Enable multi_thread_enabled on this binding via UpdateChannelBindingPrefs.
	enabled := true
	if _, err := svc.UpdateChannelBindingPrefs(ctx, scope, baseIn(""), nil, nil, nil, &enabled); err != nil {
		t.Fatalf("enable multi_thread: %v", err)
	}

	// Case 2: Rule 0 Slash command -> bypasses classifier.
	slashIn := baseIn("/status")
	slashIn.IsSlashCommand = true
	resSlash, err := svc.ResolveInboundRoute(ctx, scope, slashIn)
	if err != nil || resSlash.DecisionRule != "slash_command" || cls.callCount() != 0 {
		t.Fatalf("slash_command: rule=%s calls=%d err=%v", resSlash.DecisionRule, cls.callCount(), err)
	}

	// Case 3: Rule 1 Native platform topic thread -> bypasses classifier.
	topicIn := RouteInboundChannelInput{
		Channel: "feishu:work", SessionKey: "oc_group#thread:omt_1", ChatID: "oc_group",
		ThreadKey: "omt_1", ChatType: "group", SpaceID: domain.DefaultSpaceID, MessageText: "重构一个复杂模块",
	}
	topicInit, err := svc.ResolveInboundRoute(ctx, scope, topicIn)
	if err != nil {
		t.Fatalf("topicInit: %v", err)
	}
	topicSecond, err := svc.ResolveInboundRoute(ctx, scope, topicIn)
	if err != nil || topicSecond.Thread.ID != topicInit.Thread.ID || topicSecond.DecisionRule != "thread_binding" || cls.callCount() != 0 {
		t.Fatalf("thread_binding: id=%s rule=%s calls=%d err=%v", topicSecond.Thread.ID, topicSecond.DecisionRule, cls.callCount(), err)
	}

	// Case 4: Rule 3 Group chat (even if multi_thread_enabled is somehow toggled on) -> never splits.
	grpIn := RouteInboundChannelInput{
		Channel: "feishu:work", SessionKey: "oc_group_flat", ChatID: "oc_group_flat",
		ChatType: "group", SpaceID: domain.DefaultSpaceID, MessageText: "群里讨论新需求重构微服务网关",
	}
	grpInit, err := svc.ResolveInboundRoute(ctx, scope, grpIn)
	if err != nil {
		t.Fatalf("grpInit: %v", err)
	}
	if _, err := svc.UpdateChannelBindingPrefs(ctx, scope, grpIn, nil, nil, nil, &enabled); err != nil {
		t.Fatalf("enable multi_thread on group: %v", err)
	}
	grpNext, err := svc.ResolveInboundRoute(ctx, scope, grpIn)
	if err != nil || grpNext.Thread.ID != grpInit.Thread.ID || grpNext.DecisionRule != "group_chat" || cls.callCount() != 0 {
		t.Fatalf("group_chat: id=%s rule=%s calls=%d err=%v", grpNext.Thread.ID, grpNext.DecisionRule, cls.callCount(), err)
	}

	// Case 5: Rule 4 Short follow-up / attachment-only / ack within 15 minutes -> bypasses classifier.
	now = now.Add(5 * time.Minute)
	for _, tc := range []struct {
		name     string
		text     string
		hasAtt   bool
		wantRule string
	}{
		{name: "short_12_runes", text: "好的继续排查一下", hasAtt: false, wantRule: "short_followup_guard"},
		{name: "attachment_only", text: "", hasAtt: true, wantRule: "attachment_only_guard"},
		{name: "ack_phrase", text: "没问题，继续吧", hasAtt: false, wantRule: "short_followup_guard"},
	} {
		in := baseIn(tc.text)
		in.HasAttachments = tc.hasAtt
		res, rErr := svc.ResolveInboundRoute(ctx, scope, in)
		if rErr != nil || res.Thread.ID != defaultID || res.DecisionRule != tc.wantRule || cls.callCount() != 0 {
			t.Fatalf("short_followup(%s): id=%s rule=%s want=%s calls=%d err=%v", tc.name, res.Thread.ID, res.DecisionRule, tc.wantRule, cls.callCount(), rErr)
		}
	}

	// Case 6: Rule 6 Single-candidate non-new-topic stays on active thread.
	now = now.Add(20 * time.Minute)
	cls.reset(func(_ string, _ []TriageCandidate) (ClassifierOutput, error) {
		return ClassifierOutput{
			Backend:          "stub-jev",
			TargetChoice:     defaultID,
			TargetConfidence: 0.91,
			CandidateProbs:   map[string]float64{defaultID: 0.91},
			NeedsHeavyTools:  0.80,
		}, nil
	})
	resSingle, err := svc.ResolveInboundRoute(ctx, scope, baseIn("沿着刚才这个话题继续补充一条详细的部署配置说明"))
	if err != nil || resSingle.Thread.ID != defaultID || resSingle.DecisionRule != "single_candidate" || cls.callCount() != 1 {
		t.Fatalf("single_candidate: id=%s rule=%s calls=%d err=%v", resSingle.Thread.ID, resSingle.DecisionRule, cls.callCount(), err)
	}

	// Case 7: Classifier spawns brand new topic thread when TargetChoice == __new_stream__ & heavy tools.
	now = now.Add(20 * time.Minute)
	cls.reset(func(_ string, _ []TriageCandidate) (ClassifierOutput, error) {
		return ClassifierOutput{
			Backend:          "stub-jev",
			TargetChoice:     choiceNewStream,
			TargetConfidence: 0.90,
			CandidateProbs:   map[string]float64{defaultID: 0.08},
			NeedsHeavyTools:  0.92,
			IsOneShotLookup:  0.10,
		}, nil
	})
	resNew, err := svc.ResolveInboundRoute(ctx, scope, baseIn("帮我设计并实现 Redis 集群自动故障切换和健康检查重构方案"))
	if err != nil || !resNew.CreatedNewThread || resNew.Thread.ID == defaultID || resNew.DecisionRule != "classifier_new_topic" {
		t.Fatalf("classifier_new_topic: created=%v id=%s rule=%s err=%v", resNew.CreatedNewThread, resNew.Thread.ID, resNew.DecisionRule, err)
	}
	topicRedisID := resNew.Thread.ID

	// Create a second candidate thread via /new so we have 3 threads (default, redis, billing).
	topicBilling, _, err := svc.ResetChannelBinding(ctx, scope, "feishu:work", "oc_p2p_1", "oc_p2p_1", "", "p2p", domain.DefaultSpaceID, "new_topic", "账单对账任务", "")
	if err != nil {
		t.Fatalf("ResetChannelBinding(new_topic): %v", err)
	}

	// Case 8: High-confidence match switches from billing back to redis.
	now = now.Add(20 * time.Minute)
	cls.reset(func(_ string, _ []TriageCandidate) (ClassifierOutput, error) {
		return ClassifierOutput{
			Backend:          "stub-jev",
			TargetChoice:     topicRedisID,
			TargetConfidence: 0.89,
			CandidateProbs:   map[string]float64{topicRedisID: 0.89, topicBilling.ID: 0.07, defaultID: 0.04},
			NeedsHeavyTools:  0.80,
		}, nil
	})
	resMatch, err := svc.ResolveInboundRoute(ctx, scope, baseIn("Redis 集群健康检查的超时阈值改成 3 秒并补上单测"))
	if err != nil || resMatch.Thread.ID != topicRedisID || resMatch.DecisionRule != "classifier_matched" || resMatch.MatchedBy != "multi_thread_match" {
		t.Fatalf("classifier_matched: id=%s want=%s rule=%s matched=%s err=%v", resMatch.Thread.ID, topicRedisID, resMatch.DecisionRule, resMatch.MatchedBy, err)
	}

	// Case 9: One-shot Q&A routes to canonical default thread (never spawns a new thread!).
	now = now.Add(20 * time.Minute)
	cls.reset(func(_ string, _ []TriageCandidate) (ClassifierOutput, error) {
		return ClassifierOutput{
			Backend:          "stub-jev",
			TargetChoice:     choiceEphemeral,
			TargetConfidence: 0.88,
			CandidateProbs:   map[string]float64{topicRedisID: 0.05, topicBilling.ID: 0.04},
			NeedsHeavyTools:  0.15,
			IsOneShotLookup:  0.90,
		}, nil
	})
	resOneShot, err := svc.ResolveInboundRoute(ctx, scope, baseIn("顺便问一下 Go 1.27 的 synctest 包在标准库哪个路径下？"))
	if err != nil || resOneShot.Thread.ID != defaultID || resOneShot.CreatedNewThread || resOneShot.DecisionRule != "classifier_one_shot_default" {
		t.Fatalf("classifier_one_shot_default: id=%s want=%s created=%v rule=%s err=%v", resOneShot.Thread.ID, defaultID, resOneShot.CreatedNewThread, resOneShot.DecisionRule, err)
	}

	// Case 10: High-entropy ambiguity -> stays on active thread (defaultID) AND emits 1-line RoutingNote.
	now = now.Add(20 * time.Minute)
	cls.reset(func(_ string, _ []TriageCandidate) (ClassifierOutput, error) {
		return ClassifierOutput{
			Backend:          "stub-jev",
			TargetChoice:     topicRedisID,
			TargetConfidence: 0.52,
			CandidateProbs:   map[string]float64{topicRedisID: 0.52, topicBilling.ID: 0.45},
			NeedsHeavyTools:  0.80,
		}, nil
	})
	resAmbig, err := svc.ResolveInboundRoute(ctx, scope, baseIn("把上次说的那个超时重试参数调一下然后顺手跑一遍回归"))
	if err != nil || resAmbig.Thread.ID != defaultID || resAmbig.DecisionRule != "classifier_ambiguous_stay" || !strings.Contains(resAmbig.RoutingNote, "已归入《") {
		t.Fatalf("classifier_ambiguous_stay: id=%s rule=%s note=%q err=%v", resAmbig.Thread.ID, resAmbig.DecisionRule, resAmbig.RoutingNote, err)
	}

	// Case 11: Rule 8 Classifier failure / timeout -> graceful fallback stays on active thread.
	now = now.Add(20 * time.Minute)
	cls.reset(func(_ string, _ []TriageCandidate) (ClassifierOutput, error) {
		return ClassifierOutput{}, errors.New("context deadline exceeded")
	})
	resFallback, err := svc.ResolveInboundRoute(ctx, scope, baseIn("帮我重构整个支付结算链路并写端到端压测脚本"))
	if err != nil || resFallback.Thread.ID != defaultID || resFallback.CreatedNewThread || resFallback.DecisionRule != "classifier_fallback" {
		t.Fatalf("classifier_fallback: id=%s created=%v rule=%s err=%v", resFallback.Thread.ID, resFallback.CreatedNewThread, resFallback.DecisionRule, err)
	}

	// Case 12: Rule 5 Active-run guard on active thread (defaultID has an active running turn).
	activeTurn, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID: domain.NewID(), ThreadID: defaultID, Origin: "channel", UserText: "running task", Status: domain.TurnStatusRunning, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateTurn active: %v", err)
	}
	if err := st.Runs().CreateRun(ctx, scope, domain.Run{
		ID: domain.NewID(), TenantID: scope.TenantID, ThreadID: defaultID, TurnID: activeTurn.ID,
		State: domain.RunStateRunning, NodeID: "n1", HarnessInstanceID: "mock", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateRun active: %v", err)
	}
	now = now.Add(20 * time.Minute)
	// Low-confidence / non-new-topic while running -> stays on active thread (queues into inbox).
	cls.reset(func(_ string, _ []TriageCandidate) (ClassifierOutput, error) {
		return ClassifierOutput{
			Backend:          "stub-jev",
			TargetChoice:     topicBilling.ID,
			TargetConfidence: 0.85,
			CandidateProbs:   map[string]float64{topicBilling.ID: 0.85},
			NeedsHeavyTools:  0.80,
		}, nil
	})
	resRunStay, err := svc.ResolveInboundRoute(ctx, scope, baseIn("顺便把账单对账任务的输出格式改成 CSV"))
	if err != nil || resRunStay.Thread.ID != defaultID || resRunStay.DecisionRule != "active_run_guard" {
		t.Fatalf("active_run_guard stay: id=%s rule=%s err=%v", resRunStay.Thread.ID, resRunStay.DecisionRule, err)
	}
	// High-confidence brand-new heavy topic while running -> allowed to split into new thread.
	cls.reset(func(_ string, _ []TriageCandidate) (ClassifierOutput, error) {
		return ClassifierOutput{
			Backend:          "stub-jev",
			TargetChoice:     choiceNewStream,
			TargetConfidence: 0.91,
			NeedsHeavyTools:  0.95,
			IsOneShotLookup:  0.05,
		}, nil
	})
	resRunSplit, err := svc.ResolveInboundRoute(ctx, scope, baseIn("另起一个独立任务帮我全面审计一下认证网关的 CSRF 和会话轮换逻辑"))
	if err != nil || !resRunSplit.CreatedNewThread || resRunSplit.Thread.ID == defaultID || resRunSplit.DecisionRule != "classifier_new_topic" {
		t.Fatalf("active_run_guard split: created=%v id=%s rule=%s err=%v", resRunSplit.CreatedNewThread, resRunSplit.Thread.ID, resRunSplit.DecisionRule, err)
	}

	// Case 13: Rule 2 Explicit message_ref citing a binding member thread switches ActiveThreadID back without calling classifier.
	if err := svc.RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
		Channel: "feishu:work", ExternalMessageID: "om_billing_card", ThreadID: topicBilling.ID,
	}); err != nil {
		t.Fatalf("RecordChannelMessageRef: %v", err)
	}
	cls.reset(nil)
	quoteIn := baseIn("补充一条账单对账的边界条件")
	quoteIn.ParentMessageID = "om_billing_card"
	resQuote, err := svc.ResolveInboundRoute(ctx, scope, quoteIn)
	if err != nil || resQuote.Thread.ID != topicBilling.ID || resQuote.DecisionRule != "message_ref" || cls.callCount() != 0 {
		t.Fatalf("message_ref: id=%s want=%s rule=%s calls=%d err=%v", resQuote.Thread.ID, topicBilling.ID, resQuote.DecisionRule, cls.callCount(), err)
	}
	if resQuote.Binding.ActiveThreadID != topicBilling.ID {
		t.Fatalf("quoting binding member thread must promote ActiveThreadID, got %s want %s", resQuote.Binding.ActiveThreadID, topicBilling.ID)
	}

	// Verify structured decision.channel.route audit events were persisted cleanly.
	allEvents, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{SpaceID: domain.DefaultSpaceID, Limit: 100, LatestFirst: true})
	if err != nil {
		t.Fatalf("QueryEvents: %v", err)
	}
	var routeEvents []domain.Event
	for _, ev := range allEvents {
		if ev.Kind == "decision.channel.route" {
			routeEvents = append(routeEvents, ev)
		}
	}
	if len(routeEvents) < 6 {
		t.Fatalf("expected >= 6 structured decision.channel.route audit events, got %d", len(routeEvents))
	}
	var sample channelRouteAudit
	if err := json.Unmarshal(routeEvents[0].PayloadJSON, &sample); err != nil || sample.Rule == "" || sample.ChosenThreadID == "" {
		t.Fatalf("invalid decision.channel.route audit payload: %s err=%v", string(routeEvents[0].PayloadJSON), err)
	}
}

type w6b1CountingStore struct {
	domain.Store
	threads *w6b1CountingThreads
	matters *w6b1CountingMatters
	runs    *w6b1CountingRuns
	gates   *w6b1CountingGates
}

func (s *w6b1CountingStore) Threads() domain.ThreadRepo { return s.threads }
func (s *w6b1CountingStore) Matters() domain.MatterRepo { return s.matters }
func (s *w6b1CountingStore) Runs() domain.StepRunRepo   { return s.runs }
func (s *w6b1CountingStore) Gates() domain.GateRepo     { return s.gates }

type w6b1CountingThreads struct {
	domain.ThreadRepo
	listThreadsCalls       atomic.Int32
	listLatestTurnsCalls   atomic.Int32
	listTurnsByThreadCalls atomic.Int32
}

func (r *w6b1CountingThreads) ListThreads(ctx context.Context, scope domain.AuthScope, filter domain.ThreadFilter) ([]domain.Thread, error) {
	r.listThreadsCalls.Add(1)
	return r.ThreadRepo.ListThreads(ctx, scope, filter)
}
func (r *w6b1CountingThreads) ListLatestTurnsByThreads(ctx context.Context, scope domain.AuthScope, ids []string) (map[string]domain.Turn, error) {
	r.listLatestTurnsCalls.Add(1)
	return r.ThreadRepo.ListLatestTurnsByThreads(ctx, scope, ids)
}
func (r *w6b1CountingThreads) ListTurnsByThread(ctx context.Context, scope domain.AuthScope, id string, limit int) ([]domain.Turn, error) {
	r.listTurnsByThreadCalls.Add(1)
	return r.ThreadRepo.ListTurnsByThread(ctx, scope, id, limit)
}

type w6b1CountingMatters struct {
	domain.MatterRepo
	listByThreadsCalls atomic.Int32
	getByThreadCalls   atomic.Int32
}

func (r *w6b1CountingMatters) ListMattersByThreads(ctx context.Context, scope domain.AuthScope, ids []string) (map[string]domain.Matter, error) {
	r.listByThreadsCalls.Add(1)
	return r.MatterRepo.ListMattersByThreads(ctx, scope, ids)
}
func (r *w6b1CountingMatters) GetMatterByThread(ctx context.Context, scope domain.AuthScope, id string) (domain.Matter, bool, error) {
	r.getByThreadCalls.Add(1)
	return r.MatterRepo.GetMatterByThread(ctx, scope, id)
}

type w6b1CountingRuns struct {
	domain.StepRunRepo
	listActiveCalls atomic.Int32
}

func (r *w6b1CountingRuns) ListActiveRunsByThreads(ctx context.Context, scope domain.AuthScope, ids []string) (map[string][]domain.Run, error) {
	r.listActiveCalls.Add(1)
	return r.StepRunRepo.ListActiveRunsByThreads(ctx, scope, ids)
}

type w6b1CountingGates struct {
	domain.GateRepo
	listOpenByMattersCalls atomic.Int32
}

func (r *w6b1CountingGates) ListOpenGatesByMatters(ctx context.Context, scope domain.AuthScope, ids []string) (map[string][]domain.Gate, error) {
	r.listOpenByMattersCalls.Add(1)
	return r.GateRepo.ListOpenGatesByMatters(ctx, scope, ids)
}

// TestW6B1CandidateIsolationAndBatchQueries verifies strict isolation across chats/channels/masks/
// spaces/archived/done-matters/14d-age, <=8 candidate cap, 120-rune LastUserExcerpt, and O(1) batch SQL.
func TestW6B1CandidateIsolationAndBatchQueries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

	rawStore, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w6b1-iso.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = rawStore.Close() }()

	if err := rawStore.Spaces().CreateSpace(ctx, scope, domain.Space{
		ID: "space-other", TenantID: scope.TenantID, OwnerUserID: scope.UserID, Name: "Other", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	for _, maskID := range []string{"mask-a", "mask-b"} {
		if err := rawStore.Masks().CreateChannelMask(ctx, scope, domain.ChannelMask{
			ID: maskID, DisplayName: maskID, Visibility: domain.VisibilityPrivate, Enabled: true, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("CreateChannelMask(%s): %v", maskID, err)
		}
	}

	cThreads := &w6b1CountingThreads{ThreadRepo: rawStore.Threads()}
	cMatters := &w6b1CountingMatters{MatterRepo: rawStore.Matters()}
	cRuns := &w6b1CountingRuns{StepRunRepo: rawStore.Runs()}
	cGates := &w6b1CountingGates{GateRepo: rawStore.Gates()}
	wrapped := &w6b1CountingStore{Store: rawStore, threads: cThreads, matters: cMatters, runs: cRuns, gates: cGates}

	svc := NewService(wrapped, obs.NewMetrics())
	svc.now = func() time.Time { return now }
	cls := &w6b1StubClassifier{}
	svc.SetTriageTestHooks(cls, nil)

	// Seed 10 eligible threads on (feishu:work, oc_chat_a, default, mask-a) + forbidden threads that must be excluded.
	var validIDs []string
	longText := strings.Repeat("高并发订单锁超时排查上下文摘要", 15) // >120 runes
	for i := range 10 {
		thID := domain.NewID()
		ts := now.Add(-time.Duration(i+1) * time.Hour)
		if err := rawStore.Threads().CreateThread(ctx, scope, domain.Thread{
			ID: thID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID,
			Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: fmt.Sprintf("Valid-%d", i),
			OriginMaskID: "mask-a", SourceChannel: "feishu:work", CreatedAt: ts, UpdatedAt: ts,
		}); err != nil {
			t.Fatalf("CreateThread valid %d: %v", i, err)
		}
		if _, err := rawStore.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID: domain.NewID(), ThreadID: thID, Origin: "channel", UserText: longText, CreatedAt: ts, UpdatedAt: ts,
		}); err != nil {
			t.Fatalf("CreateTurn valid %d: %v", i, err)
		}
		role := domain.ChannelBindingThreadCandidate
		if i == 0 {
			role = domain.ChannelBindingThreadDefault
		}
		if err := rawStore.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
			Channel: "feishu:work", SessionKey: "oc_chat_a", ThreadID: thID, Role: role, LastRoutedAt: ts, CreatedAt: ts,
		}); err != nil {
			t.Fatalf("UpsertChannelBindingThread valid %d: %v", i, err)
		}
		validIDs = append(validIDs, thID)
	}

	// Forbidden threads that MUST NEVER leak into candidates for (feishu:work, oc_chat_a, default, mask-a):
	excludedIDs := map[string]string{}
	addExcluded := func(label, ch, sk, space, mask string, state domain.ThreadState, age time.Duration, matterState domain.MatterState) {
		id := domain.NewID()
		ts := now.Add(-age)
		if err := rawStore.Threads().CreateThread(ctx, scope, domain.Thread{
			ID: id, SpaceID: space, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: state,
			Title: "EXCLUDED-" + label, OriginMaskID: mask, SourceChannel: ch, CreatedAt: ts, UpdatedAt: ts,
		}); err != nil {
			t.Fatalf("CreateThread excluded %s: %v", label, err)
		}
		if err := rawStore.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
			Channel: ch, SessionKey: sk, ThreadID: id, Role: domain.ChannelBindingThreadCandidate, LastRoutedAt: ts, CreatedAt: ts,
		}); err != nil {
			t.Fatalf("UpsertChannelBindingThread excluded %s: %v", label, err)
		}
		if matterState != "" {
			if err := rawStore.Matters().CreateMatter(ctx, scope, domain.Matter{
				ID: domain.NewID(), SpaceID: space, OwnerUserID: scope.UserID, ThreadID: id,
				Title: "Matter-" + label, State: matterState, CreatedAt: ts, UpdatedAt: ts,
			}); err != nil {
				t.Fatalf("CreateMatter excluded %s: %v", label, err)
			}
		}
		excludedIDs[id] = label
	}
	addExcluded("other_chat", "feishu:work", "oc_chat_other", domain.DefaultSpaceID, "mask-a", domain.ThreadStateOpen, time.Minute, "")
	addExcluded("other_channel", "feishu:personal", "oc_chat_a", domain.DefaultSpaceID, "mask-a", domain.ThreadStateOpen, time.Minute, "")
	addExcluded("other_mask", "feishu:work", "oc_chat_a", domain.DefaultSpaceID, "mask-b", domain.ThreadStateOpen, time.Minute, "")
	addExcluded("other_space", "feishu:work", "oc_chat_a", "space-other", "mask-a", domain.ThreadStateOpen, time.Minute, "")
	addExcluded("archived", "feishu:work", "oc_chat_a", domain.DefaultSpaceID, "mask-a", domain.ThreadStateArchived, time.Minute, "")
	addExcluded("done_matter", "feishu:work", "oc_chat_a", domain.DefaultSpaceID, "mask-a", domain.ThreadStateOpen, time.Minute, domain.MatterStateDone)
	addExcluded("canceled_matter", "feishu:work", "oc_chat_a", domain.DefaultSpaceID, "mask-a", domain.ThreadStateOpen, time.Minute, domain.MatterStateCanceled)
	addExcluded("stale_15d", "feishu:work", "oc_chat_a", domain.DefaultSpaceID, "mask-a", domain.ThreadStateOpen, 15*24*time.Hour, "")

	enabled := true
	if err := rawStore.Routing().UpsertChannelBinding(ctx, scope, domain.ChannelBinding{
		Channel: "feishu:work", SessionKey: "oc_chat_a", ChatID: "oc_chat_a", ChatType: "p2p",
		ActiveThreadID: validIDs[0], Prefs: domain.ChannelBindingPrefs{MultiThreadEnabled: &enabled}, UpdatedAt: now.Add(-30 * time.Minute),
	}); err != nil {
		t.Fatalf("UpsertChannelBinding: %v", err)
	}

	// Reset query counters right before ResolveInboundRoute!
	cThreads.listThreadsCalls.Store(0)
	cThreads.listLatestTurnsCalls.Store(0)
	cThreads.listTurnsByThreadCalls.Store(0)
	cMatters.listByThreadsCalls.Store(0)
	cRuns.listActiveCalls.Store(0)
	cGates.listOpenByMattersCalls.Store(0)

	if _, err := svc.ResolveInboundRoute(ctx, scope, RouteInboundChannelInput{
		Channel: "feishu:work", SessionKey: "oc_chat_a", ChatID: "oc_chat_a", ChatType: "p2p",
		SpaceID: domain.DefaultSpaceID, MaskID: "mask-a", MessageText: "请帮我评估新的缓存架构改动影响面和回滚策略",
	}); err != nil {
		t.Fatalf("ResolveInboundRoute: %v", err)
	}

	if cls.callCount() != 1 {
		t.Fatalf("expected 1 classifier call, got %d", cls.callCount())
	}
	cls.mu.Lock()
	cands := cls.lastCandidates
	cls.mu.Unlock()
	if len(cands) != maxChannelRouteCandidates {
		t.Fatalf("expected candidate list capped at %d, got %d", maxChannelRouteCandidates, len(cands))
	}
	for _, c := range cands {
		if reason, forbidden := excludedIDs[c.ThreadID]; forbidden {
			t.Fatalf("isolation violation: excluded thread (%s) leaked into candidates: %+v", reason, c)
		}
		if c.LastUserExcerpt == "" || len([]rune(c.LastUserExcerpt)) > maxCandidateUserExcerpt {
			t.Fatalf("expected non-empty LastUserExcerpt <= %d runes, got %q (%d)", maxCandidateUserExcerpt, c.LastUserExcerpt, len([]rune(c.LastUserExcerpt)))
		}
	}
	// Assert strict batch queries (ZERO N+1 per-candidate queries!).
	if cThreads.listThreadsCalls.Load() != 1 || cMatters.listByThreadsCalls.Load() != 1 ||
		cRuns.listActiveCalls.Load() != 1 || cThreads.listLatestTurnsCalls.Load() != 1 || cThreads.listTurnsByThreadCalls.Load() != 0 {
		t.Fatalf("N+1 detected: ListThreads=%d ListMattersByThreads=%d ListActiveRuns=%d ListLatestTurns=%d ListTurnsByThread=%d",
			cThreads.listThreadsCalls.Load(), cMatters.listByThreadsCalls.Load(), cRuns.listActiveCalls.Load(),
			cThreads.listLatestTurnsCalls.Load(), cThreads.listTurnsByThreadCalls.Load())
	}
}

func TestW6B1AutoArchiveIdleSingleTurnCandidateAndDefaultRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w6b1-gc.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := NewService(st, obs.NewMetrics())
	svc.now = func() time.Time { return now }

	oldAt := now.Add(-30 * time.Hour)
	defID := domain.NewID()
	cand1ID := domain.NewID()
	for _, th := range []domain.Thread{
		{ID: defID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Default", CreatedAt: oldAt, UpdatedAt: oldAt},
		{ID: cand1ID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Idle1Turn", CreatedAt: oldAt, UpdatedAt: oldAt},
	} {
		if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
			t.Fatalf("CreateThread: %v", err)
		}
	}
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID: domain.NewID(), ThreadID: cand1ID, Origin: "channel", UserText: "single turn", CreatedAt: oldAt, UpdatedAt: oldAt,
	}); err != nil {
		t.Fatalf("CreateTurn: %v", err)
	}
	if err := st.Routing().UpsertChannelBinding(ctx, scope, domain.ChannelBinding{
		Channel: "feishu:work", SessionKey: "oc_gc", ChatID: "oc_gc", ChatType: "p2p", ActiveThreadID: cand1ID, UpdatedAt: oldAt,
	}); err != nil {
		t.Fatalf("UpsertChannelBinding: %v", err)
	}
	if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
		Channel: "feishu:work", SessionKey: "oc_gc", ThreadID: defID, Role: domain.ChannelBindingThreadDefault, LastRoutedAt: oldAt, CreatedAt: oldAt,
	}); err != nil {
		t.Fatalf("UpsertChannelBindingThread default: %v", err)
	}
	if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
		Channel: "feishu:work", SessionKey: "oc_gc", ThreadID: cand1ID, Role: domain.ChannelBindingThreadCandidate, AutoCreated: true, LastRoutedAt: oldAt, CreatedAt: oldAt,
	}); err != nil {
		t.Fatalf("UpsertChannelBindingThread cand: %v", err)
	}

	archived, err := svc.ArchiveIdleSingleTurnChannelThreads(ctx, scope, now)
	if err != nil || archived != 1 {
		t.Fatalf("ArchiveIdleSingleTurnChannelThreads: archived=%d err=%v", archived, err)
	}
	gotCand, err := st.Threads().GetThread(ctx, scope, cand1ID)
	if err != nil || gotCand.State != domain.ThreadStateArchived {
		t.Fatalf("expected cand1 archived, got %+v err=%v", gotCand, err)
	}
	gotDef, err := st.Threads().GetThread(ctx, scope, defID)
	if err != nil || gotDef.State != domain.ThreadStateOpen {
		t.Fatalf("default thread must NEVER be auto-archived, got %+v err=%v", gotDef, err)
	}

	// Next inbound message after active candidate was auto-archived restores the existing open default thread!
	res, err := svc.ResolveInboundRoute(ctx, scope, RouteInboundChannelInput{
		Channel: "feishu:work", SessionKey: "oc_gc", ChatID: "oc_gc", ChatType: "p2p", SpaceID: domain.DefaultSpaceID, MessageText: "回来了",
	})
	if err != nil || res.Thread.ID != defID {
		t.Fatalf("expected fallback to existing open default thread %s, got %s err=%v", defID, res.Thread.ID, err)
	}
}

type w6b1SecretStore map[string][]byte

func (m w6b1SecretStore) PutSecret(context.Context, domain.AuthScope, string, string, string, []byte) error {
	return nil
}
func (m w6b1SecretStore) ListSecrets(context.Context, domain.AuthScope, string) ([]domain.SecretMetadata, error) {
	return nil, nil
}
func (m w6b1SecretStore) DeleteSecret(context.Context, domain.AuthScope, string, string) error {
	return nil
}
func (m w6b1SecretStore) ResolveSecret(_ context.Context, _ domain.AuthScope, _, name string) ([]byte, error) {
	if v, ok := m[name]; ok {
		return v, nil
	}
	return nil, domain.ErrNotFound
}

// TestW6B1ExternalSafeMaskNeverCallsJev verifies that bindings wearing an external_safe visitor mask
// force local_only triage mode and never send visitor content to third-party Jev (design §4.4).
func TestW6B1ExternalSafeMaskNeverCallsJev(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w6b1-extmask.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.Masks().CreateChannelMask(ctx, scope, domain.ChannelMask{
		ID: "visitor-mask", DisplayName: "外部接待", Visibility: domain.VisibilityExternalSafe, Enabled: true, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateChannelMask: %v", err)
	}

	var jevHits atomic.Int32
	fakeJev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		jevHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer fakeJev.Close()

	svc := NewService(st, obs.NewMetrics())
	svc.now = func() time.Time { return now }
	svc.SetSecretStore(w6b1SecretStore{SecretNameJevAPIKey: []byte("fake-jev-key")})
	svc.SetTriageConfig(domain.TriageConfig{
		Mode:      domain.TriageModeJevAndLocal,
		JevURL:    fakeJev.URL,
		TimeoutMS: 1000,
	})

	in := RouteInboundChannelInput{
		Channel: "feishu:ext", SessionKey: "oc_ext_1", ChatID: "oc_ext_1", ChatType: "p2p",
		SpaceID: domain.DefaultSpaceID, MaskID: "visitor-mask", MessageText: "你好",
	}
	if _, err := svc.ResolveInboundRoute(ctx, scope, in); err != nil {
		t.Fatalf("init route: %v", err)
	}
	enabled := true
	if _, err := svc.UpdateChannelBindingPrefs(ctx, scope, in, nil, nil, nil, &enabled); err != nil {
		t.Fatalf("enable multi_thread: %v", err)
	}

	now = now.Add(30 * time.Minute)
	in.MessageText = "请帮我检查一下对外合作接口的鉴权文档和回调地址规范"
	res, err := svc.ResolveInboundRoute(ctx, scope, in)
	if err != nil {
		t.Fatalf("ext route: %v", err)
	}
	if jevHits.Load() != 0 {
		t.Fatalf("external_safe mask MUST NOT send visitor messages to Jev, got %d hits", jevHits.Load())
	}
	// Opus P1-1: external_safe with no local LLM falls back to heuristic -> MUST stay on activeThread without spawning.
	if res.CreatedNewThread || res.DecisionRule != "classifier_fallback" {
		t.Fatalf("expected classifier_fallback stay when external_safe has no local LLM, got created=%v rule=%q", res.CreatedNewThread, res.DecisionRule)
	}

	// Opus P1-2: if mask lookup fails (e.g. mask deleted), fail closed without ever calling Jev!
	if err := st.Masks().DeleteChannelMask(ctx, scope, "visitor-mask"); err != nil {
		t.Fatalf("DeleteChannelMask: %v", err)
	}
	now = now.Add(30 * time.Minute)
	resDeleted, err := svc.ResolveInboundRoute(ctx, scope, in)
	if err != nil {
		t.Fatalf("ext route after mask delete: %v", err)
	}
	if jevHits.Load() != 0 {
		t.Fatalf("missing mask MUST fail closed with 0 Jev hits, got %d", jevHits.Load())
	}
	if resDeleted.DecisionRule != "mask_lookup_failed" || resDeleted.Thread.ID != res.Thread.ID {
		t.Fatalf("expected mask_lookup_failed staying on %s, got rule=%q thread=%s", res.Thread.ID, resDeleted.DecisionRule, resDeleted.Thread.ID)
	}
}

// TestW6B1HeuristicNeverSplitsOrBounces verifies Opus P1-1: when no model classifier is configured
// (heuristic-only fallback with empty fallbackReason), neither heavy-keyword follow-ups nor long
// plain follow-ups ever split into a new thread or bounce back to the default thread.
func TestW6B1HeuristicNeverSplitsOrBounces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w6b1-heur.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := NewService(st, obs.NewMetrics())
	svc.now = func() time.Time { return now }
	// No Jev key, no LocalLLM configured -> runClassifier uses HeuristicClassifier with fallbackReason="".
	svc.SetTriageConfig(domain.TriageConfig{Mode: domain.TriageModeJevAndLocal, TimeoutMS: 500})

	in := RouteInboundChannelInput{
		Channel: "feishu:work", SessionKey: "oc_heur", ChatID: "oc_heur", ChatType: "p2p", SpaceID: domain.DefaultSpaceID,
	}
	defRes, err := svc.ResolveInboundRoute(ctx, scope, in)
	if err != nil {
		t.Fatalf("init route: %v", err)
	}
	enabled := true
	if _, err := svc.UpdateChannelBindingPrefs(ctx, scope, in, nil, nil, nil, &enabled); err != nil {
		t.Fatalf("enable multi_thread: %v", err)
	}

	// Explicitly switch to a second topic thread via /new so bouncing back to default would be detectable.
	candTh, _, err := svc.ResetChannelBinding(ctx, scope, in.Channel, in.SessionKey, in.ChatID, "", in.ChatType, in.SpaceID, "new_topic", "订单超时", "")
	if err != nil {
		t.Fatalf("ResetChannelBinding: %v", err)
	}
	if candTh.ID == defRes.Thread.ID {
		t.Fatalf("expected distinct new_topic thread")
	}

	cases := []struct {
		name string
		text string
	}{
		{name: "heavy_keywords", text: "刚才那个第二步的超时处理有问题，帮我修复一下并补上完整的单元测试"},
		{name: "long_no_keywords", text: "那么第三步也请继续展开说明一下具体的边界情况和可能遇到的线上现象"},
	}
	for _, tc := range cases {
		now = now.Add(30 * time.Minute)
		in.MessageText = tc.text
		got, rErr := svc.ResolveInboundRoute(ctx, scope, in)
		if rErr != nil {
			t.Fatalf("%s: ResolveInboundRoute: %v", tc.name, rErr)
		}
		if got.Thread.ID != candTh.ID || got.CreatedNewThread || got.DecisionRule != "classifier_fallback" {
			t.Fatalf("%s: expected stay on %s with classifier_fallback, got thread=%s created=%v rule=%q",
				tc.name, candTh.ID, got.Thread.ID, got.CreatedNewThread, got.DecisionRule)
		}
	}

	// P2-4: attachment-only message after >15m idle stays on active thread without calling classifier.
	now = now.Add(45 * time.Minute)
	attRes, err := svc.ResolveInboundRoute(ctx, scope, RouteInboundChannelInput{
		Channel: in.Channel, SessionKey: in.SessionKey, ChatID: in.ChatID, ChatType: "p2p",
		SpaceID: domain.DefaultSpaceID, MessageText: "", HasAttachments: true,
	})
	if err != nil || attRes.Thread.ID != candTh.ID || attRes.DecisionRule != "attachment_only_guard" {
		t.Fatalf("attachment-only >15m: expected attachment_only_guard on %s, got thread=%s rule=%q err=%v",
			candTh.ID, attRes.Thread.ID, attRes.DecisionRule, err)
	}
}

// TestW6B1QuoteArchivedMemberReopensAndNonMemberFallsBack verifies Opus P1-3: quoting an
// auto-archived member topic reopens it transparently (SendThreadTurn succeeds), while quoting an
// archived non-member or terminal Matter falls back safely to the active thread with a note.
func TestW6B1QuoteArchivedMemberReopensAndNonMemberFallsBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w6b1-p13.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := NewService(st, obs.NewMetrics())
	svc.now = func() time.Time { return now }

	oldAt := now.Add(-30 * time.Hour)
	defID := domain.NewID()
	candID := domain.NewID()
	externalArchivedID := domain.NewID()
	for _, th := range []domain.Thread{
		{ID: defID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Default", CreatedAt: oldAt, UpdatedAt: oldAt},
		{ID: candID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "ArchivedCand", CreatedAt: oldAt, UpdatedAt: oldAt},
		{ID: externalArchivedID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateArchived, Title: "OtherArchived", CreatedAt: oldAt, UpdatedAt: oldAt},
	} {
		if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
			t.Fatalf("CreateThread(%s): %v", th.Title, err)
		}
	}
	if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
		ID: domain.NewID(), ThreadID: candID, Origin: "channel", UserText: "one", CreatedAt: oldAt, UpdatedAt: oldAt,
	}); err != nil {
		t.Fatalf("CreateTurn: %v", err)
	}
	if err := st.Routing().UpsertChannelBinding(ctx, scope, domain.ChannelBinding{
		Channel: "feishu:work", SessionKey: "oc_p13", ChatID: "oc_p13", ChatType: "p2p", ActiveThreadID: defID, UpdatedAt: oldAt,
	}); err != nil {
		t.Fatalf("UpsertChannelBinding: %v", err)
	}
	if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
		Channel: "feishu:work", SessionKey: "oc_p13", ThreadID: defID, Role: domain.ChannelBindingThreadDefault, LastRoutedAt: oldAt, CreatedAt: oldAt,
	}); err != nil {
		t.Fatalf("UpsertChannelBindingThread default: %v", err)
	}
	if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
		Channel: "feishu:work", SessionKey: "oc_p13", ThreadID: candID, Role: domain.ChannelBindingThreadCandidate, AutoCreated: true, LastRoutedAt: oldAt, CreatedAt: oldAt,
	}); err != nil {
		t.Fatalf("UpsertChannelBindingThread cand: %v", err)
	}
	if err := st.Routing().RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
		Channel: "feishu:work", ExternalMessageID: "om_cand_1", ThreadID: candID, CreatedAt: oldAt,
	}); err != nil {
		t.Fatalf("RecordChannelMessageRef cand: %v", err)
	}
	if err := st.Routing().RecordChannelMessageRef(ctx, scope, domain.ChannelMessageRef{
		Channel: "feishu:work", ExternalMessageID: "om_ext_arch", ThreadID: externalArchivedID, CreatedAt: oldAt,
	}); err != nil {
		t.Fatalf("RecordChannelMessageRef ext: %v", err)
	}

	// Auto-archive candID after 24h idle.
	archived, err := svc.ArchiveIdleSingleTurnChannelThreads(ctx, scope, now)
	if err != nil || archived != 1 {
		t.Fatalf("ArchiveIdleSingleTurnChannelThreads: archived=%d err=%v", archived, err)
	}

	// 1. Quoting a message inside the auto-archived member thread reopens it cleanly.
	resReopen, err := svc.ResolveInboundRoute(ctx, scope, RouteInboundChannelInput{
		Channel: "feishu:work", SessionKey: "oc_p13", ChatID: "oc_p13", ChatType: "p2p",
		SpaceID: domain.DefaultSpaceID, ParentMessageID: "om_cand_1", MessageText: "继续补充一点",
	})
	if err != nil || resReopen.Thread.ID != candID || resReopen.Thread.State != domain.ThreadStateOpen || resReopen.DecisionRule != "message_ref_reopened" {
		t.Fatalf("expected reopened member thread %s, got id=%s state=%s rule=%q err=%v",
			candID, resReopen.Thread.ID, resReopen.Thread.State, resReopen.DecisionRule, err)
	}

	// 2. Quoting an archived non-member thread falls back safely to active binding with RoutingNote (never 409).
	resFallback, err := svc.ResolveInboundRoute(ctx, scope, RouteInboundChannelInput{
		Channel: "feishu:work", SessionKey: "oc_p13", ChatID: "oc_p13", ChatType: "p2p",
		SpaceID: domain.DefaultSpaceID, ParentMessageID: "om_ext_arch", MessageText: "再看下这个",
	})
	if err != nil || resFallback.Thread.ID != candID || resFallback.Thread.State != domain.ThreadStateOpen || resFallback.RoutingNote == "" {
		t.Fatalf("expected fallback to open thread %s with note, got id=%s state=%s note=%q err=%v",
			candID, resFallback.Thread.ID, resFallback.Thread.State, resFallback.RoutingNote, err)
	}
}

// TestW6B1AutoArchiveProtectsChildMattersWakeupsAndManualNew verifies Opus P1-4, P2-1, and P2-6:
// threads with non-terminal child matters, scheduled thread.wakeup timers, or manual /new creation
// are NEVER auto-archived, and default thread survives beyond >32 candidates.
func TestW6B1AutoArchiveProtectsChildMattersWakeupsAndManualNew(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w6b1-p14.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	svc := NewService(st, obs.NewMetrics())
	svc.now = func() time.Time { return now }

	oldAt := now.Add(-30 * time.Hour)
	defID := domain.NewID()
	withChildMatterID := domain.NewID()
	withWakeupID := domain.NewID()
	manualNewID := domain.NewID()
	eligibleID := domain.NewID()

	for _, th := range []domain.Thread{
		{ID: defID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "Default", CreatedAt: oldAt, UpdatedAt: oldAt},
		{ID: withChildMatterID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "HasChildMatter", CreatedAt: oldAt, UpdatedAt: oldAt},
		{ID: withWakeupID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "HasWakeup", CreatedAt: oldAt, UpdatedAt: oldAt},
		{ID: manualNewID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "ManualNew", CreatedAt: oldAt, UpdatedAt: oldAt},
		{ID: eligibleID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: "EligibleAuto", CreatedAt: oldAt, UpdatedAt: oldAt},
	} {
		if err := st.Threads().CreateThread(ctx, scope, th); err != nil {
			t.Fatalf("CreateThread(%s): %v", th.Title, err)
		}
		if _, err := st.Threads().CreateTurn(ctx, scope, domain.Turn{
			ID: domain.NewID(), ThreadID: th.ID, Origin: "channel", UserText: "turn", CreatedAt: oldAt, UpdatedAt: oldAt,
		}); err != nil {
			t.Fatalf("CreateTurn(%s): %v", th.Title, err)
		}
	}
	if err := st.Routing().UpsertChannelBinding(ctx, scope, domain.ChannelBinding{
		Channel: "feishu:work", SessionKey: "oc_p14", ChatID: "oc_p14", ChatType: "p2p", ActiveThreadID: eligibleID, UpdatedAt: oldAt,
	}); err != nil {
		t.Fatalf("UpsertChannelBinding: %v", err)
	}
	if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
		Channel: "feishu:work", SessionKey: "oc_p14", ThreadID: defID, Role: domain.ChannelBindingThreadDefault, LastRoutedAt: oldAt, CreatedAt: oldAt,
	}); err != nil {
		t.Fatalf("Upsert default: %v", err)
	}
	for _, entry := range []struct {
		id   string
		auto bool
	}{
		{withChildMatterID, true},
		{withWakeupID, true},
		{manualNewID, false},
		{eligibleID, true},
	} {
		if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
			Channel: "feishu:work", SessionKey: "oc_p14", ThreadID: entry.id, Role: domain.ChannelBindingThreadCandidate, AutoCreated: entry.auto, LastRoutedAt: oldAt, CreatedAt: oldAt,
		}); err != nil {
			t.Fatalf("Upsert cand %s: %v", entry.id, err)
		}
	}

	// Non-terminal child matter referencing withChildMatterID via origin_thread_id.
	childThreadID := domain.NewID()
	if err := st.Threads().CreateThread(ctx, scope, domain.Thread{
		ID: childThreadID, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID, Kind: domain.ThreadKindMatter, State: domain.ThreadStateOpen, Title: "ChildMatterThread", CreatedAt: oldAt, UpdatedAt: oldAt,
	}); err != nil {
		t.Fatalf("CreateThread child: %v", err)
	}
	if err := st.Matters().CreateMatter(ctx, scope, domain.Matter{
		ID: domain.NewID(), SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID,
		ThreadID: childThreadID, OriginThreadID: withChildMatterID,
		Title: "ChildWaiting", State: domain.MatterStateWaitingHuman, CreatedAt: oldAt, UpdatedAt: oldAt,
	}); err != nil {
		t.Fatalf("CreateMatter child: %v", err)
	}

	// Pending scheduled thread.wakeup timer targeting withWakeupID.
	if err := st.Outbox().ScheduleTimer(ctx, scope, domain.Timer{
		ID:          domain.NewID(),
		TenantID:    scope.TenantID,
		Kind:        TimerKindThreadWakeup,
		State:       domain.TimerStateScheduled,
		Key:         "wakeup:" + withWakeupID + ":1",
		PayloadJSON: []byte(fmt.Sprintf(`{"thread_id":%q,"reason":"check deploy"}`, withWakeupID)),
		FireAt:      now.Add(2 * time.Hour),
		CreatedAt:   oldAt,
		UpdatedAt:   oldAt,
	}); err != nil {
		t.Fatalf("ScheduleTimer wakeup: %v", err)
	}

	archived, err := svc.ArchiveIdleSingleTurnChannelThreads(ctx, scope, now)
	if err != nil || archived != 1 {
		t.Fatalf("expected exactly 1 archived (eligibleID), got archived=%d err=%v", archived, err)
	}
	for _, mustStayOpen := range []struct {
		name string
		id   string
	}{
		{"default", defID},
		{"child_matter_origin", withChildMatterID},
		{"pending_wakeup", withWakeupID},
		{"manual_new", manualNewID},
	} {
		got, gErr := st.Threads().GetThread(ctx, scope, mustStayOpen.id)
		if gErr != nil || got.State != domain.ThreadStateOpen {
			t.Fatalf("%s (%s) must remain open, got state=%s err=%v", mustStayOpen.name, mustStayOpen.id, got.State, gErr)
		}
	}
	if got, gErr := st.Threads().GetThread(ctx, scope, eligibleID); gErr != nil || got.State != domain.ThreadStateArchived {
		t.Fatalf("eligibleID should be archived, got state=%s err=%v", got.State, gErr)
	}

	// P2-1: Add 40 newer candidates (>32 limit) and verify default thread is STILL found and restored!
	for i := range 40 {
		tid := domain.NewID()
		ts := now.Add(-time.Duration(40-i) * time.Minute)
		if err := st.Threads().CreateThread(ctx, scope, domain.Thread{
			ID: tid, SpaceID: domain.DefaultSpaceID, OwnerUserID: scope.UserID,
			Kind: domain.ThreadKindTopic, State: domain.ThreadStateOpen, Title: fmt.Sprintf("Extra-%d", i),
			CreatedAt: ts, UpdatedAt: ts,
		}); err != nil {
			t.Fatalf("CreateThread extra %d: %v", i, err)
		}
		if err := st.Routing().UpsertChannelBindingThread(ctx, scope, domain.ChannelBindingThread{
			Channel: "feishu:work", SessionKey: "oc_p14", ThreadID: tid, Role: domain.ChannelBindingThreadCandidate,
			AutoCreated: true, LastRoutedAt: ts, CreatedAt: ts,
		}); err != nil {
			t.Fatalf("Upsert extra %d: %v", i, err)
		}
	}
	resRestore, err := svc.ResolveInboundRoute(ctx, scope, RouteInboundChannelInput{
		Channel: "feishu:work", SessionKey: "oc_p14", ChatID: "oc_p14", ChatType: "p2p",
		SpaceID: domain.DefaultSpaceID, MessageText: "继续",
	})
	if err != nil || resRestore.Thread.ID != defID {
		t.Fatalf("P2-1: expected default thread %s restored even with >32 newer candidates, got %s rule=%q err=%v",
			defID, resRestore.Thread.ID, resRestore.DecisionRule, err)
	}
}
