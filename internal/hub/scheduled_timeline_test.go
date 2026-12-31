package hub

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestScheduledResultOnTimeline(t *testing.T) {
	for _, report := range []string{"web", "feishu"} {
		t.Run(report, func(t *testing.T) {
			h, mac := ownerDesk(t)
			if err := switchDesk(t.Context(), h, true); err != nil {
				t.Fatal(err)
			}
			id := newTask(t, h, map[string]any{"report": report})
			pressed(t, h, id)
			run := mac.dispatched(1)
			if rows := timelineOf(t, h, "").Rows; len(rows) != 0 || unreadReply(t, h, run.ThreadID) != "" {
				t.Fatalf("before completion: %s", reads(rows))
			}
			mac.finds(run, "两台设备需要更新")
			desk := deskRows(t, h)
			if !slices.ContainsFunc(desk, func(m deskMatter) bool { return m.Thread == run.ThreadID && strings.Contains(m.Title, "巡检") }) {
				t.Errorf("missing from desk: %+v", desk)
			}
			rows := timelineOf(t, h, "").Rows
			if len(rows) != 1 || rows[0].Text != "两台设备需要更新" || rows[0].Thread.ID != run.ThreadID || !rows[0].UnreadReply || rows[0].ID != unreadReply(t, h, run.ThreadID) {
				t.Fatalf("want only the unread result: %+v %s", rows, reads(rows))
			}
			if got := wholeOf(t, h, rows[0].ID); got.Text != rows[0].Text {
				t.Fatal(got)
			}
			if w := webCall(t, h, "POST", "/api/v1/threads/"+string(run.ThreadID)+"/seen?reply="+rows[0].ID, nil, viaDomain); w.Code != 200 {
				t.Fatal(w.Body)
			}
			if again := timelineOf(t, h, "").Rows; len(again) != 1 || again[0].UnreadReply || again[0].ID != rows[0].ID {
				t.Fatalf("after reading: %s", reads(again))
			}
		})
	}
}

func TestScheduledReportOnceAndQuiet(t *testing.T) {
	h, mac := ownerDesk(t)
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "有变化才告诉我"}, viaLocal)
	cmd := mac.dispatched(1)
	asks(t, h, cmd, map[string]any{"action": "schedule", "what": "do", "name": "巡检", "then": "检查设备", "cron": "@every 1h", "news_only": true})
	mac.answers(cmd, "定好了")
	if err := switchDesk(t.Context(), h, true); err != nil {
		t.Fatal(err)
	}
	id := only(t, h).ID
	for i, text := range []string{"没有新情况。", "发现两台新设备"} {
		pressed(t, h, id)
		run := mac.dispatched(i + 2)
		mac.finds(run, text)
		clocked(t, h, h.now().Add(time.Second))
		rows := timelineOf(t, h, "").Rows
		var found int
		for _, r := range rows {
			if strings.Contains(r.Text, text) {
				found++
				if r.Thread.ID != res.ThreadID || r.Kind != "news" || !r.UnreadReply {
					t.Errorf("unexpected result: %+v", r)
				}
			}
		}
		if found != i || unreadReply(t, h, run.ThreadID) != "" {
			t.Fatalf("got %d results for %s: %s", found, text, reads(rows))
		}
		if i == 0 && slices.ContainsFunc(deskRows(t, h), func(m deskMatter) bool { return m.Thread == run.ThreadID }) {
			t.Error("quiet run on desk")
		}
	}
}

func TestScheduledResultWithoutText(t *testing.T) {
	h, mac := ownerDesk(t)
	id := newTask(t, h, nil)
	pressed(t, h, id)
	run := mac.rest(1)
	rows := timelineOf(t, h, "").Rows
	if len(rows) != 1 || rows[0].Thread.ID != run.ThreadID || rows[0].Text != "跑完了，没有文字答复。" || !rows[0].UnreadReply {
		t.Fatalf("missing completion: %s", reads(rows))
	}
}
