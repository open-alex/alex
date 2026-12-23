package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func TestCircuitBreakerTransitionsAndReset(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	cb := NewCircuitBreaker()
	cb.nowFn = func() time.Time { return now }

	nodeID := domain.NodeID("nod_1")
	if st := cb.State(nodeID, domain.HarnessCodex); st.State != "healthy" {
		t.Fatalf("expected initial healthy state, got %s", st.State)
	}
	if cb.IsBlocked(nodeID, domain.HarnessCodex) {
		t.Fatalf("expected unblocked initially")
	}

	// Rate limit -> 60s cooldown, blocked.
	cb.RecordFailure(nodeID, domain.HarnessCodex, domain.ErrRateLimit, "429 too many requests")
	if st := cb.State(nodeID, domain.HarnessCodex); st.State != "rate_limited" {
		t.Fatalf("expected rate_limited, got %s", st.State)
	}
	if !cb.IsBlocked(nodeID, domain.HarnessCodex) {
		t.Fatalf("expected blocked while rate_limited")
	}
	// Sibling harness on the same node stays healthy.
	if cb.IsBlocked(nodeID, domain.HarnessCC) {
		t.Fatalf("expected cc unaffected by codex circuit breaker")
	}

	// Advance past 60s -> half_open (unblocked probe state).
	now = now.Add(61 * time.Second)
	if st := cb.State(nodeID, domain.HarnessCodex); st.State != "half_open" {
		t.Fatalf("expected half_open after cooldown, got %s", st.State)
	}
	if cb.IsBlocked(nodeID, domain.HarnessCodex) {
		t.Fatalf("expected half_open not blocked")
	}

	// Success clears back to healthy.
	if !cb.RecordSuccess(nodeID, domain.HarnessCodex) {
		t.Fatalf("expected RecordSuccess to report state transition")
	}
	if st := cb.State(nodeID, domain.HarnessCodex); st.State != "healthy" {
		t.Fatalf("expected healthy after success, got %s", st.State)
	}

	// Unavailable -> ResetNode clears it.
	cb.RecordFailure(nodeID, domain.HarnessCC, domain.ErrAPI5xx, "503 unavailable")
	if !cb.IsBlocked(nodeID, domain.HarnessCC) {
		t.Fatalf("expected cc blocked after 503")
	}
	cb.ResetNode(nodeID)
	if cb.IsBlocked(nodeID, domain.HarnessCC) {
		t.Fatalf("expected ResetNode to clear cc block")
	}
}

func TestModelTiersAPIAndSingleDefaultInvariant(t *testing.T) {
	h := newTestHub(t)
	handler := h.Handler()

	// GET defaults -> 4 tiers, workhorse is default.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tiers", nil)
	req.Host = "127.0.0.1:9740"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/tiers got %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Tiers []domain.ModelTier `json:"tiers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Tiers) != 4 {
		t.Fatalf("expected 4 default tiers, got %d", len(got.Tiers))
	}
	defCount := 0
	for _, tr := range got.Tiers {
		if tr.IsDefault {
			defCount++
			if tr.ID != "workhorse" {
				t.Fatalf("expected default tier workhorse, got %s", tr.ID)
			}
		}
	}
	if defCount != 1 {
		t.Fatalf("expected exactly 1 default tier, got %d", defCount)
	}

	// PUT frontier as new default -> single default invariant moves from workhorse to frontier.
	patch := domain.ModelTier{
		ID:          "frontier",
		Name:        "最强推理",
		Description: "深度推理",
		IsDefault:   true,
		Candidates: []domain.ModelCandidate{
			{Harness: domain.HarnessCodex, Model: "gpt-6.3-astra", Effort: "high"},
			{Harness: domain.HarnessCC, Model: "claude-opus-5-5", Effort: "xhigh"},
		},
	}
	body, _ := json.Marshal(patch)
	req = httptest.NewRequest(http.MethodPut, "/api/v1/tiers/frontier", bytes.NewReader(body))
	req.Host = "127.0.0.1:9740"
	asOwner(req)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/tiers/frontier got %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	defIDs := []string{}
	for _, tr := range got.Tiers {
		if tr.IsDefault {
			defIDs = append(defIDs, tr.ID)
		}
		if tr.ID == "frontier" && (len(tr.Candidates) != 2 || tr.Candidates[0].Model != "gpt-6.3-astra") {
			t.Fatalf("unexpected frontier candidates: %+v", tr.Candidates)
		}
	}
	if len(defIDs) != 1 || defIDs[0] != "frontier" {
		t.Fatalf("expected only frontier default, got %v", defIDs)
	}
}

func TestResolveTierCandidateSkipsCircuitBrokenPrimary(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()

	node := domain.Node{
		ID:            "nod_local",
		Name:          "local",
		Labels:        map[string]string{"os": "darwin", "local": "true"},
		AuthTokenHash: store.HashToken("tok"),
		Status:        domain.NodeOnline,
		Harnesses: []domain.NodeHarness{
			{NodeID: "nod_local", Harness: domain.HarnessCodex, Status: "ready"},
			{NodeID: "nod_local", Harness: domain.HarnessCC, Status: "ready"},
		},
	}
	if err := h.store.UpsertNode(ctx, node); err != nil {
		t.Fatal(err)
	}
	h.nodes.mu.Lock()
	h.nodes.conns[node.ID] = &nodeConn{nodeID: node.ID}
	h.nodes.mu.Unlock()

	// Healthy primary -> codex chosen, fallbackUsed=false.
	n, cand, fallback, err := h.resolveTierCandidate(ctx, "workhorse", "", "", nil, domain.Session{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n.ID != node.ID || cand.Harness != domain.HarnessCodex || fallback {
		t.Fatalf("expected primary codex without fallback, got node=%s harness=%s fallback=%v", n.ID, cand.Harness, fallback)
	}

	// Circuit-break codex -> fallback to cc with fallbackUsed=true.
	h.circuit.RecordFailure(node.ID, domain.HarnessCodex, domain.ErrRateLimit, "quota hit")
	_, cand, fallback, err = h.resolveTierCandidate(ctx, "workhorse", "", "", nil, domain.Session{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cand.Harness != domain.HarnessCC || !fallback {
		t.Fatalf("expected fallback to cc, got harness=%s fallback=%v", cand.Harness, fallback)
	}

	// Break both -> pass 2 still returns candidate as last resort rather than dead-ending.
	h.circuit.RecordFailure(node.ID, domain.HarnessCC, domain.ErrAPI5xx, "down")
	_, cand, _, err = h.resolveTierCandidate(ctx, "workhorse", "", "", nil, domain.Session{}, nil)
	if err != nil {
		t.Fatalf("expected pass-2 fallback candidate, got err=%v", err)
	}
	if cand.Harness == "" {
		t.Fatalf("expected non-empty harness from pass-2 fallback")
	}
}

func TestResolveTierCandidateOverrideHarnessNoCrossModelLeak(t *testing.T) {
	h := newTestHub(t)
	ctx := context.Background()

	node := domain.Node{
		ID:            "nod_local",
		Name:          "local",
		AuthTokenHash: store.HashToken("tok"),
		Status:        domain.NodeOnline,
		Harnesses: []domain.NodeHarness{
			{NodeID: "nod_local", Harness: domain.HarnessCodex, Status: "ready"},
			{NodeID: "nod_local", Harness: domain.HarnessCC, Status: "ready"},
		},
	}
	if err := h.store.UpsertNode(ctx, node); err != nil {
		t.Fatal(err)
	}
	h.nodes.mu.Lock()
	h.nodes.conns[node.ID] = &nodeConn{nodeID: node.ID}
	h.nodes.mu.Unlock()

	// Set workhorse with codex-only primary model "gpt-6.3-astra" and NO cc candidate.
	if _, err := h.UpdateModelTier(ctx, "workhorse", domain.ModelTier{
		ID:        "workhorse",
		Name:      "日常主力",
		IsDefault: true,
		Candidates: []domain.ModelCandidate{
			{Harness: domain.HarnessCodex, Model: "gpt-6.3-astra", Effort: "high"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Overriding harness to cc MUST NOT leak codex's "gpt-6.3-astra".
	_, cand, _, err := h.resolveTierCandidate(ctx, "workhorse", "", domain.HarnessCC, nil, domain.Session{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cand.Harness != domain.HarnessCC {
		t.Fatalf("expected harness cc, got %s", cand.Harness)
	}
	if cand.Model != "" {
		t.Fatalf("expected empty model on synthetic cc override (no leak), got %q", cand.Model)
	}
	if cand.Effort != "high" {
		t.Fatalf("expected inherited effort high, got %q", cand.Effort)
	}

	// When tier DOES contain a cc candidate with its own model, prefer that candidate cleanly.
	if _, err := h.UpdateModelTier(ctx, "workhorse", domain.ModelTier{
		ID:        "workhorse",
		Name:      "日常主力",
		IsDefault: true,
		Candidates: []domain.ModelCandidate{
			{Harness: domain.HarnessCodex, Model: "gpt-6.3-astra", Effort: "low"},
			{Harness: domain.HarnessCC, Model: "claude-sonnet-5-5", Effort: "medium"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	_, cand, _, err = h.resolveTierCandidate(ctx, "workhorse", "", domain.HarnessCC, nil, domain.Session{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cand.Harness != domain.HarnessCC || cand.Model != "claude-sonnet-5-5" || cand.Effort != "medium" {
		t.Fatalf("expected matched cc candidate, got %+v", cand)
	}
}

func TestNodePairUpdateDeleteLifecycle(t *testing.T) {
	h := newTestHub(t)
	handler := h.Handler()

	// Pair with empty token -> auto-generates alex_node_ token + up_command.
	pairReq := httptest.NewRequest(http.MethodPost, "/api/v1/nodes/pair", strings.NewReader(`{"name":"devbox-1","labels":{"os":"linux"}}`))
	pairReq.Host = "127.0.0.1:9740"
	asOwner(pairReq)
	pairRec := httptest.NewRecorder()
	handler.ServeHTTP(pairRec, pairReq)
	if pairRec.Code != http.StatusOK {
		t.Fatalf("pair got %d: %s", pairRec.Code, pairRec.Body.String())
	}
	var paired struct {
		ID        string `json:"ID"`
		Name      string `json:"Name"`
		Token     string `json:"token"`
		UpCommand string `json:"up_command"`
	}
	if err := json.Unmarshal(pairRec.Body.Bytes(), &paired); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(paired.Token, "alex_node_") {
		t.Fatalf("expected auto alex_node_ token, got %q", paired.Token)
	}
	if !strings.Contains(paired.UpCommand, "alex node up --name devbox-1") || !strings.Contains(paired.UpCommand, paired.Token) {
		t.Fatalf("unexpected up_command: %q", paired.UpCommand)
	}

	// PATCH rename & labels.
	patchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/nodes/"+paired.ID, strings.NewReader(`{"name":"devbox-eu","labels":{"os":"linux","gpu":"rtx"}}`))
	patchReq.Host = "127.0.0.1:9740"
	asOwner(patchReq)
	patchRec := httptest.NewRecorder()
	handler.ServeHTTP(patchRec, patchReq)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch got %d: %s", patchRec.Code, patchRec.Body.String())
	}
	var patched domain.Node
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Name != "devbox-eu" || patched.Labels["gpu"] != "rtx" {
		t.Fatalf("unexpected patched node: %+v", patched)
	}

	// Simulate online -> DELETE must return 409 Conflict.
	h.nodes.mu.Lock()
	h.nodes.conns[domain.NodeID(paired.ID)] = &nodeConn{nodeID: domain.NodeID(paired.ID)}
	h.nodes.mu.Unlock()
	delOnlineReq := httptest.NewRequest(http.MethodDelete, "/api/v1/nodes/"+paired.ID, nil)
	delOnlineReq.Host = "127.0.0.1:9740"
	asOwner(delOnlineReq)
	delOnlineRec := httptest.NewRecorder()
	handler.ServeHTTP(delOnlineRec, delOnlineReq)
	if delOnlineRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting online node, got %d: %s", delOnlineRec.Code, delOnlineRec.Body.String())
	}

	// Mark offline -> DELETE returns 200 OK.
	h.nodes.mu.Lock()
	delete(h.nodes.conns, domain.NodeID(paired.ID))
	h.nodes.mu.Unlock()
	delOffReq := httptest.NewRequest(http.MethodDelete, "/api/v1/nodes/"+paired.ID, nil)
	delOffReq.Host = "127.0.0.1:9740"
	asOwner(delOffReq)
	delOffRec := httptest.NewRecorder()
	handler.ServeHTTP(delOffRec, delOffReq)
	if delOffRec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting offline node, got %d: %s", delOffRec.Code, delOffRec.Body.String())
	}
}

func TestTierRespectsDefaultNodeAndSessionAffinity(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	for _, n := range []domain.Node{{ID: "node-dev", Name: "Dev", Labels: map[string]string{"os": "linux"}}, {ID: "node-mac", Name: "local", Labels: map[string]string{"os": "darwin"}}} {
		n.Harnesses = []domain.NodeHarness{{NodeID: n.ID, Harness: domain.HarnessCodex, Status: "ready"}}
		n.Status = domain.NodeOnline
		if e := h.store.UpsertNode(ctx, n); e != nil {
			t.Fatal(e)
		}
		h.nodes.mu.Lock()
		h.nodes.conns[n.ID] = &nodeConn{nodeID: n.ID}
		h.nodes.mu.Unlock()
	}
	if _, e := h.UpdateRuntimeConfig(ctx, domain.RuntimeConfig{DefaultNode: "local"}); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name, requested string
		labels          map[string]string
		warm, want      domain.NodeID
	}{
		{"feishu default", "", nil, "", "node-mac"},
		{"warm history", "", nil, "node-dev", "node-dev"},
		{"explicit device", "Dev", nil, "", "node-dev"},
		{"required labels", "", map[string]string{"os": "linux"}, "", "node-dev"},
	} {
		n, _, _, e := h.resolveTierCandidate(ctx, "workhorse", tc.requested, "", tc.labels, domain.Session{NodeID: tc.warm}, nil)
		if e != nil || n.ID != tc.want {
			t.Errorf("%s picked %s, want %s, %v", tc.name, n.ID, tc.want, e)
		}
	}
	h.circuit.RecordFailure("node-mac", domain.HarnessCodex, domain.ErrRateLimit, "test")
	n, _, _, e := h.resolveTierCandidate(ctx, "workhorse", "", "", nil, domain.Session{}, nil)
	if e != nil || n.ID != "node-dev" {
		t.Fatalf("default device bypassed circuit check: %s %v", n.ID, e)
	}
}
