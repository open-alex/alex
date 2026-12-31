package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// The owner either picks Feishu in automations or asks for the task in
// conversation. The run has its own device session in both cases.
func scheduledDesk(t *testing.T) (*phoneDesk, *ownerNotices) {
	t.Helper()
	d := newPhoneDesk(t, false)
	d.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	d.h.feishuMgr.activeClient = d.h.feishuClient.(*feishu.OpenLarkClient)
	if w := webCall(t, d.h, "PUT", "/api/v1/tiers/fast", map[string]any{"candidates": []map[string]string{{"harness": "fake"}}}, viaDomain); w.Code != 200 {
		t.Fatal(w.Body)
	}
	setTestNow(d.h, time.Now().Add(-2*time.Hour))
	n := &ownerNotices{hub: d.h}
	n.tick(t.Context())
	return d, n
}

func (d *phoneDesk) scheduledFilesRun(text string) protocol.AdapterStartRequest {
	d.Helper()
	if n := clocked(d.T, d.h, d.h.now().Add(time.Hour+time.Second)); n != 1 {
		d.Fatalf("%d runs", n)
	}
	req := d.starts()
	for name, content := range map[string]string{"chart.png": pngStart + "chart", "summary.pdf": "%PDF report", "ignore.txt": "not marked", "access.key": "sensitive"} {
		if err := os.WriteFile(filepath.Join(req.CWD, name), []byte(content), 0600); err != nil {
			d.Fatal(err)
		}
	}
	d.answers(req.SessionID, text)
	waitForCondition(d.T, 5*time.Second, func() bool {
		sess, _ := d.h.store.GetSession(d.Context(), req.SessionID)
		return sess.Status == domain.SessionCompleted && d.h.AtRest(d.Context(), sess.ThreadID)
	}, "scheduled result")
	d.h.TickTriggers(d.Context())
	return req
}

const scheduledFilesReply = "巡检结果\n\n![图](chart.png)\n\n![报告](summary.pdf) [底稿](ignore.txt)"

func TestScheduledResultCarriesFiles(t *testing.T) {
	for _, where := range []string{"local", "domain", "feishu"} {
		t.Run(where, func(t *testing.T) {
			d, n := scheduledDesk(t)
			var origin domain.ThreadID
			if where == "local" {
				newTask(t, d.h, map[string]any{"report": "feishu", "schedule_expr": "1h", "name": "巡检 ![不能发的文件](ignore.txt)"})
			} else {
				var req protocol.AdapterStartRequest
				if where == "feishu" {
					origin = tellFeishu(t, d.h, "om_daily", "每小时巡检，把图和报告给我").ThreadID
				} else {
					w := webCall(t, d.h, "POST", "/api/v1/chat/send", map[string]any{"harness": "fake", "prompt": "每小时巡检，把图和报告给我"}, viaDomain)
					var sent SendResult
					if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sent) != nil {
						t.Fatal(w.Body)
					}
					origin = sent.ThreadID
				}
				req = d.starts()
				asks(t, d.h, protocol.DispatchCommandParams{SessionID: req.SessionID}, map[string]any{"action": "schedule", "what": "do", "cron": "@every 1h", "then": "巡检", "name": "每时巡检"})
				d.answers(req.SessionID, "已安排")
				settled(t, d.h, origin)
				if where == "feishu" {
					waitForCondition(t, 5*time.Second, func() bool { return d.mock.mark("om_daily") == "DONE" }, "private card")
				}
			}
			d.h.feishuMgr.activeClient = nil
			req := d.scheduledFilesRun(scheduledFilesReply)
			if !strings.Contains(req.LedgerBlock, "![名字](路径)") {
				t.Errorf("missing file instructions: %s", req.LedgerBlock)
			}
			n.tick(t.Context())
			if len(d.mock.took()) != 0 {
				t.Fatal("sent while disconnected")
			}
			d.h.feishuMgr.activeClient = d.h.feishuClient.(*feishu.OpenLarkClient)
			n = &ownerNotices{hub: d.h}
			n.tick(t.Context())
			if got := d.mock.took(); len(got) != 1 || got[0].Data != pngStart+"chart" || got[0].Kind != "message" {
				t.Fatalf("the card did not receive the run's picture: %+v", got)
			}
			if origin != "" {
				var sid domain.SessionID
				if err := d.h.store.Reader().QueryRowContext(t.Context(), `SELECT session_id FROM messages WHERE thread_id=? AND sender_id=?`, origin, store.NewsSender).Scan(&sid); err != nil || sid != req.SessionID {
					t.Fatalf("the page got session %q instead of %q: %v", sid, req.SessionID, err)
				}
			}
			// Recover the file queue after the card has already gone out.
			feishuOnline(t, d.h)
			waitForCondition(t, 10*time.Second, func() bool { return d.settled() && len(d.mock.took()) >= 2 }, "the file below the card")
			n.tick(t.Context())
			d.reopens(`UPDATE outbox SET status='pending' WHERE idempotency_key GLOB 'feishu-files-*'`)
			waitForCondition(t, 10*time.Second, d.settled, "the duplicate delivery to settle")
			up := d.mock.took()
			if len(up) != 2 || up[1].Kind != "pdf" || up[1].Name != "summary.pdf" || up[1].Data != "%PDF report" {
				t.Fatalf("uploads: %+v", up)
			}
			cards, files := 0, 0
			for _, call := range d.mock.snapshotCalls() {
				if strings.Contains(call.Body, "![图]("+up[0].Key+")") {
					cards++
				}
				if strings.Contains(call.Body, up[1].Key) {
					files++
				}
			}
			if cards != 1 || files != 1 {
				t.Fatalf("%d cards, %d files", cards, files)
			}
			if where == "feishu" && !strings.Contains(d.mock.under("om_daily"), up[0].Key) {
				t.Fatalf("wrong conversation: %s", d.mock.under("om_daily"))
			}
		})
	}
}

// A stale account, a group, a different private recipient or a forged file
// path cannot use the notice as a way to obtain files.
func TestScheduledFilesKeepTheirAudience(t *testing.T) {
	d, n := scheduledDesk(t)
	ctx := t.Context()
	newTask(t, d.h, map[string]any{"report": "feishu", "schedule_expr": "1h"})
	req := d.scheduledFilesRun("![报告](summary.pdf) ![私密](access.key)")
	n.tick(ctx)
	rows, err := d.h.store.ListOutbox(ctx, "sent")
	if err != nil {
		t.Fatal(err)
	}
	var row domain.OutboxEntry
	for _, r := range rows {
		if strings.HasPrefix(r.IdempotencyKey, noticePrefix+taskPrefix) {
			row = r
		}
	}
	if row.ID == "" {
		t.Fatal("missing result card")
	}
	var state noticeState
	if err := json.Unmarshal([]byte(row.PayloadJSON), &state); err != nil || state.Finding == nil {
		t.Fatalf("no delivery record: %v", err)
	}
	for _, bad := range []func(*scheduledAnswer){
		func(f *scheduledAnswer) { f.Route.OwnerScope = "" },
		func(f *scheduledAnswer) { f.Route.OwnerScope = "former-owner" },
		func(f *scheduledAnswer) { f.Route.ChatType = "group" },
		func(f *scheduledAnswer) { f.Route.ChatID = "oc_elsewhere" },
		func(f *scheduledAnswer) { f.Reply = "unrelated" },
	} {
		modified := state
		f := *state.Finding
		bad(&f)
		modified.Finding = &f
		if _, err := d.h.store.Writer().ExecContext(ctx, "UPDATE outbox SET payload_json=? WHERE id=?", modified.String(), row.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := answerOf(ctx, d.h, row.ID); err == nil {
			t.Fatalf("accepted %+v", f)
		}
	}
	if _, err := d.h.store.Writer().ExecContext(ctx, "UPDATE outbox SET payload_json=? WHERE id=?", row.PayloadJSON, row.ID); err != nil {
		t.Fatal(err)
	}
	a, err := answerOf(ctx, d.h, row.ID)
	if err != nil || a.session != req.SessionID {
		t.Fatalf("wrong source %v %v", a.session, err)
	}
	if _, err = a.give(ctx, d.h, "ignore.txt", true); err == nil {
		t.Fatal("the task did not mark that file")
	}
	feishuOnline(t, d.h)
	waitForCondition(t, 10*time.Second, d.settled, "the ordinary report to arrive")
	if got := d.mock.took(); len(got) != 1 || got[0].Data != "%PDF report" {
		t.Fatalf("unexpected uploads: %+v", got)
	}
	if _, all := d.offers(); all["发给我"] == nil {
		t.Fatal("a private file requires the owner's tap")
	}
}

func TestOnlyScheduledResultsCanCarryFiles(t *testing.T) {
	d, n := scheduledDesk(t)
	ctx := t.Context()
	newTask(t, d.h, map[string]any{"report": "web", "schedule_expr": "1h"})
	d.scheduledFilesRun(scheduledFilesReply)
	n.tick(ctx)
	if len(d.mock.took()) != 0 {
		t.Fatal("a task set to web uploaded files")
	}
	first := tellFeishu(t, d.h, "om_remind", "过一小时提醒我检查")
	cmd := d.starts()
	asks(t, d.h, protocol.DispatchCommandParams{SessionID: cmd.SessionID}, map[string]any{"action": "schedule", "what": "remind", "then": "检查 ![图](chart.png)", "seconds": 600})
	d.makes("chart.png", pngStart+"not a result")
	d.answers(cmd.SessionID, "定好了")
	settled(t, d.h, first.ThreadID)
	clocked(t, d.h, d.h.now().Add(11*time.Minute))
	n.tick(ctx)
	if len(d.mock.took()) != 0 {
		t.Fatal("a reminder uploaded files")
	}
}
