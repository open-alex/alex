package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestScheduleJointTagRankingAndPreferences(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	nodes := []domain.Node{
		{
			ID:               "workstation-a",
			Name:             "Workstation A",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"agy", "claude-code", "codex"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "agy", Kind: "agy", AvailableModels: []string{"gemini-test"}, ModelsProbed: true},
				{ID: "claude-code", Kind: "claude-code", AvailableModels: []string{"claude-sonnet-4"}, ModelsProbed: true},
				{ID: "codex", Kind: "codex", AvailableModels: []string{"gpt-5-codex"}, ModelsProbed: true},
			},
			Capabilities: []string{"input_attachments"},
		},
		{
			ID:               "buildbox-b",
			Name:             "Buildbox B",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"claude-code", "codex"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", Kind: "claude-code", AvailableModels: []string{"claude-sonnet-4"}, ModelsProbed: true},
				{ID: "codex", Kind: "codex", AvailableModels: []string{"gpt-5-codex"}, ModelsProbed: true},
			},
			Capabilities: []string{"input_attachments"},
		},
	}
	profiles := []domain.CapabilityProfile{
		{
			ID:                "general-multimodal",
			Name:              "General",
			HarnessInstanceID: "agy",
			Tags:              []string{"general", "docs", "multimodal"},
			SupportsVision:    true,
			Priority:          100,
			IsDefault:         true,
			Enabled:           true,
		},
		{
			ID:                "deep-coding",
			Name:              "Deep Coding",
			HarnessInstanceID: "claude-code",
			Model:             "claude-sonnet-4",
			Tags:              []string{"coding", "refactor"},
			FallbackIDs:       []string{"strict-review"},
			Priority:          110,
			Enabled:           true,
		},
		{
			ID:                "strict-review",
			Name:              "Strict Review",
			HarnessInstanceID: "codex",
			Tags:              []string{"review", "security"},
			Priority:          120,
			Enabled:           true,
		},
	}

	// PreferTags selects deep-coding; PreferredNodeID (+28) must beat WarmSessionNodeID (+25).
	res, err := ScheduleJoint(nodes, nil, profiles, ScheduleRequest{
		PreferredNodeID:    "buildbox-b",
		WarmSessionNodeID:  "workstation-a",
		SpaceDefaultNodeID: "workstation-a",
		Now:                now,
	}, JointScheduleIntent{
		PreferTags: []string{"coding"},
	})
	if err != nil {
		t.Fatalf("ScheduleJoint returned error: %v", err)
	}
	if res.CapabilityID != "deep-coding" || res.ResolvedHarness != "claude-code" {
		t.Fatalf("expected deep-coding/claude-code, got %s/%s", res.CapabilityID, res.ResolvedHarness)
	}
	if res.ChosenNodeID != "buildbox-b" {
		t.Fatalf("expected preferred node buildbox-b to beat warm session node, got %s", res.ChosenNodeID)
	}

	// SpaceDefaultNodeID (+10) breaks tie when no preferred/warm node is supplied.
	resDefault, err := ScheduleJoint(nodes, nil, profiles, ScheduleRequest{
		SpaceDefaultNodeID: "buildbox-b",
		Now:                now,
	}, JointScheduleIntent{
		CapabilityID: "strict-review",
	})
	if err != nil {
		t.Fatalf("ScheduleJoint default node tie-break failed: %v", err)
	}
	if resDefault.ChosenNodeID != "buildbox-b" {
		t.Fatalf("expected space default node buildbox-b, got %s", resDefault.ChosenNodeID)
	}
}

func TestScheduleJointAttachmentModelAndFallbackFiltering(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	nodes := []domain.Node{
		{
			ID:               "legacy-node",
			Name:             "Legacy",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"claude-code", "codex"},
			Capabilities:     []string{"repo_verify"},
		},
		{
			ID:               "modern-node",
			Name:             "Modern",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"claude-code", "codex"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", AvailableModels: []string{"claude-haiku-4"}},
				{ID: "codex", AvailableModels: []string{"gpt-5-codex"}},
			},
			Capabilities: []string{"input_attachments"},
		},
	}
	profiles := []domain.CapabilityProfile{
		{
			ID:                "deep-coding",
			Name:              "Deep Coding",
			HarnessInstanceID: "claude-code",
			Model:             "claude-opus-4",
			Tags:              []string{"coding"},
			FallbackIDs:       []string{"strict-review"},
			Priority:          100,
			Enabled:           true,
		},
		{
			ID:                "strict-review",
			Name:              "Strict Review",
			HarnessInstanceID: "codex",
			Model:             "gpt-5-codex",
			Tags:              []string{"review"},
			Priority:          110,
			Enabled:           true,
		},
	}

	res, err := ScheduleJoint(nodes, nil, profiles, ScheduleRequest{Now: now}, JointScheduleIntent{
		CapabilityID:     "deep-coding",
		NeedsAttachments: true,
	})
	if err != nil {
		t.Fatalf("expected fallback to succeed, got err: %v", err)
	}
	if !res.UsedFallback || res.CapabilityID != "strict-review" || res.ChosenNodeID != "modern-node" {
		t.Fatalf("unexpected fallback result: %+v", res)
	}
	var sawAttachReject, sawModelReject bool
	for _, d := range res.Decisions {
		if d.NodeID == "legacy-node" && d.Reason == "missing_capability:input_attachments" {
			sawAttachReject = true
		}
		if d.NodeID == "modern-node" && d.CapabilityID == "deep-coding" && d.Reason == "missing_model:claude-opus-4" {
			sawModelReject = true
		}
	}
	if !sawAttachReject || !sawModelReject {
		t.Fatalf("expected attachment and model rejection reasons, got %+v", res.Decisions)
	}

	// Cooling circuit breaker triggers automatic fallback even when model matches.
	nodes[1].HarnessDescriptors[0].AvailableModels = []string{"claude-opus-4"}
	cooldown := now.Add(5 * time.Minute)
	health := []domain.HarnessHealth{
		{
			NodeID:            "modern-node",
			HarnessInstanceID: "claude-code",
			State:             domain.CircuitStateRateLimited,
			CooldownUntil:     &cooldown,
			LastReason:        "rate_limited",
		},
	}
	resCool, err := ScheduleJoint(nodes, health, profiles, ScheduleRequest{Now: now}, JointScheduleIntent{
		CapabilityID:     "deep-coding",
		NeedsAttachments: true,
	})
	if err != nil {
		t.Fatalf("expected cooling fallback to succeed, got err: %v", err)
	}
	if !resCool.UsedFallback || resCool.CapabilityID != "strict-review" {
		t.Fatalf("expected fallback to strict-review while claude-code cools, got %+v", resCool)
	}
}

func TestMatchUniqueOnlineNodeMention(t *testing.T) {
	nodes := []domain.Node{
		{ID: "linux-box", State: domain.NodeStateOnline},
		{ID: "linux-box-gpu", State: domain.NodeStateOnline},
		{ID: "offline-box", State: domain.NodeStateOffline},
	}
	cases := []struct {
		prompt string
		want   string
	}{
		{prompt: "在 linux-box 上检查一下服务日志", want: "linux-box"},
		{prompt: "run diagnostics on linux-box-gpu please", want: "linux-box-gpu"},
		{prompt: "对比 linux-box 和 linux-box-gpu 的磁盘空间", want: ""},
		{prompt: "skip my-linux-box-2 substring", want: ""},
		{prompt: "看看 offline-box 状态", want: ""},
		{prompt: "普通问答没有指定节点", want: ""},
	}
	for _, tc := range cases {
		if got := MatchUniqueOnlineNodeMention(tc.prompt, nodes); got != tc.want {
			t.Errorf("MatchUniqueOnlineNodeMention(%q) = %q, want %q", tc.prompt, got, tc.want)
		}
	}
}

func TestVisibilityAndAllowedToolsAttenuation(t *testing.T) {
	if got := domain.StricterVisibility(domain.VisibilityPrivate, domain.VisibilityExternalSafe); got != domain.VisibilityExternalSafe {
		t.Fatalf("got %s, want external_safe", got)
	}
	if got := domain.StricterVisibility(domain.VisibilitySpace, domain.VisibilityPrivate); got != domain.VisibilitySpace {
		t.Fatalf("got %s, want space", got)
	}
	if got := domain.StricterVisibility("", domain.VisibilitySpace); got != domain.VisibilitySpace {
		t.Fatalf("got %s, want space", got)
	}

	restricted, tools := domain.AttenuateAllowedTools(true, []string{"b", "a", "c"}, true, []string{"c", "d", "a"})
	if !restricted || !slices.Equal(tools, []string{"a", "c"}) {
		t.Fatalf("expected restricted [a c], got restricted=%v tools=%v", restricted, tools)
	}
	restricted, tools = domain.AttenuateAllowedTools(false, nil, true, []string{"x", "y"})
	if !restricted || !slices.Equal(tools, []string{"x", "y"}) {
		t.Fatalf("expected restricted [x y], got restricted=%v tools=%v", restricted, tools)
	}
	restricted, tools = domain.AttenuateAllowedTools(true, nil, false, []string{"x"})
	if !restricted || len(tools) != 0 {
		t.Fatalf("expected deny-all attenuation, got restricted=%v tools=%v", restricted, tools)
	}
}

func TestScheduleJointNodeScopeAndFailClosedModelProbing(t *testing.T) {
	now := time.Date(2026, 12, 12, 6, 0, 0, 0, time.UTC)
	nodes := []domain.Node{
		{
			ID:               "node-worker-a",
			Name:             "Linux Worker A",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"claude-code"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", Kind: "claude-code", DefaultModel: "vllm/qwen3-coder", AvailableModels: []string{"vllm/qwen3-coder", "claude-sonnet-4-6"}, ModelsProbed: true},
			},
		},
		{
			ID:               "node-worker-b",
			Name:             "Linux Worker B",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"claude-code"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", Kind: "claude-code", DefaultModel: "vllm/qwen3-coder", AvailableModels: []string{"vllm/qwen3-coder", "claude-sonnet-4-6"}, ModelsProbed: true},
			},
		},
		{
			ID:               "node-unprobed",
			Name:             "Unprobed Box",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"claude-code"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", Kind: "claude-code", ModelsProbed: false},
			},
		},
		{
			ID:               "node-local",
			Name:             "Local Box",
			State:            domain.NodeStateOnline,
			CapacitySlots:    4,
			HarnessInstances: []string{"claude-code"},
			HarnessDescriptors: []domain.HarnessDescriptor{
				{ID: "claude-code", Kind: "claude-code", DefaultModel: "claude-opus-x", AvailableModels: []string{"claude-opus-x"}, ModelsProbed: true},
			},
		},
	}
	profiles := []domain.CapabilityProfile{
		{
			ID:             "custom-subset-role",
			Name:           "Custom Subset Role",
			AllowedNodeIDs: []string{"node-worker-b", "node-worker-a"},
			Candidates: []domain.CapabilityCandidate{
				{
					HarnessInstanceID: "claude-code",
					Model:             "vllm/qwen3-coder",
					AllowedNodeIDs:    []string{"node-worker-b", "node-worker-a"},
				},
			},
			HarnessInstanceID: "claude-code",
			Model:             "vllm/qwen3-coder",
			Tags:              []string{"worker"},
			Priority:          10,
			Enabled:           true,
		},
		{
			ID:   "role-chain",
			Name: "Heterogeneous Chain Role",
			Candidates: []domain.CapabilityCandidate{
				{HarnessInstanceID: "claude-code", Model: "claude-opus-x", ReasoningEffort: "high"},
				{HarnessInstanceID: "claude-code", Model: "claude-sonnet-4-6", ReasoningEffort: "medium"},
			},
			HarnessInstanceID: "claude-code",
			Model:             "claude-opus-x",
			Tags:              []string{"planning"},
			Priority:          10,
			Enabled:           true,
		},
		{
			ID:                 "role-follow",
			Name:               "Follow Chain Role",
			FollowCapabilityID: "role-chain",
			Priority:           20,
			Enabled:            true,
		},
		{
			ID:                "portable-opus",
			Name:              "Portable Opus",
			HarnessInstanceID: "claude-code",
			Model:             "claude-opus-x",
			Tags:              []string{"refactor"},
			Priority:          10,
			Enabled:           true,
		},
	}

	// 1. Multi-node allowlist strictly rejects node-local and honors priority order (node-worker-b > node-worker-a).
	res, err := ScheduleJoint(nodes, nil, profiles, ScheduleRequest{
		PreferredNodeID: "node-local",
		Now:             now,
	}, JointScheduleIntent{
		CapabilityID: "custom-subset-role",
	})
	if err != nil {
		t.Fatalf("ScheduleJoint allowlist failed: %v", err)
	}
	if res.ChosenNodeID != "node-worker-b" || res.ResolvedModel != "vllm/qwen3-coder" {
		t.Fatalf("expected node-worker-b/vllm/qwen3-coder by allowlist order, got %s/%s", res.ChosenNodeID, res.ResolvedModel)
	}
	var sawAllowlistReject bool
	for _, d := range res.Decisions {
		if d.NodeID == "node-local" && d.Reason == "not_in_allowed_nodes:node-worker-b,node-worker-a" {
			sawAllowlistReject = true
		}
	}
	if !sawAllowlistReject {
		t.Fatalf("expected not_in_allowed_nodes rejection for node-local, got %+v", res.Decisions)
	}

	// 2. Role candidate chain + FollowCapabilityID: targeting node-worker-a (which lacks claude-opus-x)
	// deterministically falls through to candidate #2 (claude-sonnet-4-6).
	resFollow, err := ScheduleJoint(nodes, nil, profiles, ScheduleRequest{
		ExplicitNodeID: "node-worker-a",
		Now:            now,
	}, JointScheduleIntent{
		CapabilityID: "role-follow",
	})
	if err != nil {
		t.Fatalf("ScheduleJoint role-follow failed: %v", err)
	}
	if resFollow.ChosenNodeID != "node-worker-a" || resFollow.ResolvedModel != "claude-sonnet-4-6" || !resFollow.UsedFallback {
		t.Fatalf("expected role-follow fallback to claude-sonnet-4-6 on node-worker-a, got %+v", resFollow)
	}

	// 3. Fail-closed: portable-opus MUST NOT schedule onto node-unprobed or node-worker-a even if preferred.
	resFailClosed, err := ScheduleJoint(nodes, nil, profiles, ScheduleRequest{
		PreferredNodeID: "node-unprobed",
		Now:             now,
	}, JointScheduleIntent{
		CapabilityID: "portable-opus",
	})
	if err != nil {
		t.Fatalf("ScheduleJoint portable-opus failed: %v", err)
	}
	if resFailClosed.ChosenNodeID != "node-local" {
		t.Fatalf("expected fail-closed match on node-local, got %s (decisions=%+v)", resFailClosed.ChosenNodeID, resFailClosed.Decisions)
	}
}
