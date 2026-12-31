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
	th, err := x.s.CreateThread(x.Context(), domain.Thread{ChatID: x.chat.ID, AgentID: "agt", PersonaID: "per", Title: title, Status: status, CreatedAt: x.at, UpdatedAt: x.at}, ByOwner)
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
		{Words: "第 3"}:                         5, // 3 and 30 to 33
		{Words: "%"}:                           34,
		{Words: "_"}:                           0,
		{Node: "nod_b"}:                        17,
		{Node: "nod_b", Words: "第 3"}:          3,
		{Node: "nod_a", Limit: 5, Words: "条"}:  17,
		{Archived: true}:                       0,
		{Words: "很久", Node: "nod_a", Limit: 1}: 1,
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

func (x *threadShelf) change(id domain.ThreadID, title string, away bool) error {
	return x.s.ChangeThread(x.Context(), id, title, &away)
}

func TestPutAwayAndBack(t *testing.T) {
	file := filepath.Join(t.TempDir(), "alex.db")
	x := shelf(t, file)
	id, busy := x.thread("旧名字", "failed", "nod_a"), x.thread("在做", "running", "")
	count := func(archived bool) int { return x.page(ThreadFilter{Archived: archived}).Total }
	away := func() {
		t.Helper()
		if err := x.change(id, "", true); err != nil || count(false) != 1 || count(true) != 1 {
			t.Fatalf("%v, %d left, %d away", err, count(false), count(true))
		}
	}
	back := func(how string) {
		t.Helper()
		if count(false) != 2 || count(true) != 0 {
			t.Fatalf("%s did not bring it back", how)
		}
	}
	if err := x.s.ChangeThread(t.Context(), id, "新名字", nil); err != nil {
		t.Fatal(err)
	}
	if p := x.page(ThreadFilter{}); p.Threads[1].Title != "新名字" {
		t.Fatalf("moved by its name: %+v", p.Threads)
	}
	if err := x.change(busy, "不该留下", true); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("put away while running: %v", err)
	}
	if p := x.page(ThreadFilter{}); p.Threads[0].Title != "在做" {
		t.Fatalf("refused, and renamed all the same: %+v", p.Threads[0])
	}
	away()
	if err := x.change(id, "", false); err != nil {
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
	if p := x.page(ThreadFilter{Words: "新名"}); p.Total != 1 {
		t.Fatalf("%+v", p)
	}
}

// It comes back when it needs the owner, whichever way that is written down,
// and not for a schedule that simply did its work.
func TestWhatBringsAConversationBack(t *testing.T) {
	file := filepath.Join(t.TempDir(), "alex.db")
	x := shelf(t, file)
	main := x.chat
	jobs, err := x.s.UpsertChat(t.Context(), domain.Chat{AgentID: "agt", PersonaID: "per", Channel: "trigger", ExternalChatID: "trigger:trg_1"})
	if err != nil {
		t.Fatal(err)
	}
	status := func(to string) func(domain.ThreadID) error {
		return func(id domain.ThreadID) error {
			sess, err := x.s.GetLatestSessionByThread(t.Context(), id)
			if err != nil {
				return err
			}
			return x.s.UpdateThreadState(t.Context(), sess.ID, domain.SlotActive, to)
		}
	}
	says := func(sender string) func(domain.ThreadID) error {
		return func(id domain.ThreadID) error {
			_, err := x.s.AppendMessage(t.Context(), domain.Message{ChatID: main.ID, ThreadID: id, SenderType: "user", SenderID: sender, Direction: "inbound", Content: "核对"})
			return err
		}
	}
	asks := func(id domain.ThreadID) error {
		_, err := x.s.CreateApproval(t.Context(), domain.Approval{ThreadID: id, SessionID: "ses", NodeID: "nod_a", Kind: domain.ApprovalToolPerm})
		return err
	}
	check := func(when string) {
		t.Helper()
		for _, c := range []struct {
			what string
			chat domain.Chat
			do   []func(domain.ThreadID) error
			back bool
		}{
			{"a schedule that does its work", jobs, []func(domain.ThreadID) error{says("trigger"), status("queued"), status("starting"), status("running"), status("completed")}, false},
			{"a schedule that fails", jobs, []func(domain.ThreadID) error{says("trigger"), status("running"), status("failed")}, true},
			{"a schedule nobody knows the end of", jobs, []func(domain.ThreadID) error{status("running"), status("outcome_unknown")}, true},
			{"a schedule without quota", jobs, []func(domain.ThreadID) error{status("running"), status("paused_quota")}, true},
			{"a schedule that waits for a yes", jobs, []func(domain.ThreadID) error{status("running"), status("waiting_approval")}, true},
			{"a schedule that asks", jobs, []func(domain.ThreadID) error{asks}, true},
			{"the owner in the conversation of a schedule", jobs, []func(domain.ThreadID) error{says("web")}, true},
			{"a question", main, []func(domain.ThreadID) error{asks}, true},
			{"work", main, []func(domain.ThreadID) error{status("running")}, true},
			{"a word of his", main, []func(domain.ThreadID) error{says("web")}, true},
		} {
			x.chat = c.chat
			id := x.thread(when+c.what, "completed", "nod_a")
			if err := x.change(id, "", true); err != nil {
				t.Fatal(err)
			}
			for _, do := range c.do {
				if err := do(id); err != nil {
					t.Fatal(err)
				}
			}
			if back := x.page(ThreadFilter{Words: when + c.what}).Total == 1; back != c.back {
				t.Errorf("%s%s: back %v", when, c.what, back)
			}
		}
	}
	check("at first, ")
	// The power went between the column and what watches over it.
	for _, name := range []string{"threads_back_on_words", "threads_back_on_work", "threads_back_on_question"} {
		execFixture(t, t.Context(), x.s.writer, "DROP TRIGGER IF EXISTS "+name)
	}
	if err := x.s.Close(); err != nil {
		t.Fatal(err)
	}
	x = shelf(t, file)
	check("after a restart, ")
}

func TestRecentOwnerTimesAndFirstPage(t *testing.T) {
	x := shelf(t, filepath.Join(t.TempDir(), "recent.db"))
	a := x.thread("old", "completed", "")
	b := x.thread("other", "completed", "")
	c := x.thread("wake", "completed", "")
	ctx := t.Context()
	add := func(id domain.ThreadID, sender string, proof bool, recalled bool) string {
		x.at = x.at.Add(time.Second)
		m, e := x.s.AppendMessage(ctx, domain.Message{ThreadID: id, ChatID: x.chat.ID, Direction: "inbound", SenderType: "user", SenderID: sender, Content: "text", CreatedAt: x.at, Recalled: recalled})
		if e != nil {
			t.Fatal(e)
		}
		if proof {
			if e = x.s.MarkOwnerWord(ctx, m.ID, "web", ""); e != nil {
				t.Fatal(e)
			}
		}
		return x.at.Format(time.RFC3339Nano)
	}
	earlier := add(b, "me", true, false)
	latest := add(a, "me", true, false)
	add(b, "handoff", true, false)
	add(b, "me", true, true)
	add(c, "wake", false, false)
	times, e := x.s.LastOwnerTimes(ctx, []domain.ThreadID{a, b, c})
	if e != nil || times[a] != latest || times[b] != earlier || times[c] != "" {
		t.Fatalf("times=%v, err=%v", times, e)
	}
	f := ThreadFilter{KeepRecent: true, Limit: 1}
	page := x.page(f)
	if page.Total != 3 || len(page.Threads) != 2 || page.Threads[0].ID != c || page.Threads[1].ID != a {
		t.Fatalf("recent page: %+v", page)
	}
	f.Before = page.Next
	if next := x.page(f); len(next.Threads) != 1 || next.Threads[0].ID != b {
		t.Fatalf("next %+v", next)
	}
	if found := x.page(ThreadFilter{KeepRecent: true, Limit: 1, Exclude: a}); len(found.Threads) != 2 || found.Threads[1].ID != b {
		t.Fatalf("excluded: %+v", found)
	}
}
