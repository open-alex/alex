package hub

import (
	"encoding/json"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// How full the context is shows in the last call of the model. What was used is
// the sum of all of them.
func TestContextIsWhatTheLastCallRead(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "看看目录", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventUsageReported, ending(cmd, map[string]any{"input_tokens": 4, "cached_tokens": 50_000, "cache_write": 10_000, "output_tokens": 700, "context_tokens": 30_157, "context_window": 1_000_000}))
	mac.answers(cmd, "看完了")
	var v struct {
		Usage store.SessionUsageSummary `json:"session_usage"`
	}
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(res.ThreadID), nil, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if v.Usage.LatestInputTokens != 30_157 || v.Usage.InputTokens != 60_004 {
		t.Fatalf("context %d, used %d", v.Usage.LatestInputTokens, v.Usage.InputTokens)
	}
	if v.Usage.ContextWindow != 1_000_000 || v.Usage.ContextRatio > 0.031 {
		t.Fatalf("%.1f%% of %d, and Claude said that it takes 1000000", 100*v.Usage.ContextRatio, v.Usage.ContextWindow)
	}
}
