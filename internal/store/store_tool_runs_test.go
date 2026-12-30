package store

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func TestThreadWindowScopesToolsAndKeepsTarget(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	add := func(id, kind string, recalled bool, offset int) {
		t.Helper()
		_, err := s.AppendMessage(ctx, domain.Message{
			ID: domain.MessageID(id), ThreadID: "thread", SessionID: "session", SenderType: kind,
			Content: id, Recalled: recalled, CreatedAt: base.Add(time.Duration(offset) * time.Second),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	add("target", "assistant", false, 1)
	add("neighbor", "assistant", false, 2)
	add("withdrawn", "assistant", true, 3)
	add("question", "user", false, 4)
	for i := range 105 {
		add(fmt.Sprintf("later-%d", i), "user", false, 5+i)
	}
	add("recent", "assistant", false, 110)
	err := s.inOneGo(ctx, func(tx *sql.Tx) error {
		put := func(id, thread, session, message string, at time.Duration) error {
			_, err := upsertToolRun(ctx, tx, domain.ToolRun{ID: id, ThreadID: domain.ThreadID(thread), SessionID: domain.SessionID(session), MessageID: domain.MessageID(message), Tool: "read", Status: "ok", StartedAt: base.Add(at)})
			return err
		}
		for _, r := range []struct {
			id, thread, session, message string
			at                           time.Duration
		}{
			{"original", "thread", "session", "target", time.Millisecond},
			{"different-thread", "elsewhere", "session", "target", 3 * time.Second},
			{"different-session", "thread", "other", "target", 3 * time.Second},
			{"recalled", "thread", "session", "withdrawn", 3 * time.Second},
			{"not-a-reply", "thread", "session", "question", 4 * time.Second},
			{"out-of-view", "thread", "session", "recent", 109 * time.Second},
			{"old-unattached", "thread", "session", "", 4 * time.Second},
			{"live", "thread", "session", "", 111 * time.Second},
		} {
			if err := put(r.id, r.thread, r.session, r.message, r.at); err != nil {
				return err
			}
		}
		// Even a single neighbouring reply can have more than the response budget.
		for i := range 210 {
			if err := put(fmt.Sprintf("step-%d", i), "thread", "session", "neighbor", time.Second+time.Duration(i)*time.Millisecond); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.AppendDraft(ctx, "thread", "session", 1, "", "正在核对"); err != nil {
		t.Fatal(err)
	}
	history, err := s.ThreadWindow(ctx, "thread", 4, "target")
	if err != nil {
		t.Fatal(err)
	}
	if !history.Newer || history.AllowMemory || history.Draft.ID != "" || len(history.Messages) != 4 || len(history.ToolRuns) != 200 {
		t.Fatalf("history: newer=%t memory=%t draft=%q messages=%d tools=%d", history.Newer, history.AllowMemory, history.Draft.ID, len(history.Messages), len(history.ToolRuns))
	}
	if history.ToolRuns[0].ID != "original" {
		t.Fatalf("lost target: %s", history.ToolRuns[0].ID)
	}
	for i, run := range history.ToolRuns[1:] {
		if run.ID != fmt.Sprintf("step-%d", i+11) {
			t.Fatalf("unexpected history step %d: %s", i, run.ID)
		}
	}
	// A target still in the last page keeps the unbound live step and draft.
	for _, target := range []string{"recent", ""} {
		w, err := s.ThreadWindow(ctx, "thread", 100, target)
		if err != nil {
			t.Fatal(err)
		}
		if w.Newer || !w.Older || w.Draft.Text != "正在核对" || len(w.ToolRuns) != 2 || w.ToolRuns[0].ID != "out-of-view" || w.ToolRuns[1].ID != "live" {
			t.Fatalf("latest %q: older=%t newer=%t draft=%q tools=%d", target, w.Older, w.Newer, w.Draft.Text, len(w.ToolRuns))
		}
	}
}

func TestThreadWindowDuringSettlement(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	const turns = 16
	for i := range turns {
		text := fmt.Sprintf("answer-%d", i)
		if _, err := s.UpsertToolRun(ctx, domain.ToolRun{ID: text, ThreadID: "thread", SessionID: "session", Tool: "read", Status: "ok"}); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := s.AppendDraft(ctx, "thread", "session", int64(i+1), "", text); err != nil {
			t.Fatal(err)
		}
		d, err := s.OpenDraft(ctx, "thread", "session")
		if err != nil {
			t.Fatal(err)
		}
		written := make(chan error, 1)
		go func() {
			m, _, err := s.SettleDraft(ctx, domain.Message{ID: domain.MessageID(text), ThreadID: "thread", SessionID: "session", SenderType: "assistant", Content: text}, d, "", nil)
			if err == nil {
				err = s.AttachToolRunsToMessage(ctx, m.SessionID, m.ID)
			}
			written <- err
		}()
		w, err := s.ThreadWindow(ctx, "thread", 100, "")
		if e := <-written; e != nil {
			t.Fatal(e)
		}
		if err != nil {
			t.Fatal(err)
		}
		// Saving a reply and attaching its tools are successive commits.
		// The first can be visible before the second, never the reverse.
		saved := len(w.Messages) == i+1 && w.Messages[i].Content == text
		if saved == (w.Draft.Text == text) || len(w.ToolRuns) != i+1 {
			t.Fatalf("turn %d: saved=%t draft=%q tools=%d", i, saved, w.Draft.Text, len(w.ToolRuns))
		}
		if !saved && w.ToolRuns[i].MessageID != "" {
			t.Fatalf("turn %d: tool already belongs to a missing reply", i)
		}
	}
	w, err := s.ThreadWindow(ctx, "thread", 100, "")
	if err != nil || len(w.Messages) != turns || len(w.ToolRuns) != turns || w.Draft.ID != "" {
		t.Fatalf("final: messages=%d steps=%d draft=%s err=%v", len(w.Messages), len(w.ToolRuns), w.Draft.ID, err)
	}
	for _, r := range w.ToolRuns {
		if string(r.MessageID) != r.ID {
			t.Fatalf("step %s belongs to %s", r.ID, r.MessageID)
		}
	}
}

func TestAgentScopeSurvivesCompletionAndStop(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	scope := domain.StepScope{Agent: "child", Parent: "group", Name: "red", Task: "check Bearer abcdefghijklmnop"}
	for _, id := range []string{"child", "command", "legacy"} {
		run := domain.ToolRun{ID: id, SessionID: "ses", ThreadID: "thr", Tool: "shell"}
		if id != "legacy" {
			run.Scope = scope
		}
		if _, err := s.StartStep(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	step, err := s.UpsertToolRun(ctx, domain.ToolRun{ID: "command", SessionID: "ses", ThreadID: "thr", Status: "ok"})
	if err != nil || step.Scope.Task != "check [REDACTED]" {
		t.Fatalf("%+v %v", step, err)
	}
	if n, err := s.FinalizeRunningToolRuns(ctx, "ses", "interrupted", time.Now()); err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
	view, err := s.ThreadWindow(ctx, "thr", 10, "")
	if err != nil || len(view.ToolRuns) != 3 {
		t.Fatalf("%+v %v", view, err)
	}
	if view.ToolRuns[0].Scope != step.Scope || view.ToolRuns[0].Status != "interrupted" || view.ToolRuns[1].Status != "ok" || view.ToolRuns[2].Scope != (domain.StepScope{}) {
		t.Fatal(view.ToolRuns)
	}
}

func TestFinalizeToolRunsBySessionAndAfterRestart(t *testing.T) {
	s, _ := openTestStore(t)
	ctx, start := t.Context(), time.Now().UTC()
	for id, state := range map[domain.SessionID]domain.SessionStatus{"done": domain.SessionCompleted, "live": domain.SessionRunning} {
		if _, err := s.CreateSession(ctx, domain.Session{ID: id, Status: state}); err != nil {
			t.Fatal(err)
		}
	}
	for id, status := range map[domain.SessionID]string{"done": "started", "live": "running", "gone": "pending"} {
		if _, err := s.UpsertToolRun(ctx, domain.ToolRun{SessionID: id, StartedAt: start, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	end := start.Add(25 * time.Millisecond)
	if n, err := s.FinalizeOrphanedToolRuns(ctx, end); err != nil || n != 2 {
		t.Fatalf("orphans: %d %v", n, err)
	}
	if n, err := s.FinalizeRunningToolRuns(ctx, "live", "stopped", end); err != nil || n != 1 {
		t.Fatalf("live: %d %v", n, err)
	}
	if n, err := s.FinalizeRunningToolRuns(ctx, "live", "", end); err != nil || n != 0 {
		t.Fatalf("settled twice: %d %v", n, err)
	}
	for id, status := range map[domain.SessionID]string{"done": "ok", "live": "stopped", "gone": "interrupted"} {
		runs, err := s.ListToolRunsBySession(ctx, id, 0)
		if err != nil || len(runs) != 1 || runs[0].Status != status || runs[0].DurationMS != 25 || runs[0].CompletedAt == nil || !runs[0].CompletedAt.Equal(end) {
			t.Errorf("%s: %+v %v", id, runs, err)
		}
	}
}
