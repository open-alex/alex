package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
)

func TestSearchPutsWhatAnswersFirst(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	h.cfg.HomeDir = t.TempDir()
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	idx := h.gateway.sag2()
	defer func() { _ = idx.Close() }()
	const query = "服务怎么退回上一版"
	for _, d := range []sag2.Document{
		{ID: "naming", Title: "上一版服务命名", Body: "服务的上一版编号不再使用。"},
		{ID: "rollback", Title: "发布手册", Body: "健康检查不过时回滚：把服务流量切到之前的构建。"},
		{ID: "secret", Title: "私下的服务记录", Body: "服务上一版的 private-canary 只给本人看。", VisibilityRank: domain.VisibilityPrivate},
	} {
		d.AgentID, d.AgreedAt = string(ag.ID), "2026-12-20T09:00:00Z"
		if _, _, err := idx.WriteDoc(ctx, d, 1); err != nil {
			t.Fatal(err)
		}
	}
	first := func(most int) (string, sag2.SearchResult) {
		t.Helper()
		got, err := idx.Search(ctx, sag2.SearchRequest{AgentID: string(ag.ID), Query: query, MaxVisibilityRank: most})
		if err != nil || len(got.Hits) < 2 {
			t.Fatalf("%+v %v", got, err)
		}
		return got.Hits[0].DocID, got
	}
	d := newDecider(t)
	d.where = map[string]string{query: "发布手册"}
	seen := func() []string {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.seen
	}

	if id, _ := first(0); id != "naming" {
		t.Fatalf("without a classifier the words count, not %s", id)
	}
	setClassifier(t, h, true, nil, map[string]any{"endpoint": "https://decide.example/v1/systemone", "model": "m"})
	if id, got := first(0); id != "naming" || got.DegradeFallback != "" {
		t.Fatalf("notes are for no address outside: %s %s", id, got.DegradeFallback)
	}

	setClassifier(t, h, true, nil, d.candidate())
	id, got := first(0)
	if said := seen(); id != "rollback" || len(said) != 1 || got.DegradeFallback != "" {
		t.Fatalf("%s first, asked %d times, %q", id, len(said), got.DegradeFallback)
	} else if strings.Contains(said[0], "private-canary") || strings.Contains(said[0], "私下") || strings.Contains(said[0], "rollback") {
		t.Fatalf("the classifier sees more than the search may show: %s", said[0])
	}
	if first(domain.VisibilityPrivate); !strings.Contains(seen()[1], "private-canary") {
		t.Fatal("his own search leaves out his own notes")
	}

	d.mu.Lock()
	d.where = nil // an answer that was not on offer
	d.mu.Unlock()
	if id, got := first(0); id != "naming" || got.DegradeFallback == "" {
		t.Fatalf("after a bad answer: %s %q", id, got.DegradeFallback)
	}

	d.mu.Lock()
	d.hang = make(chan struct{})
	d.mu.Unlock()
	began := time.Now()
	if id, _ := first(0); id != "naming" || time.Since(began) > evidencePatience+time.Second {
		t.Fatalf("%s after %v", id, time.Since(began))
	}
	asked := len(seen())
	if id, _ := first(0); id != "naming" || len(seen()) != asked {
		t.Fatal("the next search waits again")
	}
}
