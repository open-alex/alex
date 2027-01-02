package hub

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func deskSwitchedOn(t *testing.T) (*Hub, *stopDevice) {
	t.Helper()
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	if w := webCall(t, h, "PUT", "/api/v1/desk", map[string]any{"on": true}, viaLocal); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	return h, mac
}

// What the home page says of a matter goes by what was put on record. That its turn has
// ended, and whatever its answer says, makes nothing done.
func TestHowAMatterStands(t *testing.T) {
	commit := strings.Repeat("abc1234567", 4)
	wrap := map[string]any{"action": "wrap"}
	wait := map[string]any{"action": "wait", "until": "release", "commit": commit, "then": "核对线上版本"}
	queue := func(t *testing.T, h *Hub, state string) {
		writeBoard(t, h, "site", "", map[string]any{"commit": commit, "title": "换图标", "state": state, "reason": "用例红了"})
	}
	made := func(t *testing.T, h *Hub, in domain.ThreadID, p store.Product) {
		t.Helper()
		p.ID, p.Thread, p.Kind, p.Title, p.Commit, p.At = domain.NewID("prd"), in, "code", "换图标", commit, time.Now()
		if err := h.store.SaveProduct(t.Context(), p, ""); err != nil {
			t.Fatal(err)
		}
	}
	type turn = protocol.DispatchCommandParams
	for name, tc := range map[string]struct {
		during func(*testing.T, *Hub, *stopDevice, turn)
		after  func(*testing.T, *Hub, *stopDevice, turn)
		breaks bool
		want   string
	}{
		"什么都没登记":   {want: standsGoesOn},
		"登记了没有剩下的": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) { asks(t, h, c, wrap) }, want: standsDone},
		"还有没做的": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) {
			asks(t, h, c, map[string]any{"action": "wrap", "pending": []string{"核对运费"}})
		}, want: standsGoesOn},
		"要他定": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) {
			asks(t, h, c, map[string]any{"action": "wrap", "need_owner": []string{"请定日期"}})
		}, want: standsOwner},
		"问了他": {during: func(t *testing.T, h *Hub, m *stopDevice, c turn) {
			putsQuestion(t, h, c, m.id, threeWays)
			asks(t, h, c, wrap)
		}, want: standsOwner},
		"没跑完": {breaks: true, want: standsBroke},
		"在排队上线": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) {
			queue(t, h, "queued")
			asks(t, h, c, wait)
			asks(t, h, c, wrap)
		}, want: standsShipping},
		"检查没通过": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) {
			queue(t, h, "queued")
			asks(t, h, c, wait)
		}, after: func(t *testing.T, h *Hub, _ *stopDevice, _ turn) { queue(t, h, "failed") }, want: standsFailed},
		"上线了还没去看": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) {
			queue(t, h, "queued")
			asks(t, h, c, wait)
		}, after: func(t *testing.T, h *Hub, _ *stopDevice, _ turn) { queue(t, h, "live") }, want: standsGoesOn},
		"没等也在排队": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) {
			made(t, h, c.ThreadID, store.Product{State: "queued"})
			asks(t, h, c, wrap)
		}, want: standsShipping},
		"没等也没通过": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) {
			made(t, h, c.ThreadID, store.Product{State: releaseFailed, Known: true})
			asks(t, h, c, wrap)
		}, want: standsFailed},
		"上线了没核对": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) {
			made(t, h, c.ThreadID, store.Product{State: releaseLive, Known: true})
			asks(t, h, c, wrap)
		}, want: standsGoesOn},
		"上线了也核对了": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) {
			made(t, h, c.ThreadID, store.Product{State: releaseLive, Known: true, Checked: "线上打开看过"})
			asks(t, h, c, wrap)
		}, want: standsDone},
		"只是提交了": {during: func(t *testing.T, h *Hub, _ *stopDevice, c turn) {
			made(t, h, c.ThreadID, store.Product{State: store.ProductCommitted, Known: true, Checked: "跑过用例"})
			asks(t, h, c, wrap)
		}, want: standsGoesOn},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := deskSwitchedOn(t)
			chat(t, h, "换图标", map[string]string{"harness": "cc", "cwd": "/work/site"})
			cmd := mac.dispatched(1)
			if tc.during != nil {
				tc.during(t, h, mac, cmd)
			}
			if tc.breaks {
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": "protocol_error", "message": "disk is gone"}))
			} else {
				mac.answers(cmd, "都做完了，已经上线，没有问题。")
			}
			if tc.after != nil {
				tc.after(t, h, mac, cmd)
			}
			row := lastRow(t, h)
			for _, r := range timelineOf(t, h, "").Rows {
				if r.Kind == "answer" || r.Kind == "failed" {
					row = r
				}
			}
			if row.Stands != tc.want {
				t.Fatalf("%s %q is %q, want %q", row.Kind, row.Text, row.Stands, tc.want)
			}
			if name == "要他定" && (len(row.Needs) != 1 || row.Needs[0].Title != "请定日期" || row.Needs[0].Version == "") {
				t.Fatalf("%+v", row.Needs)
			}
		})
	}
	h, mac := newerDesk(t)
	chat(t, h, "换图标", nil)
	mac.answers(mac.dispatched(1), "好了")
	if row := lastRow(t, h); row.Stands != "" {
		t.Fatalf("without a desk nothing of this is said: %q", row.Stands)
	}
}

// He has read how it was then. What came of it later stands on the later answer.
func TestAnEarlierAnswerKeepsHowItStood(t *testing.T) {
	h, mac := deskSwitchedOn(t)
	in := chat(t, h, "换图标", map[string]string{"harness": "cc", "cwd": "/work/site"}).ThreadID
	first := mac.dispatched(1)
	commit := strings.Repeat("abc1234567", 4)
	board := func(state string) {
		writeBoard(t, h, "site", "", map[string]any{"commit": commit, "title": "换图标", "state": state})
	}
	board("queued")
	asks(t, h, first, map[string]any{"action": "wait", "until": "release", "commit": commit, "then": "核对"})
	asks(t, h, first, map[string]any{"action": "wrap", "need_owner": []string{"请定颜色"}})
	mac.answers(first, "已经排上")
	stands := func() (out []string) {
		t.Helper()
		for _, r := range timelineOf(t, h, "").Rows {
			if r.Kind == "answer" {
				out = append(out, fmt.Sprintf("%s %d", r.Stands, len(r.Needs)))
			}
		}
		return out
	}
	if got := fmt.Sprint(stands()); got != "[owner 1]" {
		t.Fatal(got)
	}
	need := lastNeed(t, h)
	if err := h.store.SettleRemainder(t.Context(), in, need.ID, "complete", need.Version); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(stands()); got != "[shipping 0]" {
		t.Fatal(got)
	}
	sayOnWeb(viaLocal)(t, h, in, "先看一眼")
	second := mac.dispatched(2)
	asks(t, h, second, map[string]any{"action": "wrap"})
	mac.answers(second, "看过了")
	board("failed")
	if got := fmt.Sprint(stands()); got != "[shipping 0 failed 0]" {
		t.Fatal(got)
	}
}

func lastNeed(t *testing.T, h *Hub) (need needNote) {
	t.Helper()
	for _, r := range timelineOf(t, h, "").Rows {
		for _, n := range r.Needs {
			need = n
		}
	}
	return need
}

// What Alex comes back with by itself leads to the sentence it came from. And what is
// opened has the last answer on its own.
func TestAMatterKnowsWhatHeSaid(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCC)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	now := time.Now()
	r.h.SetClock(func() time.Time { return now })
	r.says("十分钟后看看手册好了没有", nil)
	first := r.turn(1)
	r.settles(first, "done", "", eventAbout(t, first, "看看手册"))
	asks(t, r.h, first, map[string]any{"action": "wait", "until": "time", "seconds": 600, "then": "看看手册好了没有"})
	r.ends(first, "到时候去看")
	now = now.Add(11 * time.Minute)
	r.h.tickControls(t.Context())
	const last = "手册整理好了。"
	second := r.turn(2)
	r.mac.event(second.SessionID, protocol.EventSessionStarted, ending(second, map[string]any{"cli_session_ref": "native"}))
	r.mac.event(second.SessionID, protocol.EventAssistantMessage, ending(second, map[string]any{"text": "刚好那边也重新排上了。\n\n" + last, "last_answer": len(last)}))
	r.mac.event(second.SessionID, protocol.EventSessionCompleted, ending(second, map[string]any{}))
	var got []*timelineRow
	for _, row := range timelineOf(t, r.h, "").Rows {
		if row.Kind == "answer" {
			got = append(got, row)
		}
	}
	if len(got) != 2 || !got[0].AtDesk || got[0].Asked != nil || got[1].AtDesk || got[1].Asked == nil || got[1].Asked.Text != "十分钟后看看手册好了没有" {
		t.Fatal(reads(got))
	}
	if got[1].Brief != last || got[1].Stands != standsGoesOn {
		t.Fatalf("%q %q", got[1].Brief, got[1].Stands)
	}
	if whole := wholeOf(t, r.h, got[1].ID); whole.Final != last || !strings.Contains(whole.Text, "刚好那边") {
		t.Fatalf("%q %q", whole.Final, whole.Text)
	}
}
