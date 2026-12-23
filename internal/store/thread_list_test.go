package store

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

type threadShelf struct {
	*testing.T
	s    *Store
	chat domain.Chat
	at   time.Time
}

func shelf(t *testing.T, file string) *threadShelf {
	t.Helper()
	s, err := Open(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	chat, err := s.UpsertChat(t.Context(), domain.Chat{AgentID: "agt", PersonaID: "per", Channel: "web", ExternalChatID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	return &threadShelf{T: t, s: s, chat: chat, at: time.Now().UTC().Add(-90 * 24 * time.Hour)}
}

// thread makes the next conversation an hour later than the one before.
func (x *threadShelf) thread(title, status string, node domain.NodeID) domain.ThreadID {
	x.Helper()
	x.at = x.at.Add(time.Hour)
	th, err := x.s.CreateThread(x.Context(), domain.Thread{ChatID: x.chat.ID, AgentID: "agt", PersonaID: "per", Title: title, Status: status, CreatedAt: x.at, UpdatedAt: x.at})
	if err != nil {
		x.Fatal(err)
	}
	if node != "" {
		if _, err := x.s.CreateSession(x.Context(), domain.Session{ThreadID: th.ID, NodeID: node, Harness: "fake", CreatedAt: x.at, UpdatedAt: x.at}); err != nil {
			x.Fatal(err)
		}
	}
	return th.ID
}

func (x *threadShelf) page(f ThreadFilter) ThreadPage {
	x.Helper()
	if f.Limit == 0 {
		f.Limit = 10
	}
	p, err := x.s.ListThreadPage(x.Context(), f)
	if err != nil {
		x.Fatal(err)
	}
	return p
}

func (x *threadShelf) all(f ThreadFilter) (ids []domain.ThreadID) {
	x.Helper()
	seen := map[domain.ThreadID]bool{}
	for {
		p := x.page(f)
		for _, th := range p.Threads {
			if !seen[th.ID] {
				seen[th.ID] = true
				ids = append(ids, th.ID)
			}
		}
		if f.Before = p.Next; f.Before == "" {
			if p.Total != len(ids) {
				x.Fatalf("counts %d, went through %d", p.Total, len(ids))
			}
			return ids
		}
	}
}

func TestEveryConversationIsWithinReach(t *testing.T) {
	x := shelf(t, filepath.Join(t.TempDir(), "alex.db"))
	old := x.thread("很久以前还在跑", "running", "nod_a")
	for i := range 34 {
		x.thread(fmt.Sprintf("第 %d 条 100%%", i), "completed", domain.NodeID([]string{"nod_a", "nod_b"}[i%2]))
	}
	first := x.page(ThreadFilter{})
	if len(first.Threads) != 11 || first.Total != 35 || first.Threads[0].Title != "第 33 条 100%" || first.Threads[10].ID != old {
		t.Fatalf("%d of %d: %+v", len(first.Threads), first.Total, first.Threads)
	}
	if ids := x.all(ThreadFilter{}); len(ids) != 35 {
		t.Fatalf("%d", len(ids))
	}
	// Even at the very same moment, and with nothing behind the last page.
	x.at = x.at.Add(-time.Hour)
	x.thread("同一刻", "completed", "")
	if ids := x.all(ThreadFilter{Limit: 18}); len(ids) != 36 {
		t.Fatalf("%d", len(ids))
	}
	for f, want := range map[ThreadFilter]int{
		{Title: "第 3"}:                         5, // 3 and 30 to 33
		{Title: "%"}:                           34,
		{Title: "_"}:                           0,
		{Node: "nod_b"}:                        17,
		{Node: "nod_b", Title: "第 3"}:          3,
		{Node: "nod_a", Limit: 5, Title: "条"}:  17,
		{Archived: true}:                       0,
		{Title: "很久", Node: "nod_a", Limit: 1}: 1,
	} {
		if ids := x.all(f); len(ids) != want {
			t.Errorf("%+v finds %d, want %d", f, len(ids), want)
		}
	}
	if _, err := x.s.ListThreadPage(t.Context(), ThreadFilter{Before: "nonsense", Limit: 5}); err == nil {
		t.Error("takes any place for one of its own")
	}
	// The device of a conversation is the one it went on to.
	if _, err := x.s.CreateSession(t.Context(), domain.Session{ThreadID: old, NodeID: "nod_b", Harness: "cc", CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got := x.page(ThreadFilter{Node: "nod_b"}); got.Total != 18 {
		t.Errorf("%d on nod_b", got.Total)
	}
	latest, err := x.s.LatestSessions(t.Context(), first.Threads)
	if err != nil || len(latest) != 11 || latest[old].NodeID != "nod_b" || latest[old].Harness != "cc" {
		t.Errorf("%+v %v", latest[old], err)
	}
}

func TestPutAwayAndBack(t *testing.T) {
	file := filepath.Join(t.TempDir(), "alex.db")
	x := shelf(t, file)
	id, busy := x.thread("旧名字", "failed", "nod_a"), x.thread("在做", "running", "")
	count := func(archived bool) int { return x.page(ThreadFilter{Archived: archived}).Total }
	away := func() {
		t.Helper()
		if err := x.s.ArchiveThread(t.Context(), id, true); err != nil || count(false) != 1 || count(true) != 1 {
			t.Fatalf("%v, %d left, %d away", err, count(false), count(true))
		}
	}
	back := func(how string) {
		t.Helper()
		if count(false) != 2 || count(true) != 0 {
			t.Fatalf("%s did not bring it back", how)
		}
	}
	if err := x.s.RenameThread(t.Context(), id, "新名字"); err != nil {
		t.Fatal(err)
	}
	if p := x.page(ThreadFilter{}); p.Threads[1].Title != "新名字" {
		t.Fatalf("moved by its name: %+v", p.Threads)
	}
	if err := x.s.ArchiveThread(t.Context(), busy, true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("put away while running: %v", err)
	}
	away()
	if err := x.s.ArchiveThread(t.Context(), id, false); err != nil {
		t.Fatal(err)
	}
	back("the owner")
	for _, m := range []struct {
		sender string
		back   bool
	}{{"assistant", false}, {"system", false}, {"user", true}} {
		if count(true) == 0 {
			away()
		}
		if _, err := x.s.AppendMessage(t.Context(), domain.Message{ChatID: x.chat.ID, ThreadID: id, SenderType: m.sender, Direction: "inbound", Content: "接着说"}); err != nil {
			t.Fatal(err)
		}
		if m.back {
			back(m.sender)
		} else if count(true) != 1 {
			t.Fatalf("%s brought it back", m.sender)
		}
	}
	away()
	sess, err := x.s.GetLatestSessionByThread(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.s.UpdateThreadState(t.Context(), sess.ID, domain.SlotActive, "running"); err != nil {
		t.Fatal(err)
	}
	back("work")
	// It holds over a restart, and an older library gets it on the way.
	if err := x.s.Close(); err != nil {
		t.Fatal(err)
	}
	x = shelf(t, file)
	if p := x.page(ThreadFilter{Title: "新名"}); p.Total != 1 {
		t.Fatalf("%+v", p)
	}
}
