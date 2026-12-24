package hub

import (
	"context"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// cutShort says what ran by itself and was stopped along with its turn, and how
// far it had got. An answer before it says that it is running.
func cutShort(cut []protocol.CutShort) (text string) {
	for _, c := range cut {
		what, ran := plainLabel(c.What, 80), spent(time.Duration(c.RanMS)*time.Millisecond)
		if last := plainLabel(c.Last, 80); last != "" {
			text += say.T("后台的「%s」跑了 %s，最后输出的是「%s」。", what, ran, last)
		} else {
			text += say.T("后台的「%s」跑了 %s。", what, ran)
		}
	}
	return text
}

// spent is a length of time in words.
func spent(d time.Duration) string {
	switch n := max(1, int(d.Round(time.Second)/time.Second)); {
	case n < 60:
		return say.T("%d 秒", n)
	case n < 3600:
		return say.T("%d 分 %d 秒", n/60, n%60)
	default:
		return say.T("%d 小时 %d 分", n/3600, n%3600/60)
	}
}

// readBefore is when an answer began that the owner has read and then stopped. Its
// executor calls it the answer only when it leaves, and it would stand below his
// words as if it answered them. Zero stands for now.
func readBefore(ctx context.Context, h *Hub, sid domain.SessionID, d store.Draft) (time.Time, error) {
	stopped, _, err := h.store.StopState(ctx, sid, "")
	if !stopped || d.ID == "" {
		return time.Time{}, err
	}
	return d.Began, err
}
