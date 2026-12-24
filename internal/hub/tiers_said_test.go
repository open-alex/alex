package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// The page tells what the cheap tier is used for, and so whom the first words
// of a conversation go to. A text kept from an earlier version did not say so.
func TestCheapTierSaysThatItNamesConversations(t *testing.T) {
	h := newTestHub(t)
	for _, kept := range []string{"", "消息分流、会话标题摘要、WorkingStateLedger 压缩", "巡检、整理这类轻活；新建的定时任务默认用它", "我自己写的"} {
		if kept != "" {
			raw, _ := json.Marshal([]domain.ModelTier{{ID: "fast", Name: "便宜快速", Description: kept, Candidates: []domain.ModelCandidate{{Harness: domain.HarnessCC}}}})
			if err := h.store.SetSystemState(t.Context(), modelTiersKey, string(raw)); err != nil {
				t.Fatal(err)
			}
		}
		tiers := h.GetModelTiers(t.Context())
		if got := tiers[len(tiers)-1].Description; strings.Contains(got, "新对话会用它起标题") == (kept == "我自己写的") {
			t.Errorf("kept %q, shown %q", kept, got)
		}
	}
}
