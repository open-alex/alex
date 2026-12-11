package engine

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	// DefaultJevEndpoint is TypeSafe AI's System-1 calibrated classification endpoint.
	DefaultJevEndpoint = "https://api.typesafe.ai/v1/systemone"
	// DefaultJevModel selects the latest System-1 Jev model unless overridden.
	DefaultJevModel = "jev-latest"
	// DefaultLocalLLMURL points to a local OpenAI-compatible server (Ollama/MLX/vLLM).
	DefaultLocalLLMURL = "http://127.0.0.1:11434/v1/chat/completions"
	// DefaultTriageTimeoutMS bounds System-1 classification latency before graceful fallback.
	DefaultTriageTimeoutMS = 2000

	// TriageSecretSpace is the dedicated system Vault space storing triage provider keys.
	TriageSecretSpace = "system"
	// SecretNameJevAPIKey is the Vault secret name holding the TypeSafe Jev API key.
	SecretNameJevAPIKey = "JEV_API_KEY"
	// SecretNameLocalLLMAPIKey is the optional Vault secret name for an OpenAI-compatible endpoint.
	SecretNameLocalLLMAPIKey = "LOCAL_LLM_API_KEY"

	choiceNewStream = "__new_stream__"
	choiceEphemeral = "__ephemeral__"

	maxTriageResponseBytes = 512 * 1024
)

// TriageCandidate summarizes one active non-main Stream supplied to System-1 classification.
type TriageCandidate struct {
	ThreadID   string
	Title      string
	StatusLine string
	Group      string
}

// ClassifierOutput captures calibrated routing probabilities returned by a System-1 classifier.
type ClassifierOutput struct {
	Backend           string
	TargetChoice      string             // candidate ThreadID, choiceNewStream, or choiceEphemeral
	TargetConfidence  float64            // 0..1 calibrated confidence for TargetChoice
	CandidateProbs    map[string]float64 // candidate ThreadID -> probability
	IsStatusInquiry   float64            // P(user is only asking status/progress, do not disturb worker)
	NeedsHeavyTools   float64            // P(requires repo/shell/multi-step worker execution)
	IsOneShotLookup   float64            // P(single read-only fact check, do not pollute sidebar)
	IsMultiIntent     float64            // P(message bundles 2+ independent tasks to split concurrently)
	ShouldCrystallize float64            // P(focused multi-turn Front-Desk exchange should become a Stream)
}

// TopicClassifier is the narrow System-1 classification port (Jev, local small model, or heuristic).
type TopicClassifier interface {
	Classify(ctx context.Context, prompt string, candidates []TriageCandidate, recentEphemeralCount int) (ClassifierOutput, error)
}

// SplitSubtask describes one concurrent subtask extracted from a multi-intent prompt.
type SplitSubtask struct {
	Title  string `json:"title"`
	Prompt string `json:"prompt"`
}

// EvidenceCandidate is a compact text chunk passed to parallel System-1 evidence scoring.
type EvidenceCandidate struct {
	ID      string
	Title   string
	Heading string
	Snippet string
}

// EvidenceScorer scores how directly each candidate chunk answers a knowledge query in one parallel batch.
type EvidenceScorer interface {
	ScoreEvidence(ctx context.Context, query string, candidates []EvidenceCandidate) (map[string]float64, error)
}

// DistilledOwnerHint represents a candidate L0 profile update extracted during topic sedimentation.
type DistilledOwnerHint struct {
	Field        string `json:"field"` // preferences | active_projects | location | timezone
	ProposedText string `json:"proposed_text"`
	Reason       string `json:"reason"`
}

// DistilledTopic captures the structured L1 archive card and optional L0 suggestions produced from a completed stream.
type DistilledTopic struct {
	Title            string               `json:"title"`
	Aliases          []string             `json:"aliases,omitempty"`
	Summary          string               `json:"summary"`
	Decisions        []string             `json:"decisions,omitempty"`
	Pitfalls         []string             `json:"pitfalls,omitempty"`
	OwnerSuggestions []DistilledOwnerHint `json:"owner_suggestions,omitempty"`
}

// KnowledgeLLMHelper provides optional fast-model query expansion and topic distillation
// with clean deterministic fallbacks when offline or tripped.
type KnowledgeLLMHelper interface {
	ExpandSearchQueries(ctx context.Context, query string) ([]string, error)
	DistillTopic(ctx context.Context, title, transcript string) (DistilledTopic, error)
}

// RepoProfileEnrichInput supplies bounded repository facts, sibling repositories, and related
// Brain knowledge snippets to an optional fast LLM for semantic profiling and soft-dependency inference.
type RepoProfileEnrichInput struct {
	RepoSlug      string
	RepoName      string
	VCSType       string
	TopEntries    []string
	Languages     map[string]int
	Manifests     []string
	DocSummary    string
	RecentCommits []string
	SiblingRepos  []string
	BrainContext  string
}

// RepoProfileEnrichOutput captures optional fast-LLM semantic summary, normalized tags, and
// soft cross-repository relations (each carrying provenance evidence).
type RepoProfileEnrichOutput struct {
	Summary           string                 `json:"summary"`
	Tags              []string               `json:"tags"`
	InferredRelations []domain.BrainRelation `json:"inferred_relations"`
}

// RepoProfileEnricher is an optional narrow interface implemented by OpenAICompatClient.
type RepoProfileEnricher interface {
	EnrichRepoProfile(ctx context.Context, in RepoProfileEnrichInput) (RepoProfileEnrichOutput, error)
}

// TriageTextGenerator provides lightweight, low-latency text helpers complementing System-1:
// multi-intent splitting, concise Stream titling, direct quick answers, and status summaries.
type TriageTextGenerator interface {
	AnswerQuick(ctx context.Context, prompt, hubSnapshot, brainContext string) (string, error)
	SplitAndTitle(ctx context.Context, prompt string) ([]SplitSubtask, error)
	GenerateTitle(ctx context.Context, prompt string) (string, error)
}

// JevClassifier calls TypeSafe AI's System-1 endpoint (POST /v1/systemone) using stdlib net/http.
type JevClassifier struct {
	Endpoint string
	Model    string
	APIKey   string
	Client   *http.Client
}

type jevRequest struct {
	Model     string         `json:"model"`
	State     string         `json:"state"`
	Questions map[string]any `json:"questions"`
}

type jevAnswer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
	Noul          float64            `json:"noul"`
}

type jevResponse struct {
	Model   string               `json:"model"`
	Answers map[string]jevAnswer `json:"answers"`
}

// Classify evaluates target stream matching and four parallel Noul gates in one System-1 HTTP round-trip.
func (c *JevClassifier) Classify(ctx context.Context, prompt string, candidates []TriageCandidate, recentEphemeralCount int) (ClassifierOutput, error) {
	if strings.TrimSpace(c.APIKey) == "" {
		return ClassifierOutput{}, errors.New("jev api key not configured")
	}
	endpoint := strings.TrimSpace(c.Endpoint)
	if endpoint == "" {
		endpoint = DefaultJevEndpoint
	}
	model := strings.TrimSpace(c.Model)
	if model == "" {
		model = DefaultJevModel
	}
	httpClient := c.Client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}

	criteria := make(map[string]string, len(candidates)+2)
	for _, cand := range candidates {
		desc := strings.TrimSpace(cand.Title)
		if cand.StatusLine != "" {
			desc += " — " + strings.TrimSpace(cand.StatusLine)
		}
		if desc == "" {
			desc = cand.ThreadID
		}
		criteria[cand.ThreadID] = desc
	}
	criteria[choiceNewStream] = "A brand new multi-step task, investigation, design, coding work, or distinct topic unrelated to any active stream above"
	criteria[choiceEphemeral] = "A quick standalone Q&A, greeting, status overview, or one-shot fact lookup that does not belong to an existing stream and does not need a persistent topic"

	questions := map[string]any{
		"target_stream": map[string]any{
			"type":         "choice",
			"instructions": "Which active stream does this user message refer to, or is it a new stream / ephemeral front-desk message?",
			"criteria":     criteria,
		},
		"is_status_inquiry": map[string]any{
			"type":         "noul",
			"instructions": "Is the user ONLY asking for the status, progress, conclusion, or link of an existing task (without giving new instructions or changes)?",
			"criteria": map[string]string{
				"true":  "User only wants to check progress, status, or summary without modifying or instructing the worker",
				"false": "User is giving new instructions, adding requirements, asking a new question, or requesting action",
			},
		},
		"needs_heavy_tools": map[string]any{
			"type":         "noul",
			"instructions": "Does fulfilling this message require reading code/files, running shell commands, editing repositories, or multi-step autonomous work?",
			"criteria": map[string]string{
				"true":  "Requires codebase inspection, terminal commands, code changes, debugging, or deep research",
				"false": "Can be answered directly in 1-2 seconds from conversation/workspace state or general knowledge",
			},
		},
		"is_one_shot_lookup": map[string]any{
			"type":         "noul",
			"instructions": "Is this a narrow single-fact read-only lookup (e.g. checking one config value, one file constant, one status) rather than an ongoing multi-turn topic?",
			"criteria": map[string]string{
				"true":  "Single narrow fact check whose answer can be posted inline without creating a persistent topic",
				"false": "Broader task, code modification, design discussion, or ongoing topic worth tracking separately",
			},
		},
		"is_multi_intent": map[string]any{
			"type":         "noul",
			"instructions": "Does this single message bundle 2 or more independent tasks/topics that should be split and executed concurrently?",
			"criteria": map[string]string{
				"true":  "Contains 2 or more distinct unrelated tasks or requests in one message",
				"false": "Focuses on a single topic, task, or question",
			},
		},
	}
	if recentEphemeralCount >= 2 {
		questions["should_crystallize"] = map[string]any{
			"type":         "noul",
			"instructions": "After multiple consecutive turns in the front-desk, is this message deepening a focused substantive topic worth promoting into its own persistent stream?",
			"criteria": map[string]string{
				"true":  "Deepening a concrete technical/planning topic across turns",
				"false": "Casual small talk, unrelated question, or quick status check",
			},
		}
	}

	var stateBuf strings.Builder
	stateBuf.WriteString("User message:\n")
	stateBuf.WriteString(prompt)
	if len(candidates) > 0 {
		stateBuf.WriteString("\n\nActive streams:\n")
		for _, cand := range candidates {
			fmt.Fprintf(&stateBuf, "- [%s] %s (%s): %s\n", cand.ThreadID, cand.Title, cand.Group, cand.StatusLine)
		}
	}

	reqBody, err := json.Marshal(jevRequest{
		Model:     model,
		State:     stateBuf.String(),
		Questions: questions,
	})
	if err != nil {
		return ClassifierOutput{}, fmt.Errorf("jev.marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return ClassifierOutput{}, fmt.Errorf("jev.request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return ClassifierOutput{}, fmt.Errorf("jev.do: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			return
		}
	}()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTriageResponseBytes))
	if err != nil {
		return ClassifierOutput{}, fmt.Errorf("jev.read: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ClassifierOutput{}, fmt.Errorf("jev HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var parsed jevResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return ClassifierOutput{}, fmt.Errorf("jev.unmarshal: %w", err)
	}
	targetAns := parsed.Answers["target_stream"]
	candProbs := make(map[string]float64, len(targetAns.Probabilities))
	for _, cand := range candidates {
		if p, ok := targetAns.Probabilities[cand.ThreadID]; ok {
			candProbs[cand.ThreadID] = p
		}
	}
	backendName := "jev"
	if parsed.Model != "" {
		backendName = "jev (" + parsed.Model + ")"
	}
	return ClassifierOutput{
		Backend:           backendName,
		TargetChoice:      targetAns.Choice,
		TargetConfidence:  targetAns.Confidence,
		CandidateProbs:    candProbs,
		IsStatusInquiry:   parsed.Answers["is_status_inquiry"].Noul,
		NeedsHeavyTools:   parsed.Answers["needs_heavy_tools"].Noul,
		IsOneShotLookup:   parsed.Answers["is_one_shot_lookup"].Noul,
		IsMultiIntent:     parsed.Answers["is_multi_intent"].Noul,
		ShouldCrystallize: parsed.Answers["should_crystallize"].Noul,
	}, nil
}

// ScoreEvidence evaluates all candidate chunks in parallel in a single Jev /v1/systemone call.
func (c *JevClassifier) ScoreEvidence(ctx context.Context, query string, candidates []EvidenceCandidate) (map[string]float64, error) {
	if strings.TrimSpace(c.APIKey) == "" {
		return nil, errors.New("jev api key not configured")
	}
	if len(candidates) == 0 {
		return map[string]float64{}, nil
	}
	endpoint := strings.TrimSpace(c.Endpoint)
	if endpoint == "" {
		endpoint = DefaultJevEndpoint
	}
	model := strings.TrimSpace(c.Model)
	if model == "" {
		model = DefaultJevModel
	}
	httpClient := c.Client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}

	var state strings.Builder
	fmt.Fprintf(&state, "Query: %s\n\nCandidate Knowledge Chunks:\n", strings.TrimSpace(query))
	questions := make(map[string]any, len(candidates))
	keyToID := make(map[string]string, len(candidates))
	for i, cand := range candidates {
		qKey := fmt.Sprintf("chunk_%d", i)
		keyToID[qKey] = cand.ID
		fmt.Fprintf(&state, "[%s] %s", qKey, cand.Title)
		if cand.Heading != "" {
			fmt.Fprintf(&state, " > %s", cand.Heading)
		}
		fmt.Fprintf(&state, "\n%s\n\n", truncateRunes(strings.TrimSpace(cand.Snippet), 420))
		questions[qKey] = map[string]any{
			"type":         "noul",
			"instructions": fmt.Sprintf("Does candidate chunk [%s] provide concrete, directly relevant evidence that helps answer the query?", qKey),
			"criteria": map[string]string{
				"true":  "Contains concrete facts, decisions, code context, or procedures directly relevant to answering the query",
				"false": "Unrelated, tangentially overlapping by keyword only, or adds no useful evidence for the query",
			},
		}
	}

	body, err := json.Marshal(jevRequest{
		Model:     model,
		State:     state.String(),
		Questions: questions,
	})
	if err != nil {
		return nil, fmt.Errorf("jev.score.marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("jev.score.request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jev.score.do: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			return
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTriageResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("jev.score.read: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("jev.score HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed jevResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("jev.score.unmarshal: %w", err)
	}
	scores := make(map[string]float64, len(candidates))
	for qKey, id := range keyToID {
		if ans, ok := parsed.Answers[qKey]; ok {
			scores[id] = ans.Noul
		}
	}
	return scores, nil
}

// OpenAICompatClient calls any OpenAI-compatible /v1/chat/completions endpoint (Ollama, MLX, vLLM,
// OpenRouter, OpenAI, or Gemini OpenAI-compat) for lightweight text generation and fallback classification.
type OpenAICompatClient struct {
	Endpoint string
	Model    string
	APIKey   string
	Client   *http.Client
}

type openAIChatMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIChatReq struct {
	Model          string          `json:"model"`
	Messages       []openAIChatMsg `json:"messages"`
	Temperature    float64         `json:"temperature"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
	ResponseFormat map[string]any  `json:"response_format,omitempty"`
}

type openAIChatResp struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func (c *OpenAICompatClient) complete(ctx context.Context, systemPrompt, userPrompt string, maxTokens int, jsonMode bool) (string, error) {
	endpoint := strings.TrimSpace(c.Endpoint)
	if endpoint == "" || strings.TrimSpace(c.Model) == "" {
		return "", errors.New("local openai-compatible endpoint or model not configured")
	}
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint = strings.TrimRight(endpoint, "/") + "/chat/completions"
	}
	httpClient := c.Client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 8 * time.Second}
	}
	reqPayload := openAIChatReq{
		Model: strings.TrimSpace(c.Model),
		Messages: []openAIChatMsg{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		Temperature: 0.1,
		MaxTokens:   maxTokens,
	}
	if jsonMode {
		reqPayload.ResponseFormat = map[string]any{"type": "json_object"}
	}
	body, err := json.Marshal(reqPayload)
	if err != nil {
		return "", fmt.Errorf("local_llm.marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("local_llm.request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(c.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("local_llm.do: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			return
		}
	}()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTriageResponseBytes))
	if err != nil {
		return "", fmt.Errorf("local_llm.read: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("local_llm HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var parsed openAIChatResp
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("local_llm.unmarshal: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("local_llm returned empty choices")
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), nil
}

// Classify acts as a privacy-preserving or fallback System-1 classifier via structured JSON output.
func (c *OpenAICompatClient) Classify(ctx context.Context, prompt string, candidates []TriageCandidate, recentEphemeralCount int) (ClassifierOutput, error) {
	// Static prefix first for maximal KV/Prompt Cache reuse across concurrent requests.
	const sys = `You are a fast, strict System-1 router for a personal AI workspace.
Return ONLY valid JSON with fields:
{
  "target_stream": "<exact thread_id from candidates, or __new_stream__, or __ephemeral__>",
  "target_confidence": 0.0-1.0,
  "candidate_probs": {"<thread_id>": 0.0-1.0},
  "is_status_inquiry": 0.0-1.0,
  "needs_heavy_tools": 0.0-1.0,
  "is_one_shot_lookup": 0.0-1.0,
  "is_multi_intent": 0.0-1.0,
  "should_crystallize": 0.0-1.0
}
Rules:
- If ambiguous between 2 active streams, give both realistic close probabilities (e.g. 0.48 and 0.44) so the UI asks the user instead of guessing.
- Set is_status_inquiry >= 0.8 when user ONLY asks progress/status/results of an existing stream.
- Set is_one_shot_lookup >= 0.8 for a single narrow read-only fact check.
- Set is_multi_intent >= 0.8 only when the message bundles 2+ independent tasks.`

	var b strings.Builder
	b.WriteString("Active streams:\n")
	if len(candidates) == 0 {
		b.WriteString("(none)\n")
	} else {
		for _, cand := range candidates {
			fmt.Fprintf(&b, "- id=%s | title=%s | group=%s | status=%s\n", cand.ThreadID, cand.Title, cand.Group, cand.StatusLine)
		}
	}
	fmt.Fprintf(&b, "Recent consecutive ephemeral front-desk turns: %d\n\nUser message:\n%s", recentEphemeralCount, prompt)

	text, err := c.complete(ctx, sys, b.String(), 320, true)
	if err != nil {
		return ClassifierOutput{}, err
	}
	text = stripJSONFence(text)
	var parsed struct {
		TargetStream      string             `json:"target_stream"`
		TargetConfidence  float64            `json:"target_confidence"`
		CandidateProbs    map[string]float64 `json:"candidate_probs"`
		IsStatusInquiry   float64            `json:"is_status_inquiry"`
		NeedsHeavyTools   float64            `json:"needs_heavy_tools"`
		IsOneShotLookup   float64            `json:"is_one_shot_lookup"`
		IsMultiIntent     float64            `json:"is_multi_intent"`
		ShouldCrystallize float64            `json:"should_crystallize"`
	}
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return ClassifierOutput{}, fmt.Errorf("local_llm.parse_classify: %w", err)
	}
	return ClassifierOutput{
		Backend:           "local (" + c.Model + ")",
		TargetChoice:      parsed.TargetStream,
		TargetConfidence:  parsed.TargetConfidence,
		CandidateProbs:    parsed.CandidateProbs,
		IsStatusInquiry:   parsed.IsStatusInquiry,
		NeedsHeavyTools:   parsed.NeedsHeavyTools,
		IsOneShotLookup:   parsed.IsOneShotLookup,
		IsMultiIntent:     parsed.IsMultiIntent,
		ShouldCrystallize: parsed.ShouldCrystallize,
	}, nil
}

// AnswerQuick produces a concise 1-2s direct answer in Front-Desk using live Hub state and Brain snippets.
func (c *OpenAICompatClient) AnswerQuick(ctx context.Context, prompt, hubSnapshot, brainContext string) (string, error) {
	const sys = "You are Alex's calm, concise personal chief-of-staff in the Front-Desk. Alex is a self-hosted multi-node, multi-harness agent orchestration hub: 'node' refers to registered Alex compute nodes (not Node.js unless explicitly specified), and 'stream/topic/matter' refers to background agent work threads. Answer directly in the user's language using the provided workspace state and memory snippets. If the user sends only a brief ambiguous fragment (e.g. a single keyword), briefly ask what concrete action they want in the context of their registered nodes/projects. Be accurate, never fabricate code/facts not present, and keep it brief."
	var b strings.Builder
	if hubSnapshot != "" {
		b.WriteString("[Live Workspace State]\n")
		b.WriteString(hubSnapshot)
		b.WriteString("\n\n")
	}
	if brainContext != "" {
		b.WriteString("[Relevant Memory]\n")
		b.WriteString(brainContext)
		b.WriteString("\n\n")
	}
	b.WriteString("[User]\n")
	b.WriteString(prompt)
	return c.complete(ctx, sys, b.String(), 600, false)
}

// SplitAndTitle splits a composite multi-intent user message into 2-3 independent subtasks with concise titles.
func (c *OpenAICompatClient) SplitAndTitle(ctx context.Context, prompt string) ([]SplitSubtask, error) {
	const sys = `Split the user's multi-intent message into 2 to 3 independent concurrent tasks.
Return ONLY valid JSON: {"tasks":[{"title":"6-12字简洁中文或英文标题","prompt":"完整可独立执行的子任务描述"}]}`
	text, err := c.complete(ctx, sys, prompt, 500, true)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Tasks []SplitSubtask `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(stripJSONFence(text)), &parsed); err != nil {
		return nil, fmt.Errorf("local_llm.parse_split: %w", err)
	}
	out := make([]SplitSubtask, 0, len(parsed.Tasks))
	for _, t := range parsed.Tasks {
		t.Title = strings.TrimSpace(t.Title)
		t.Prompt = strings.TrimSpace(t.Prompt)
		if t.Prompt != "" {
			if t.Title == "" {
				t.Title = deriveConciseTitle(t.Prompt)
			}
			out = append(out, t)
		}
	}
	if len(out) < 2 {
		return nil, errors.New("local_llm produced fewer than 2 subtasks")
	}
	return out, nil
}

// GenerateTitle produces a crisp, informative Stream title summarizing the task's core goal.
// Uses a generous token budget so reasoning-capable lightweight models (e.g. Flash Lite)
// never exhaust output tokens before producing the title.
func (c *OpenAICompatClient) GenerateTitle(ctx context.Context, prompt string) (string, error) {
	const sys = `You are naming a conversation thread for a developer workspace sidebar.
Summarize the concrete goal and subject into ONE concise, scannable title:
- 6 to 16 Chinese characters (or 3 to 7 English words)
- Strip filler/context prefixes such as "帮我", "在 xxx 项目中", "做第 N 个", "请检查", repo owner/slug boilerplate
- Preserve concrete feature/module names (e.g. "alex doctor 定时唤醒统计", "清理未引用前端视图", "飞书原生富文本适配")
- Output ONLY the plain title on a single line: no quotes, no markdown, no bullets, no trailing punctuation or ellipsis.`
	raw, err := c.complete(ctx, sys, truncateRunes(strings.TrimSpace(prompt), 1600), 256, false)
	if err != nil {
		return "", err
	}
	title := cleanGeneratedTitle(raw)
	if title == "" {
		return "", errors.New("local_llm returned empty title")
	}
	return truncateRunes(title, 28), nil
}

func cleanGeneratedTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		// Prefer the first non-empty line if the model emitted extra commentary.
		for line := range strings.SplitSeq(s, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				s = trimmed
				break
			}
		}
	}
	s = strings.NewReplacer("**", "", "__", "", "`", "", "~~", "").Replace(s)
	s = strings.TrimLeft(s, "#-•*0123456789.、 ")
	s = strings.Trim(s, "\"'“”‘’《》【】[]()（）` ")
	s = strings.TrimRight(s, "。！？.!?;；…")
	return strings.TrimSpace(s)
}

// ExpandSearchQueries generates 3-5 concise synonym/alias search terms when initial BM25 hits are sparse.
func (c *OpenAICompatClient) ExpandSearchQueries(ctx context.Context, query string) ([]string, error) {
	const sys = `Generate 3 to 5 concise alternative search keywords/aliases (Chinese or English) for a personal technical knowledge base query. Return ONLY JSON: {"queries":["term1","term2","term3"]}.`
	text, err := c.complete(ctx, sys, "Query: "+strings.TrimSpace(query), 180, true)
	if err != nil {
		return nil, err
	}
	text = stripJSONFence(text)
	var parsed struct {
		Queries []string `json:"queries"`
	}
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return nil, fmt.Errorf("local_llm.parse_expand: %w", err)
	}
	out := make([]string, 0, min(len(parsed.Queries), 5))
	for _, q := range parsed.Queries {
		if clean := strings.TrimSpace(q); clean != "" {
			out = append(out, clean)
		}
		if len(out) >= 5 {
			break
		}
	}
	return out, nil
}

// DistillTopic extracts a compact L1 archive card and optional candidate L0 profile suggestions from a completed thread.
func (c *OpenAICompatClient) DistillTopic(ctx context.Context, title, transcript string) (DistilledTopic, error) {
	const sys = `You distill a completed personal AI workspace conversation into a crisp L1 archive knowledge card.
Return ONLY valid JSON:
{
  "title": "concise topic title",
  "aliases": ["keyword1", "alias2"],
  "summary": "2-4 sentence summary of outcome",
  "decisions": ["concrete decision or architecture choice"],
  "pitfalls": ["failure or caveat to remember"],
  "owner_suggestions": [
    {"field": "preferences|active_projects|location|timezone", "proposed_text": "short durable preference or project", "reason": "why this matters long term"}
  ]
}
Only include owner_suggestions if the user explicitly stated a durable personal preference, project, or location update; otherwise return [].`
	userMsg := fmt.Sprintf("Topic Title: %s\n\nConversation Transcript:\n%s", strings.TrimSpace(title), truncateRunes(transcript, 8000))
	text, err := c.complete(ctx, sys, userMsg, 700, true)
	if err != nil {
		return DistilledTopic{}, err
	}
	text = stripJSONFence(text)
	var out DistilledTopic
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return DistilledTopic{}, fmt.Errorf("local_llm.parse_distill: %w", err)
	}
	if strings.TrimSpace(out.Title) == "" {
		out.Title = strings.TrimSpace(title)
	}
	return out, nil
}

// EnrichRepoProfile uses the configured small LLM to synthesize a crisp repository summary,
// normalized tech-stack/domain tags, and evidence-backed soft cross-repository relations.
func (c *OpenAICompatClient) EnrichRepoProfile(ctx context.Context, in RepoProfileEnrichInput) (RepoProfileEnrichOutput, error) {
	const sys = `You profile a software repository or project directory for a personal engineering knowledge base.
Return ONLY valid JSON:
{
  "summary": "2-3 concise sentences explaining purpose, architecture, and key entrypoints",
  "tags": ["lowercase-tag-1", "tag-2"],
  "inferred_relations": [
    {"type": "calls|depends_on|documents|references", "target": "repo:<sibling-slug>", "confidence": 0.75, "evidence": "relative/doc/or/file/path"}
  ]
}
Rules:
- Keep tags concise (3-8 lowercase tags: languages, frameworks, domain).
- Only emit inferred_relations targeting listed sibling repos when supported by concrete evidence from docs/Brain context; otherwise return [].`

	var b strings.Builder
	fmt.Fprintf(&b, "Repository: %s (slug=%s, vcs=%s)\n", strings.TrimSpace(in.RepoName), strings.TrimSpace(in.RepoSlug), strings.TrimSpace(in.VCSType))
	if len(in.TopEntries) > 0 {
		fmt.Fprintf(&b, "Top entries: %s\n", strings.Join(in.TopEntries, ", "))
	}
	if len(in.Manifests) > 0 {
		fmt.Fprintf(&b, "Manifests: %s\n", strings.Join(in.Manifests, ", "))
	}
	if len(in.SiblingRepos) > 0 {
		fmt.Fprintf(&b, "Sibling repositories in same Space: %s\n", strings.Join(in.SiblingRepos, ", "))
	}
	if len(in.RecentCommits) > 0 {
		fmt.Fprintf(&b, "Recent commits:\n- %s\n", strings.Join(in.RecentCommits, "\n- "))
	}
	if strings.TrimSpace(in.DocSummary) != "" {
		fmt.Fprintf(&b, "\nRepository docs excerpt:\n%s\n", truncateRunes(in.DocSummary, 3000))
	}
	if strings.TrimSpace(in.BrainContext) != "" {
		fmt.Fprintf(&b, "\nRelated Brain docs:\n%s\n", truncateRunes(in.BrainContext, 2000))
	}

	text, err := c.complete(ctx, sys, b.String(), 600, true)
	if err != nil {
		return RepoProfileEnrichOutput{}, err
	}
	text = stripJSONFence(text)
	var out RepoProfileEnrichOutput
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return RepoProfileEnrichOutput{}, fmt.Errorf("profile_llm.parse: %w", err)
	}
	out.Summary = strings.TrimSpace(out.Summary)
	return out, nil
}

// HeuristicClassifier provides deterministic 0ms classification when neither Jev nor a local LLM is configured.
type HeuristicClassifier struct{}

// Classify applies lightweight deterministic lexical rules over active stream titles and intent cues.
func (HeuristicClassifier) Classify(_ context.Context, prompt string, candidates []TriageCandidate, _ int) (ClassifierOutput, error) {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	out := ClassifierOutput{
		Backend:        "heuristic (fallback)",
		TargetChoice:   choiceNewStream,
		CandidateProbs: make(map[string]float64, len(candidates)),
	}

	// 1. Score active candidates by title keyword overlap.
	type scored struct {
		id    string
		score float64
	}
	var matches []scored
	for _, c := range candidates {
		s := lexicalTitleMatch(lower, strings.ToLower(c.Title))
		if s > 0 {
			matches = append(matches, scored{id: c.ThreadID, score: s})
		}
	}
	slices.SortFunc(matches, func(a, b scored) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return 0
	})
	if len(matches) >= 2 && matches[0].score >= 0.35 && matches[1].score >= 0.35 && (matches[0].score-matches[1].score) < 0.15 {
		out.TargetChoice = matches[0].id
		out.TargetConfidence = 0.48
		out.CandidateProbs[matches[0].id] = 0.48
		out.CandidateProbs[matches[1].id] = 0.44
	} else if len(matches) >= 1 && matches[0].score >= 0.50 {
		out.TargetChoice = matches[0].id
		out.TargetConfidence = 0.84
		out.CandidateProbs[matches[0].id] = 0.84
		if len(matches) >= 2 {
			out.CandidateProbs[matches[1].id] = matches[1].score * 0.4
		}
	}

	// 2. Status inquiry cues.
	for _, kw := range []string{"怎么样了", "进度", "好了没", "修好", "跑完", "状态如何", "status", "progress"} {
		if strings.Contains(lower, kw) {
			out.IsStatusInquiry = 0.88
			break
		}
	}

	// 3. Multi-intent conjunction cues.
	if hasMultiIntentCue(prompt) {
		out.IsMultiIntent = 0.85
		out.NeedsHeavyTools = 0.82
		return out, nil
	}

	// 4. Heavy tool vs quick status vs one-shot lookup cues.
	for _, kw := range []string{"待拍板", "哪些事", "汇总", "总览", "今天有啥", "有什么待"} {
		if strings.Contains(lower, kw) {
			out.TargetChoice = choiceEphemeral
			out.NeedsHeavyTools = 0.10
			return out, nil
		}
	}
	for _, kw := range []string{"查下", "看下", "多久", "在哪里", "哪一行", "多少"} {
		if strings.Contains(lower, kw) && len([]rune(prompt)) < 80 {
			out.NeedsHeavyTools = 0.80
			out.IsOneShotLookup = 0.82
			return out, nil
		}
	}
	for _, kw := range []string{"修改", "修复", "重构", "实现", "审计", "设计", "方案", "拉分支", "写一个", "搭建", "排查", "fix", "implement", "refactor", "audit"} {
		if strings.Contains(lower, kw) {
			out.NeedsHeavyTools = 0.90
			out.IsOneShotLookup = 0.15
			return out, nil
		}
	}
	if len([]rune(prompt)) <= 24 {
		out.TargetChoice = choiceEphemeral
		out.NeedsHeavyTools = 0.25
		return out, nil
	}
	out.NeedsHeavyTools = 0.78
	out.IsOneShotLookup = 0.70
	return out, nil
}

func lexicalTitleMatch(promptLower, titleLower string) float64 {
	if titleLower == "" || promptLower == "" {
		return 0
	}
	if strings.Contains(promptLower, titleLower) {
		return 0.95
	}
	tokens := extractMeaningfulTokens(titleLower)
	if len(tokens) == 0 {
		return 0
	}
	hits := 0
	for _, tok := range tokens {
		if strings.Contains(promptLower, tok) {
			hits++
		}
	}
	if hits == 0 {
		return 0
	}
	return float64(hits) / float64(len(tokens))
}

func extractMeaningfulTokens(s string) []string {
	repl := strings.NewReplacer(":", " ", "：", " ", "-", " ", "_", " ", "/", " ", "，", " ", "。", " ", "（", " ", "）", " ", "(", " ", ")", " ")
	parts := strings.Fields(repl.Replace(s))
	var out []string
	for _, p := range parts {
		runes := []rune(p)
		if len(runes) < 2 {
			continue
		}
		if len(runes) <= 6 {
			out = append(out, p)
			continue
		}
		// Split longer CJK phrases into overlapping 2-rune shingles for reliable partial matching.
		for i := 0; i+2 <= len(runes); i += 2 {
			out = append(out, string(runes[i:i+2]))
		}
	}
	return out
}

func hasMultiIntentCue(prompt string) bool {
	for _, sep := range []string{"另外", "顺便再", "；另外", "，另外", "同时做两件事", "两件事", "1.", "1、"} {
		if strings.Contains(prompt, sep) {
			if sep == "1." && !strings.Contains(prompt, "2.") {
				continue
			}
			if sep == "1、" && !strings.Contains(prompt, "2、") {
				continue
			}
			return true
		}
	}
	return false
}

func splitPromptHeuristically(prompt string) []SplitSubtask {
	for _, sep := range []string{"；另外", "，另外", "另外", "；顺便", "，顺便", "；"} {
		if idx := strings.Index(prompt, sep); idx > 0 {
			left := strings.TrimSpace(prompt[:idx])
			right := strings.TrimSpace(prompt[idx+len(sep):])
			if left != "" && right != "" {
				return []SplitSubtask{
					{Title: deriveConciseTitle(left), Prompt: left},
					{Title: deriveConciseTitle(right), Prompt: right},
				}
			}
		}
	}
	return []SplitSubtask{{Title: deriveConciseTitle(prompt), Prompt: strings.TrimSpace(prompt)}}
}

func deriveConciseTitle(prompt string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(prompt, "\n", " "))
	for {
		before := clean
		for _, prefix := range []string{"请帮我", "帮我", "顺便帮我", "顺便", "请", "我想让你", "能不能", "麻烦"} {
			clean = strings.TrimSpace(strings.TrimPrefix(clean, prefix))
		}
		// Strip leading project/repo framing like "在 Alex 项目（open-alex/alex）中..." or "在 xxx 仓库里..."
		// without matching sentences where "项目/仓库" appears later as an object clause (e.g. "在 host 上查看有哪些仓库的权限").
		if strings.HasPrefix(clean, "在") {
			afterZai := clean[len("在"):]
			for _, marker := range []string{"项目中", "项目里", "项目", "仓库中", "仓库里", "仓库"} {
				idx := strings.Index(afterZai, marker)
				if idx <= 0 || idx > 36 {
					continue
				}
				inner := strings.TrimSpace(afterZai[:idx])
				if inner == "" || strings.ContainsAny(inner, "上用看查有帮把给让到对里中的？?，,。;；\t") {
					continue
				}
				rest := strings.TrimSpace(afterZai[idx+len(marker):])
				// Also skip an immediately following parenthetical repo slug like "（org/repo）".
				if strings.HasPrefix(rest, "（") {
					if end := strings.Index(rest, "）"); end > 0 && end < 48 {
						rest = strings.TrimSpace(rest[end+len("）"):])
					}
				} else if strings.HasPrefix(rest, "(") {
					if end := strings.Index(rest, ")"); end > 0 && end < 48 {
						rest = strings.TrimSpace(rest[end+1:])
					}
				}
				hasExplicitLocative := strings.HasSuffix(marker, "中") || strings.HasSuffix(marker, "里")
				if !hasExplicitLocative && !strings.HasPrefix(rest, "中") && !strings.HasPrefix(rest, "里") &&
					!strings.HasPrefix(rest, "，") && !strings.HasPrefix(rest, ",") &&
					!strings.HasPrefix(rest, ":") && !strings.HasPrefix(rest, "：") {
					continue
				}
				rest = strings.TrimLeft(rest, "中里，,:： ")
				if rest != "" {
					clean = rest
				}
				break
			}
		}
		if clean == before {
			break
		}
	}
	if idx := strings.IndexAny(clean, "。！？\n;；"); idx > 0 && idx < 48 {
		clean = clean[:idx]
	}
	return truncateRunes(strings.TrimSpace(clean), 22)
}

func stripJSONFence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		if idx := strings.Index(s, "\n"); idx >= 0 {
			s = s[idx+1:]
		}
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	}
	return strings.TrimSpace(s)
}
