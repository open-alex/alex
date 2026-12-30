package hub

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
)

// The two question sheets have the same input and different options.
func (d *decider) busyAnswer(incoming, relation, resource string, sure float64) {
	text, _ := json.Marshal(incoming)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.where = map[string]string{string(text): relation, `"new_message": ` + string(text): resource}
	d.sure = sure
}

func TestBusyDecision(t *testing.T) {
	h := newTestHub(t)
	const current, incoming = "检查甲项目的服务状态", "用一句话解释日食"
	earlier := []string{"修正上面的说明", "保留回滚步骤"}
	check := func(ctx context.Context, want bool, reason string) {
		t.Helper()
		if ok, why := judgeFollowup(ctx, h, current, earlier, incoming); (ok == decide.TextOnly) != want || !strings.Contains(why, reason) {
			t.Fatalf("eligible=%q reason=%q, want %t with %q", ok, why, want, reason)
		}
	}
	check(t.Context(), false, "不可用")
	d := sorted(t, h)
	d.busyAnswer(incoming, "独立且自足", "只需文字回答", .99)
	check(t.Context(), true, "独立自足 0.99，无需资源 0.99")
	var got struct {
		Current  string
		Earlier  []string
		Incoming string `json:"new_message"`
	}
	if err := json.Unmarshal([]byte(d.judgedBy()), &got); err != nil || got.Current != current || !slices.Equal(got.Earlier, earlier) || got.Incoming != incoming {
		t.Fatalf("wrong material: %+v (%v)", got, err)
	}
	d.busyAnswer(incoming, "独立且自足", "只需文字回答", .8)
	check(t.Context(), false, "0.8")
	d.busyAnswer(incoming, "独立且自足", "共用工作区", .99)
	check(t.Context(), false, "可能争用资源")
	d.mu.Lock()
	d.hang = make(chan struct{})
	d.mu.Unlock()
	defer close(d.hang)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	check(ctx, false, "超时")
}

func TestBusyDecisionRequiresCompleteContext(t *testing.T) {
	h := newTestHub(t)
	d := sorted(t, h)
	lastTrial := d.judgedBy()
	for _, text := range []string{" ", strings.Repeat("正文", 800), "Bearer " + strings.Repeat("x", 32)} {
		if ok, why := judgeFollowup(t.Context(), h, "修改甲项目", []string{text}, "用一句话解释日食"); ok != decide.KeepQueued || !strings.Contains(why, "上下文") {
			t.Fatalf("eligible=%q reason=%s", ok, why)
		}
	}
	if d.judgedBy() != lastTrial {
		t.Fatal("partial or sensitive context reached the classifier")
	}
}
