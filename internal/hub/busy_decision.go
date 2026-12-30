package hub

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/store"
)

// judgeFollowup neither owns nor changes a queue entry. A partial message
// could be missing the very words that tie it to a running task.
func judgeFollowup(ctx context.Context, h *Hub, current string, earlier []string, incoming string) (bool, string) {
	const budget = 2400 // bytes for the whole exchange
	left := budget
	for _, text := range slices.Concat([]string{current, incoming}, earlier) {
		left -= len(text)
		if left < 0 || strings.TrimSpace(text) == "" || store.RedactAndBoundPreview(text, budget) != text {
			return false, "上下文不完整、过长或需要脱敏"
		}
	}
	q := decide.Followup(current, earlier, incoming)
	v, ok := inPassing(ctx, h, q, ClassifierCandidate.mayStop, addressPatience)
	if ctx.Err() == context.DeadlineExceeded {
		return false, "分类超时"
	}
	if !ok || ctx.Err() != nil {
		return false, "分类器不可用或未返回有效判断"
	}
	eligible, why := decide.CanRunApart(v.Answer)
	return eligible, fmt.Sprintf("%s 判断为%s", v.by.label(), why)
}
