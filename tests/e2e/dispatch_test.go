package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
)

func TestDispatchRequiresL1OnBothPaths(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	for _, tier := range []string{"", "workhorse"} {
		data, _ := json.Marshal(map[string]any{"tier": tier, "harness": "fake", "isolation": "L1", "prompt": "private"})
		resp, err := http.Post(sb.HTTP.URL+"/api/v1/chat/send", "application/json", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 400 || !strings.Contains(b.String(), "NO_CAPABLE") {
			t.Errorf("tier %q unexpectedly accepted L1: %d", tier, resp.StatusCode)
		}
	}
	n, err := sb.Store.GetNodeByName(sb.Ctx, "host-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.Store.SetNodeIsolation(sb.Ctx, n.ID, "L1"); err != nil {
		t.Fatal(err)
	}
	for _, tier := range []string{"", "workhorse"} {
		r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{Tier: tier, Harness: domain.HarnessFake, Labels: map[string]string{"isolation": "L1"}, Prompt: "check"})
		if err != nil || r.NodeID != n.ID {
			t.Fatalf("tier %q missed L1: %v", tier, err)
		}
		sb.WaitThreadStatus(r.ThreadID, "completed")
	}
}

func TestDispatchLeastBusy(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	first, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{NodeName: "devbox", Harness: domain.HarnessFake, Prompt: "[FAKE:SLOW]"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = sb.Hub.InterruptThread(sb.Ctx, first.ThreadID, "test") }()
	for _, tier := range []string{"", "workhorse"} {
		r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{Tier: tier, Harness: domain.HarnessFake, Prompt: "least busy"})
		if err != nil || r.NodeName != "host-a" {
			t.Fatalf("tier %q node=%s err=%v", tier, r.NodeName, err)
		}
		sb.WaitThreadStatus(r.ThreadID, "completed")
	}
}

func TestL1ConstraintSurvivesResumeAndQuota(t *testing.T) {
	sb := NewSandbox(t, 2, false)
	n, err := sb.Store.GetNodeByName(sb.Ctx, "host-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.Store.SetNodeIsolation(sb.Ctx, n.ID, "L1"); err != nil {
		t.Fatal(err)
	}
	_, err = sb.Hub.UpdateModelTier(sb.Ctx, "workhorse", domain.ModelTier{Candidates: []domain.ModelCandidate{{Harness: domain.HarnessFake}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{Tier: "workhorse", Isolation: "L1", Prompt: "[FAKE:429] busy"})
	if err != nil || r.NodeID != n.ID {
		t.Fatalf("dispatch: %v", err)
	}
	sb.WaitThreadStatus(r.ThreadID, "paused_quota")
	// The status shows a moment before the turn is wound up. Until then words are kept, not refused.
	for range 100 {
		var kept hub.SendResult
		if kept, err = sb.Hub.Send(sb.Ctx, hub.SendRequest{ThreadID: r.ThreadID, Tier: "workhorse", NodeName: "devbox", Prompt: "resume"}); err != nil || !kept.Held {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if err == nil || !strings.Contains(err.Error(), "NO_CAPABLE") {
		t.Fatalf("resumed on wrong isolation: %v", err)
	}
	if jobs, err := sb.Store.ListSessionsByNode(sb.Ctx, r.NodeID, 5); err != nil || len(jobs) != 1 {
		t.Fatal("unexpected handoff")
	}
	other, err := sb.Store.GetNodeByName(sb.Ctx, "devbox")
	if err != nil {
		t.Fatal(err)
	}
	if jobs, err := sb.Store.ListSessionsByNode(sb.Ctx, other.ID, 5); err != nil || len(jobs) != 0 {
		t.Fatal("quota handoff to L0")
	}
}
