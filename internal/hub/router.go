package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/open-alex/alex/internal/domain"
)

const (
	routerConfigKey       = "router_config"
	defaultJevEndpoint    = "https://api.typesafe.ai/v1/systemone"
	defaultJevModel       = "jev-latest"
	secretNameJevKey      = "JEV_API_KEY"
	secretNameLocalLLMKey = "LOCAL_LLM_API_KEY"

	choiceNewSession  = "__new_session__"
	choiceStatusReply = "__status_reply__"
)

var threadIDRe = regexp.MustCompile(`thr_[0-9A-Za-z]+`)

type IntakeCandidate struct {
	ThreadID      domain.ThreadID
	Title         string
	Status        string
	SessionStatus domain.SessionStatus
	Harness       domain.HarnessKind
	UpdatedAt     time.Time
}

type IntakeScore struct {
	Action     string          // "new_session" | "append_warm" | "steer_running" | "status_reply"
	ThreadID   domain.ThreadID // set for append_warm / steer_running
	Confidence float64
	Backend    string
	Reason     string
}

// IntakeScorer scores a user prompt against legal active/warm threads.
type IntakeScorer interface {
	Score(ctx context.Context, prompt string, candidates []IntakeCandidate) (IntakeScore, error)
}

// HeuristicScorer provides deterministic, zero-network routing as default and graceful fallback.
type HeuristicScorer struct {
	Threshold float64
	NowFn     func() time.Time
}

func (s *HeuristicScorer) Score(_ context.Context, prompt string, candidates []IntakeCandidate) (IntakeScore, error) {
	threshold := s.Threshold
	if threshold <= 0 {
		threshold = 0.62
	}
	now := time.Now().UTC()
	if s.NowFn != nil {
		now = s.NowFn().UTC()
	}

	// 1. Explicit #thr_... or thr_... reference always wins.
	if m := threadIDRe.FindString(prompt); m != "" {
		tid := domain.ThreadID(m)
		for _, c := range candidates {
			if c.ThreadID == tid {
				act := "append_warm"
				if c.SessionStatus == domain.SessionRunning || c.Status == "running" {
					act = "steer_running"
				}
				return IntakeScore{
					Action:     act,
					ThreadID:   c.ThreadID,
					Confidence: 1.0,
					Backend:    "heuristic",
					Reason:     fmt.Sprintf("explicit thread reference %s", tid),
				}, nil
			}
		}
	}

	// 2. Concise status inquiry without disturbing active worker sessions.
	if isStatusInquiry(prompt) || progressInquiry(prompt) {
		return IntakeScore{
			Action:     "status_reply",
			Confidence: 0.90,
			Backend:    "heuristic",
			Reason:     "detected status/progress inquiry",
		}, nil
	}

	if len(candidates) == 0 {
		return IntakeScore{
			Action:     "new_session",
			Confidence: 1.0,
			Backend:    "heuristic",
			Reason:     "no active or warm threads available",
		}, nil
	}

	// 3. Lexical / identifier / CJK-bigram + recency overlap.
	promptTokens := tokenizeForRouting(prompt)
	var best IntakeCandidate
	bestScore := 0.0
	for _, c := range candidates {
		titleTokens := tokenizeForRouting(c.Title)
		overlap := tokenOverlapScore(promptTokens, titleTokens)
		// Small recency boost for very fresh threads (<= 5 min).
		age := now.Sub(c.UpdatedAt)
		recency := 0.0
		if age >= 0 && age <= 5*time.Minute {
			recency = 0.08
		}
		score := min(1.0, overlap+recency)
		if score > bestScore {
			bestScore = score
			best = c
		}
	}

	if bestScore >= threshold && best.ThreadID != "" {
		act := "append_warm"
		if best.SessionStatus == domain.SessionRunning || best.Status == "running" {
			act = "steer_running"
		}
		return IntakeScore{
			Action:     act,
			ThreadID:   best.ThreadID,
			Confidence: bestScore,
			Backend:    "heuristic",
			Reason:     fmt.Sprintf("matched %q (score=%.2f)", best.Title, bestScore),
		}, nil
	}
	return IntakeScore{
		Action:     "new_session",
		Confidence: max(0.0, 1.0-bestScore),
		Backend:    "heuristic",
		Reason:     fmt.Sprintf("no thread exceeded threshold %.2f (best=%.2f)", threshold, bestScore),
	}, nil
}

func isStatusInquiry(prompt string) bool {
	p := strings.ToLower(strings.TrimSpace(prompt))
	if len([]rune(p)) > 64 || hasWorkInstruction(p) {
		return false
	}
	keywords := []string{
		"status", "进度", "进展", "跑完", "还在跑", "怎么样了", "好了吗", "当前状态", "任务状态", "哪些在跑",
	}
	for _, kw := range keywords {
		if strings.Contains(p, kw) {
			return true
		}
	}
	return false
}

// A mention of "进度" or "跑完" in a work request must not short-circuit
// the original instruction with a status-only answer.
func hasWorkInstruction(text string) bool {
	if strings.ContainsAny(text, "「」“”`\n") {
		return true
	}
	for _, action := range []string{"等到", "之后", "再开始", "帮我改", "帮我修", "继续执行", "先不要", "先别", "修复", "调整", "增加", "实现", "接着做", "再继续", "再检查", "改一下", "git status", "进度页", "进度条"} {
		if strings.Contains(text, action) {
			return true
		}
	}
	return strings.Contains(text, "等") && (strings.Contains(text, "跑完") || strings.Contains(strings.ToLower(text), "ci"))
}

func tokenizeForRouting(s string) map[string]struct{} {
	out := make(map[string]struct{})
	var word strings.Builder
	var cjk []rune
	flushWord := func() {
		if word.Len() >= 2 {
			out[word.String()] = struct{}{}
		}
		word.Reset()
	}
	flushCJK := func() {
		if len(cjk) >= 2 {
			for i := 0; i < len(cjk)-1; i++ {
				out[string(cjk[i:i+2])] = struct{}{}
			}
		} else if len(cjk) == 1 {
			out[string(cjk)] = struct{}{}
		}
		cjk = cjk[:0]
	}
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-':
			flushCJK()
			word.WriteRune(r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return out
}

func tokenOverlapScore(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	if inter == 0 {
		return 0
	}
	denom := min(len(a), len(b))
	if denom == 0 {
		return 0
	}
	return float64(inter) / float64(denom)
}

// JevSystemOneScorer adapts TypeSafe AI System-1 (/v1/systemone) to IntakeScorer.
type JevSystemOneScorer struct {
	Endpoint  string
	Model     string
	APIKey    string
	Threshold float64
	Client    *http.Client
}

func (s *JevSystemOneScorer) Score(ctx context.Context, prompt string, candidates []IntakeCandidate) (IntakeScore, error) {
	if strings.TrimSpace(s.APIKey) == "" {
		return IntakeScore{}, errors.New("jev api key not configured")
	}
	endpoint := strings.TrimSpace(s.Endpoint)
	if endpoint == "" {
		endpoint = defaultJevEndpoint
	}
	model := strings.TrimSpace(s.Model)
	if model == "" {
		model = defaultJevModel
	}
	threshold := s.Threshold
	if threshold <= 0 {
		threshold = 0.62
	}
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 2500 * time.Millisecond}
	}

	criteria := make(map[string]string, len(candidates)+2)
	validIDs := make(map[string]IntakeCandidate, len(candidates))
	var stateBuf strings.Builder
	stateBuf.WriteString("Active/Warm Threads:\n")
	for _, c := range candidates {
		id := string(c.ThreadID)
		validIDs[id] = c
		criteria[id] = fmt.Sprintf("Follow-up belonging to thread %s (%s, status=%s)", id, c.Title, c.Status)
		fmt.Fprintf(&stateBuf, "- %s | %s | status=%s\n", id, c.Title, c.Status)
	}
	criteria[choiceNewSession] = "Unrelated or new task requiring a fresh session"
	criteria[choiceStatusReply] = "Short read-only status/progress inquiry that should not disturb workers"
	fmt.Fprintf(&stateBuf, "\nUser Message:\n%s\n", prompt)

	payload := map[string]any{
		"model": model,
		"state": stateBuf.String(),
		"questions": map[string]any{
			"route_target": map[string]any{
				"type":         "choice",
				"instructions": "Select the single best routing target for the user message.",
				"criteria":     criteria,
			},
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return IntakeScore{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return IntakeScore{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.APIKey)
	resp, err := client.Do(req)
	if err != nil {
		return IntakeScore{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return IntakeScore{}, err
	}
	if resp.StatusCode >= 300 {
		return IntakeScore{}, fmt.Errorf("jev HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed struct {
		Answers map[string]struct {
			Choice     string  `json:"choice"`
			Confidence float64 `json:"confidence"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return IntakeScore{}, err
	}
	ans, ok := parsed.Answers["route_target"]
	if !ok {
		return IntakeScore{}, errors.New("jev response missing route_target")
	}
	if ans.Choice == choiceStatusReply && ans.Confidence >= threshold {
		return IntakeScore{Action: "status_reply", Confidence: ans.Confidence, Backend: "jev", Reason: "jev classified as status inquiry"}, nil
	}
	if c, exists := validIDs[ans.Choice]; exists && ans.Confidence >= threshold {
		act := "append_warm"
		if c.SessionStatus == domain.SessionRunning || c.Status == "running" {
			act = "steer_running"
		}
		return IntakeScore{Action: act, ThreadID: c.ThreadID, Confidence: ans.Confidence, Backend: "jev", Reason: fmt.Sprintf("jev matched %s (%.2f)", c.ThreadID, ans.Confidence)}, nil
	}
	return IntakeScore{Action: "new_session", Confidence: ans.Confidence, Backend: "jev", Reason: fmt.Sprintf("jev chose %s (conf=%.2f)", ans.Choice, ans.Confidence)}, nil
}

// OpenAISmallModelScorer calls an OpenAI-compatible /v1/chat/completions endpoint (e.g., local Qwen-0.6B).
type OpenAISmallModelScorer struct {
	Endpoint  string
	Model     string
	APIKey    string
	Threshold float64
	Client    *http.Client
}

func (s *OpenAISmallModelScorer) Score(ctx context.Context, prompt string, candidates []IntakeCandidate) (IntakeScore, error) {
	endpoint := strings.TrimSpace(s.Endpoint)
	if endpoint == "" {
		return IntakeScore{}, errors.New("openai_small endpoint not configured")
	}
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint = strings.TrimRight(endpoint, "/") + "/chat/completions"
	}
	model := strings.TrimSpace(s.Model)
	if model == "" {
		model = "qwen2.5-0.5b-instruct"
	}
	threshold := s.Threshold
	if threshold <= 0 {
		threshold = 0.62
	}
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 3000 * time.Millisecond}
	}

	validIDs := make(map[string]IntakeCandidate, len(candidates))
	var list strings.Builder
	for _, c := range candidates {
		validIDs[string(c.ThreadID)] = c
		fmt.Fprintf(&list, "- %s: %s (status=%s)\n", c.ThreadID, c.Title, c.Status)
	}
	sys := "You are a strict session router. Reply ONLY with compact JSON: {\"choice\":\"<thread_id>|__new_session__|__status_reply__\",\"confidence\":0.0-1.0,\"reason\":\"short\"}."
	usr := fmt.Sprintf("Candidates:\n%s\nMessage: %s", list.String(), prompt)
	payload := map[string]any{
		"model":       model,
		"temperature": 0,
		"messages": []map[string]string{
			{"role": "system", "content": sys},
			{"role": "user", "content": usr},
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return IntakeScore{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return IntakeScore{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.APIKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return IntakeScore{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return IntakeScore{}, err
	}
	if resp.StatusCode >= 300 {
		return IntakeScore{}, fmt.Errorf("small model HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var chatResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &chatResp); err != nil || len(chatResp.Choices) == 0 {
		return IntakeScore{}, errors.New("invalid chat completions response")
	}
	content := strings.TrimSpace(chatResp.Choices[0].Message.Content)
	content = strings.TrimPrefix(content, "```json")
	content = strings.TrimPrefix(content, "```")
	content = strings.TrimSuffix(content, "```")
	content = strings.TrimSpace(content)
	var decision struct {
		Choice     string  `json:"choice"`
		Confidence float64 `json:"confidence"`
		Reason     string  `json:"reason"`
	}
	if err := json.Unmarshal([]byte(content), &decision); err != nil {
		return IntakeScore{}, fmt.Errorf("parse router json: %w", err)
	}
	if decision.Choice == choiceStatusReply && decision.Confidence >= threshold {
		return IntakeScore{Action: "status_reply", Confidence: decision.Confidence, Backend: "openai_small", Reason: decision.Reason}, nil
	}
	if c, exists := validIDs[decision.Choice]; exists && decision.Confidence >= threshold {
		act := "append_warm"
		if c.SessionStatus == domain.SessionRunning || c.Status == "running" {
			act = "steer_running"
		}
		return IntakeScore{Action: act, ThreadID: c.ThreadID, Confidence: decision.Confidence, Backend: "openai_small", Reason: decision.Reason}, nil
	}
	return IntakeScore{Action: "new_session", Confidence: decision.Confidence, Backend: "openai_small", Reason: decision.Reason}, nil
}

func (h *Hub) GetRouterConfig(ctx context.Context) domain.RouterConfig {
	cfg := domain.RouterConfig{
		Backend:             "heuristic",
		ConfidenceThreshold: 0.62,
		TimeoutMS:           2000,
	}
	if raw, err := h.store.GetSystemState(ctx, routerConfigKey); err == nil && strings.TrimSpace(raw) != "" {
		var saved domain.RouterConfig
		if json.Unmarshal([]byte(raw), &saved) == nil {
			if saved.Backend != "" {
				cfg.Backend = saved.Backend
			}
			cfg.Endpoint = saved.Endpoint
			cfg.Model = saved.Model
			if saved.ConfidenceThreshold > 0 {
				cfg.ConfidenceThreshold = saved.ConfidenceThreshold
			}
			if saved.TimeoutMS > 0 {
				cfg.TimeoutMS = saved.TimeoutMS
			}
		}
	}
	if h.vault != nil {
		switch cfg.Backend {
		case "jev":
			if v, _, err := h.vault.GetSecret(ctx, secretNameJevKey); err == nil && v != "" {
				cfg.HasAPIKey = true
			}
		case "openai_small":
			if v, _, err := h.vault.GetSecret(ctx, secretNameLocalLLMKey); err == nil && v != "" {
				cfg.HasAPIKey = true
			}
		}
	}
	return cfg
}

func (h *Hub) UpdateRouterConfig(ctx context.Context, cfg domain.RouterConfig, apiKey string) (domain.RouterConfig, error) {
	backend := strings.TrimSpace(cfg.Backend)
	if backend == "" {
		backend = "heuristic"
	}
	if !slices.Contains([]string{"heuristic", "jev", "openai_small"}, backend) {
		return domain.RouterConfig{}, fmt.Errorf("invalid router backend %q", backend)
	}
	thresh := cfg.ConfidenceThreshold
	if thresh <= 0 || thresh > 1 {
		thresh = 0.62
	}
	timeoutMS := cfg.TimeoutMS
	if timeoutMS <= 0 {
		timeoutMS = 2000
	}
	clean := domain.RouterConfig{
		Backend:             backend,
		Endpoint:            strings.TrimSpace(cfg.Endpoint),
		Model:               strings.TrimSpace(cfg.Model),
		ConfidenceThreshold: thresh,
		TimeoutMS:           timeoutMS,
	}
	if strings.TrimSpace(apiKey) != "" && h.vault != nil {
		secName := secretNameJevKey
		if backend == "openai_small" {
			secName = secretNameLocalLLMKey
		}
		if err := h.vault.SetSecret(ctx, secName, "router", strings.TrimSpace(apiKey)); err != nil {
			return domain.RouterConfig{}, err
		}
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return domain.RouterConfig{}, err
	}
	if err := h.store.SetSystemState(ctx, routerConfigKey, string(b)); err != nil {
		return domain.RouterConfig{}, err
	}
	out := h.GetRouterConfig(ctx)
	h.bus.Publish("router.updated", out)
	return out, nil
}

func (h *Hub) activeScorer(ctx context.Context) (IntakeScorer, time.Duration) {
	cfg := h.GetRouterConfig(ctx)
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	switch cfg.Backend {
	case "jev":
		var key string
		if h.vault != nil {
			key, _, _ = h.vault.GetSecret(ctx, secretNameJevKey)
		}
		if key != "" {
			return &JevSystemOneScorer{
				Endpoint:  cfg.Endpoint,
				Model:     cfg.Model,
				APIKey:    key,
				Threshold: cfg.ConfidenceThreshold,
			}, timeout
		}
	case "openai_small":
		var key string
		if h.vault != nil {
			key, _, _ = h.vault.GetSecret(ctx, secretNameLocalLLMKey)
		}
		if cfg.Endpoint != "" {
			return &OpenAISmallModelScorer{
				Endpoint:  cfg.Endpoint,
				Model:     cfg.Model,
				APIKey:    key,
				Threshold: cfg.ConfidenceThreshold,
			}, timeout
		}
	}
	return &HeuristicScorer{Threshold: cfg.ConfidenceThreshold, NowFn: h.now}, timeout
}

// This is a routing window, independent of the lifetime of a Hub or CLI process.
const feishuWarmWindow = 24 * time.Hour

// Explicit continuations outrank a similar old title. An unrelated short
// question only falls back to the latest DM if topic routing found nothing.
func dmFollowup(prompt string) (explicit, brief bool) {
	text := strings.ToLower(strings.TrimSpace(prompt))
	if text == "" || strings.HasPrefix(text, "/") || threadIDRe.MatchString(text) {
		return false, false
	}
	switch strings.TrimRight(text, " 。！!？?，,.~～") {
	case "你好", "您好", "hi", "hello", "继续", "接着", "continue":
		return true, false
	}
	// A user switching back from Web may explicitly refer to that turn.
	// The thread title and Feishu timeline cannot contain the Web-only text.
	for _, prefix := range []string{"接着说", "接着刚才", "接着上", "继续刚才", "继续上次", "继续上面", "继续这个", "刚才那", "刚才的", "刚刚那", "上条消息", "上一条", "你刚才", "你刚刚", "前面提到", "上面提到", "按刚才", "回到刚才", "what you just", "as we discussed", "continue from", "following up on"} {
		if strings.HasPrefix(text, prefix) {
			return true, false
		}
	}
	return false, len([]rune(text)) <= 16 && len(strings.Fields(text)) <= 4
}

func startsNewTopic(prompt string) bool {
	text := strings.ToLower(strings.TrimSpace(prompt))
	for _, prefix := range []string{"新任务", "新话题", "另起", "换个话题", "重新开始", "new task", "new topic", "start over"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

// At startup the local node can register before the machine holding the CLI
// session. Give the original node a bounded chance to reconnect before fallback.
func (h *Hub) waitForWarmNode(ctx context.Context, id domain.NodeID) error {
	remaining := time.Until(h.startedAt.Add(10 * time.Second))
	if id == "" || remaining <= 0 || h.nodes.IsOnline(id) {
		return nil
	}
	deadline := time.NewTimer(remaining)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return nil
		case <-tick.C:
			if h.nodes.IsOnline(id) {
				return nil
			}
		}
	}
}

// IntakeSend routes a prompt from the single-entry Intake console (or Feishu) to an active/warm thread,
// a live status snapshot, or a brand-new Session.
func (h *Hub) IntakeSend(ctx context.Context, req SendRequest) (SendResult, error) {
	var threads []domain.Thread
	var loadErr error
	if route := req.feishuRoute; route != nil {
		if req.ExternalChatID == "" {
			req.ExternalChatID = "main"
		}
		if route.BotScope == "" && (route.ChatType == "group" || route.ChatType == "topic") {
			req.ExternalChatID = domain.ExternalTrustDomain(route.ChatID)
		}
		threads, loadErr = h.store.ListFeishuBotThreads(ctx, route.ChatID, route.ChatType, route.FeishuThreadID, route.OwnerScope, route.BotScope, 20)
	} else {
		threads, loadErr = h.store.ListThreads(ctx, 20)
	}
	if loadErr != nil {
		return SendResult{}, loadErr
	}
	var warm domain.ThreadID
	candidates := make([]IntakeCandidate, 0, len(threads))
	for i, th := range threads {
		sess, err := h.store.GetLatestSessionByThread(ctx, th.ID)
		if err == nil && sess.Status == domain.SessionDetachedExternal {
			continue
		}
		if req.feishuRoute != nil {
			ch, err := h.store.GetChat(ctx, th.ChatID)
			if err != nil {
				return SendResult{}, err
			}
			if ch.ExternalChatID != req.ExternalChatID || (domain.IsExternalTrustDomain(req.ExternalChatID) && ch.TrustDomain != req.ExternalChatID) {
				continue
			}
			switch sess.Status {
			case domain.SessionCompleted, domain.SessionInterrupted:
				// Only the most recent conversation can supply an implicit continuation.
				// Never jump back past a detached or unresolved turn.
				if i == 0 && req.feishuRoute.ChatType == "p2p" && sess.CLISessionRef != "" &&
					h.now().Sub(th.UpdatedAt) <= feishuWarmWindow {
					warm = th.ID
				}
			case domain.SessionRunning:
				// Explicit and topical matches can steer a running turn as before.
			default:
				continue
			}
		}
		candidates = append(candidates, IntakeCandidate{
			ThreadID:      th.ID,
			Title:         th.Title,
			Status:        th.Status,
			SessionStatus: sess.Status,
			Harness:       sess.Harness,
			UpdatedAt:     th.UpdatedAt,
		})
	}

	explicit, brief := dmFollowup(req.Prompt)
	var score IntakeScore
	switch {
	case req.feishuRoute != nil && startsNewTopic(req.Prompt):
		score = IntakeScore{Action: "new_session", Backend: "heuristic", Reason: "explicit new topic", Confidence: 1}
	case explicit && !req.feishuQuoted && !req.ForceNewSession && req.feishuRoute != nil &&
		req.feishuRoute.ChatType == "p2p" && req.ThreadID == "" && !isStatusInquiry(req.Prompt):
		// warm is populated only from the newest eligible conversation in
		// this chat, topic and owner scope. Never fall back to a stale title.
		score = IntakeScore{Action: "new_session", Backend: "heuristic", Reason: "no resumable latest DM"}
		if warm != "" {
			score = IntakeScore{Action: "append_warm", ThreadID: warm, Backend: "heuristic", Reason: "explicit continuation of latest Feishu DM", Confidence: 1}
		}
	default:
		scorer, timeout := h.activeScorer(ctx)
		scoreCtx, cancel := context.WithTimeout(ctx, timeout)
		var err error
		score, err = scorer.Score(scoreCtx, req.Prompt, candidates)
		cancel()
		if err != nil {
			// Graceful fallback to deterministic heuristic scorer.
			fb := &HeuristicScorer{Threshold: h.GetRouterConfig(ctx).ConfidenceThreshold, NowFn: h.now}
			score, _ = fb.Score(ctx, req.Prompt, candidates)
			score.Reason = "fallback(" + err.Error() + "): " + score.Reason
		}
	}
	if score.Action == "status_reply" {
		summary := "Alex 在线。"
		if !domain.IsExternalTrustDomain(req.ExternalChatID) {
			summary = h.buildStatusSnapshot(ctx, candidates)
			if req.ownerBinding != "" && (req.ownerBinding == localWebBinding || (req.feishuRoute != nil && req.feishuRoute.ChatType == "p2p" && req.ownerBinding == feishuOwnerBinding(h.GetFeishuConfig(ctx)))) {
				summary = h.progressSummary(ctx, req.feishuRoute == nil)
			}
		}
		h.bus.Publish("intake.routed", map[string]any{
			"action":     score.Action,
			"backend":    score.Backend,
			"confidence": score.Confidence,
			"reason":     score.Reason,
		})
		return SendResult{
			RouteAction:     score.Action,
			RouteReason:     score.Reason,
			RouteBackend:    score.Backend,
			RouteConfidence: score.Confidence,
			StatusText:      summary,
		}, nil
	}

	if warm != "" && score.Action == "new_session" && score.Backend == "heuristic" &&
		!req.ForceNewSession && !startsNewTopic(req.Prompt) && (brief || (explicit && req.feishuQuoted)) {
		score = IntakeScore{Action: "append_warm", ThreadID: warm, Backend: "heuristic",
			Reason: "follow-up in the same Feishu DM"}
	}
	if (score.Action == "append_warm" || score.Action == "steer_running") && score.ThreadID != "" {
		if req.feishuRoute != nil {
			found := false
			for _, c := range candidates {
				if c.ThreadID == score.ThreadID {
					found = true
				}
			}
			if !found {
				return SendResult{}, fmt.Errorf("thread outside bot scope")
			}
		}
		req.ThreadID = score.ThreadID
	}
	res, err := h.Send(ctx, req)
	if err != nil {
		return SendResult{}, err
	}
	res.RouteAction = score.Action
	res.RouteReason = score.Reason
	res.RouteBackend = score.Backend
	res.RouteConfidence = score.Confidence
	h.bus.Publish("intake.routed", map[string]any{
		"action":     res.RouteAction,
		"thread_id":  res.ThreadID,
		"backend":    res.RouteBackend,
		"confidence": res.RouteConfidence,
		"reason":     res.RouteReason,
	})
	return res, nil
}

func (h *Hub) buildStatusSnapshot(ctx context.Context, candidates []IntakeCandidate) string {
	ag, _, _ := h.EnsureDefaults(ctx)
	st := h.slots.Status(ag.ID, ag.SlotCap)
	var b strings.Builder
	fmt.Fprintf(&b, "当前槽位 %d/%d（等待审批 %d，排队 %d）", st.Active, st.SlotCap, st.WaitingApproval, st.Queued)
	running := 0
	for _, c := range candidates {
		if c.Status == "running" || c.SessionStatus == domain.SessionRunning {
			running++
			fmt.Fprintf(&b, "\n- [运行中] %s (%s · %s)", c.Title, c.ThreadID, c.Harness)
		}
	}
	if running == 0 {
		b.WriteString("，当前无运行中会话。")
	}
	return b.String()
}
