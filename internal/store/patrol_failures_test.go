package store

import (
	"slices"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func failureReport(t *testing.T, s *Store, chat domain.ChatID, by Origin, at time.Time) domain.Message {
	t.Helper()
	th, err := s.CreateThread(t.Context(), domain.Thread{ChatID: chat, AgentID: "agt"}, by)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.CreateSession(t.Context(), domain.Session{ThreadID: th.ID, NodeID: "mac", Harness: domain.HarnessCC, Status: domain.SessionRunning})
	if err != nil {
		t.Fatal(err)
	}
	return domain.Message{ID: domain.MessageID(domain.NewID("msg")), ChatID: chat, ThreadID: th.ID, SessionID: sess.ID,
		SenderType: "system", SenderID: string(sess.Harness), Direction: "outbound", Content: "[error: api_5xx] report", CreatedAt: at}
}

func TestPatrolFailuresFollowEventsNotSessionStatus(t *testing.T) {
	ctx := t.Context()
	s := newMatters(t)
	start := time.Date(2026, 12, 29, 1, 2, 3, 0, time.UTC)
	end := start.Add(time.Second)
	m := failureReport(t, s.Store, s.chat("web", "main", "owner"), ByOwner, start)
	put := func(id domain.MessageID, at time.Time, class domain.ErrorClass) {
		t.Helper()
		msg := m
		msg.ID, msg.CreatedAt = id, at
		if _, err := s.AppendDeviceFailure(ctx, msg, class); err != nil {
			t.Fatal(err)
		}
	}
	put("before", start.Add(-time.Nanosecond), domain.ErrModel)
	put("first", start, domain.ErrTimeout) // The text names a different class.
	put("first", start, domain.ErrTimeout) // lost acknowledgement
	put("last", end.Add(-time.Nanosecond), domain.ErrProtocol)
	put("after", end, domain.ErrModel)
	for _, class := range []domain.ErrorClass{domain.ErrNoCredit, domain.ErrQuotaExhaust, domain.ErrRateLimit, domain.ErrNone, "", "stopped", "unknown"} {
		put("", start, class)
	}
	if _, err := s.AppendMessage(ctx, m); err != nil { // even an exact copy of an old error
		t.Fatal(err)
	}
	if err := s.UpdateSessionStatusOnly(ctx, m.SessionID, domain.SessionInterrupted); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSession(ctx, domain.Session{ThreadID: m.ThreadID, NodeID: "other", Harness: domain.HarnessCodex, Status: domain.SessionCompleted}); err != nil {
		t.Fatal(err)
	}
	got, err := s.PatrolFailures(ctx, start, end)
	want := []PatrolFailure{
		{m.ThreadID, m.ChatID, m.SessionID, "last", "mac", domain.HarnessCC, domain.ErrProtocol, end.Add(-time.Nanosecond), false},
		{m.ThreadID, m.ChatID, m.SessionID, "first", "mac", domain.HarnessCC, domain.ErrTimeout, start, false},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("events: %+v, %v", got, err)
	}
}

func TestPatrolFailuresOnlyFromPrivateDeviceReports(t *testing.T) {
	ctx := t.Context()
	s := newMatters(t)
	now := time.Now().UTC()
	local := s.chat("web", "main", "owner")
	write := func(m domain.Message) {
		t.Helper()
		if _, err := s.AppendDeviceFailure(ctx, m, domain.ErrProtocol); err != nil {
			t.Fatal(err)
		}
	}
	for _, chat := range []domain.ChatID{s.chat("feishu", "ext:group", "owner"), s.chat("feishu", "ext:dm:other", "owner"),
		s.chat("web", "outside", "ext:guest"), s.chat("feishu", "progress:unverified", "owner")} {
		write(failureReport(t, s.Store, chat, ByOwner, now))
	}
	write(failureReport(t, s.Store, local, ByOther, now))
	m := failureReport(t, s.Store, local, ByOwner, now)
	for _, alter := range []func(*domain.Message){
		func(a *domain.Message) { a.SenderType = "user" },
		func(a *domain.Message) { a.SenderType = "assistant" },
		func(a *domain.Message) { a.SenderID = "hub" },
		func(a *domain.Message) { a.Direction = "inbound" },
		func(a *domain.Message) { a.ExternalMsgID = "other" },
		func(a *domain.Message) { a.ChatID = "another" },
		func(a *domain.Message) { a.ThreadID = "another" },
		func(a *domain.Message) { a.Recalled = true },
	} {
		other := m
		other.ID = ""
		alter(&other)
		write(other)
	}
	archived := failureReport(t, s.Store, local, ByOwner, now)
	write(archived)
	if _, err := s.Writer().ExecContext(ctx, "UPDATE threads SET archived_at=? WHERE id=?", nowRFC3339(), archived.ThreadID); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"unverified", "others", "recalled", "interrupted", "confirmed"} {
		ask, err := s.AppendMessage(ctx, domain.Message{ChatID: m.ChatID, ThreadID: m.ThreadID, SessionID: m.SessionID, SenderType: "user", Direction: "inbound", Recalled: kind == "recalled", Content: "[error: timeout] copied"})
		if err != nil {
			t.Fatal(err)
		}
		item := MissionMailboxItem{ID: kind, InputID: ask.ID, NodeID: "mac", SessionID: m.SessionID, ThreadID: m.ThreadID, Proved: kind != "unverified", Others: kind == "others"}
		if err := s.QueueDelivery(ctx, Delivery{Item: item, Source: "chat"}); err != nil {
			t.Fatal(err)
		}
		if err := s.ClaimDelivery(ctx, kind); err != nil {
			t.Fatal(err)
		}
		m.ID = domain.MessageID("error-" + kind)
		write(m)
		state := "failed"
		if kind == "interrupted" {
			state = kind
		}
		if err := s.SettleDelivery(ctx, kind, m.SessionID, state); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.PatrolFailures(ctx, now, now.Add(time.Second)); err != nil || len(got) != 1 || got[0].MessageID != "error-confirmed" {
		t.Fatalf("wrong reports: %+v, %v", got, err)
	}
}

func TestPatrolFailuresReadOnlyRecognizedLegacyHeaders(t *testing.T) {
	ctx := t.Context()
	s := newMatters(t)
	now := time.Now().UTC()
	m := failureReport(t, s.Store, s.chat("web", "old", "owner"), ByOwner, now)
	if _, err := s.Writer().ExecContext(ctx, "UPDATE threads SET begun_by='' WHERE id=?", m.ThreadID); err != nil {
		t.Fatal(err)
	}
	old := func(sender, content string) domain.MessageID {
		t.Helper()
		id := domain.MessageID(domain.NewID("msg"))
		_, err := s.Writer().ExecContext(ctx, `INSERT INTO messages(id,chat_id,thread_id,session_id,sender_type,sender_id,direction,content,created_at)
 VALUES(?,?,?,?,'system',?,'outbound',?,?)`, id, m.ChatID, m.ThreadID, m.SessionID, sender, content, now.Format(time.RFC3339Nano))
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	old("cc", "[error: timeout] no verified owner")
	question, err := s.AppendMessage(ctx, domain.Message{ThreadID: m.ThreadID, ChatID: m.ChatID, SenderType: "user", Direction: "inbound"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkOwnerWord(ctx, question.ID, "web", ""); err != nil {
		t.Fatal(err)
	}
	m.Content = "[error: protocol_error] report"
	m.ID = old("cc", m.Content)
	if _, err := s.AppendDeviceFailure(ctx, m, domain.ErrProtocol); err != nil {
		t.Fatalf("replayed a pre-upgrade event: %v", err)
	}
	old("cc", "[error: timeout resets=123 pending-copy] report")
	old("cc", "[error: rate_limit resets=123] report")
	old("cc", "[error: auth_invalid unexpected] report")
	old("cc", "[error: no_credit] report")
	old("cc", "[error: auth_invalid")
	old("hub", "[error: api_5xx] report")
	got, err := s.PatrolFailures(ctx, now, now.Add(time.Second))
	if err != nil || len(got) != 2 || got[0].Class != domain.ErrTimeout || got[1].Class != domain.ErrProtocol {
		t.Fatalf("legacy: %+v, %v", got, err)
	}
}
