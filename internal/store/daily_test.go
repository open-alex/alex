package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// Use the actual message and instruction schema, with deliberately controlled
// timestamps. A report must be reproducible at a local day boundary.
type dayBook struct {
	*matters
	now time.Time
}

func newDayBook(t *testing.T) *dayBook {
	t.Helper()
	m := newMatters(t)
	if err := m.CreateAgent(t.Context(), domain.Agent{ID: "agt", Name: "alex"}); err != nil {
		t.Fatal(err)
	}
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	return &dayBook{m, time.Date(2026, 3, 9, 12, 0, 0, 0, zone)}
}
func (b *dayBook) exec(query string, args ...any) {
	b.t.Helper()
	if _, err := b.Writer().ExecContext(b.t.Context(), query, args...); err != nil {
		b.t.Fatal(err)
	}
}
func (b *dayBook) ask(name, entry string, at time.Time) domain.MessageID {
	b.t.Helper()
	msg, err := b.AppendMessage(b.t.Context(), domain.Message{ThreadID: b.ids[name], SenderType: "user", SenderID: "web", Content: "本人原话不出现在报告 " + name, CreatedAt: at})
	if err != nil {
		b.t.Fatal(err)
	}
	if entry != "" {
		if err = b.MarkOwnerWord(b.t.Context(), msg.ID, entry, ""); err != nil {
			b.t.Fatal(err)
		}
	}
	return msg.ID
}
func (b *dayBook) finish(name string, message domain.MessageID, start time.Time, duration time.Duration, status string) {
	b.t.Helper()
	sess, err := b.CreateSession(b.t.Context(), domain.Session{ThreadID: b.ids[name], Status: domain.SessionCompleted})
	if err != nil {
		b.t.Fatal(err)
	}
	end := start.Add(duration).UTC()
	start = start.UTC()
	id := domain.NewID("cmd")
	item, err := json.Marshal(MissionMailboxItem{ID: id, CommandID: id, ThreadID: b.ids[name], InputID: message, SessionID: sess.ID, Status: status, StartedAt: &start, ProcessedAt: &end})
	if err != nil {
		b.t.Fatal(err)
	}
	b.exec("INSERT INTO instructions(id,source,item,delivery,updated_at) VALUES(?,'chat',?,?,?)", id, string(item), status, end.Format(time.RFC3339Nano))
}
func (b *dayBook) read(binding string) DailyFeedback {
	b.t.Helper()
	got, err := b.OwnerDaily(b.t.Context(), b.now, "alex", binding)
	if err != nil {
		b.t.Fatal(err)
	}
	return got
}
func TestDailyCalendarAndRepeatedReceipts(t *testing.T) {
	b := newDayBook(t)
	b.opens("四月对账", "").opens("复核退款", "四月对账")
	yesterday := time.Date(2026, 3, 8, 0, 0, 0, 0, b.now.Location()) // daylight saving, 23 hours
	week := yesterday.AddDate(0, 0, -5)
	for _, at := range []time.Time{week.Add(-time.Nanosecond), b.now.Add(time.Second)} {
		b.finish("四月对账", b.ask("四月对账", "web", at), at, time.Minute, "done")
	}
	b.finish("四月对账", b.ask("四月对账", "web", week), week, time.Minute, "failed")
	b.finish("四月对账", b.ask("四月对账", "web", yesterday.Add(-time.Nanosecond)), yesterday, time.Minute, "failed")
	latest := b.ask("复核退款", "web", yesterday)
	b.finish("复核退款", latest, yesterday, 6*time.Second, "failed")
	b.finish("复核退款", latest, yesterday.Add(7*time.Second), 2*time.Second, "done")
	got := b.read("")
	if got.From != "2026-03-08" || got.Through != "2026-03-09 12:00" || len(got.Recent) != 1 || len(got.Recent[0].Records) != 1 ||
		got.Recent[0].Title != "四月对账" || got.Recent[0].Millis != 2000 || got.Recent[0].Timed != 1 ||
		got.Recent[0].Records[0].Message != latest || got.Recent[0].Records[0].Thread != b.ids["复核退款"] ||
		len(got.Repeated) != 1 || len(got.Repeated[0].Records) != 3 || len(got.Failures) != 1 || len(got.Failures[0].Records) != 2 {
		t.Fatalf("%+v", got)
	}
	if _, err := b.SplitThread(t.Context(), b.ids["复核退款"]); err != nil {
		t.Fatal(err)
	}
	got = b.read("")
	if len(got.Repeated) != 0 || len(got.Recent) != 1 || got.Recent[0].Title != "复核退款" {
		t.Fatalf("topic split: %+v", got)
	}
}

func TestDailyOnlyCurrentPrivateOwnerRecords(t *testing.T) {
	b := newDayBook(t)
	b.opens("个人核对", "").opens("其他人参与", "").opens("已撤回", "").opens("归档", "").opens("未知来源", "")
	b.begins("飞书私聊", domain.Thread{ChatID: b.chat("feishu", "dm", "owner")}, "")
	b.begins("飞书群", domain.Thread{ChatID: b.chat("feishu", "ext:team", "ext:team")}, "")
	b.begins("自动化", domain.Thread{ChatID: b.chat("trigger", "trigger:night", "owner")}, "")
	b.begins("对外助手", domain.Thread{ChatID: b.chat("web", "ext:other", "ext:other")}, "")
	b.begins("代发", domain.Thread{ChatID: b.chat("web", "public", "owner")}, "")
	at := b.now.Add(-time.Hour)
	for name := range b.ids {
		entry := "web"
		if name == "飞书私聊" {
			entry = "feishu first"
		}
		if name == "未知来源" {
			entry = ""
		}
		id := b.ask(name, entry, at)
		b.finish(name, id, at, time.Second, "done")
	}
	b.ask("其他人参与", "", at)
	b.exec("UPDATE messages SET recalled=1 WHERE thread_id=?", b.ids["已撤回"])
	b.exec("UPDATE threads SET archived_at=? WHERE id=?", at.UTC().Format(time.RFC3339Nano), b.ids["归档"])
	b.exec("UPDATE threads SET begun_by='other' WHERE id=?", b.ids["代发"])
	b.exec("INSERT INTO outbox (id,channel,chat_id,thread_id,idempotency_key,payload_json,created_at,updated_at) VALUES('o','feishu','dm',?,'k',?,'','')", b.ids["飞书私聊"], `{"chat_id":"dm","chat_type":"p2p","owner_scope":"first"}`)
	for binding, want := range map[string]int{"first": 2, "changed": 1, "": 1} {
		got := b.read(binding)
		raw, _ := json.Marshal(got)
		if len(got.Recent) != want || !strings.Contains(string(raw), "个人核对") || strings.Contains(string(raw), "本人原话") || strings.Contains(string(raw), "飞书私聊") != (want == 2) {
			t.Fatalf("%s: %s", binding, raw)
		}
	}
	b.exec("UPDATE outbox SET payload_json=? WHERE id='o'", `{"chat_id":"another","chat_type":"group","owner_scope":"first"}`)
	if got := b.read("first"); len(got.Recent) != 1 {
		t.Fatalf("shared: %+v", got)
	}
}

func TestDailyInactiveGoalsIncludePrivateNotesOnly(t *testing.T) {
	b := newDayBook(t)
	b.opens("待办", "").opens("未经确认", "")
	old := b.now.AddDate(0, 0, -14)
	note := b.ask("待办", "web", old)
	foreign := b.ask("未经确认", "", old)
	for _, title := range []string{"先记下的事", "已完成", "不做了", "还没到期", "别人的记录"} {
		id := b.goal(title)
		at, status := old, domain.MissionActive
		switch title {
		case "已完成":
			status = domain.MissionCompleted
		case "不做了":
			status = domain.MissionArchived
		case "还没到期":
			at = old.Add(time.Second)
		case "先记下的事", "别人的记录":
			asked := note
			if title == "别人的记录" {
				asked = foreign
			}
			if err := b.FinishOwnerRequest(t.Context(), asked, "later:test", OwnerRequest{Mission: id}); err != nil {
				t.Fatal(err)
			}
		}
		b.exec("UPDATE missions SET status=?,updated_at=? WHERE id=?", status, at.UTC().Format(time.RFC3339Nano), id)
	}
	if got := b.read(""); len(got.Inactive) != 1 || got.Inactive[0].Title != "先记下的事" || got.Inactive[0].Last != old.Format(time.DateOnly) {
		t.Fatalf("%+v", got)
	}
	b.exec("UPDATE messages SET recalled=1 WHERE id=?", note)
	if got := b.read(""); len(got.Inactive) != 0 {
		t.Fatalf("withdrawn: %+v", got)
	}
}
