package hub

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Read both projections again as a fresh page would. Remainders are in
// home/desk on both pages, while approvals and choices also have owner cards.
func checkOwnerRows(t *testing.T, h *Hub, tid domain.ThreadID, cards, rows int) {
	t.Helper()
	for range 2 {
		w := webCall(t, h, http.MethodGet, "/api/v1/progress", nil, viaLocal)
		var p Progress
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || !p.CanAnswer || p.Home == nil && p.Desk == nil {
			t.Fatalf("read progress: %d %s", w.Code, w.Body)
		}
		var gotCards, gotRows []string
		for _, it := range p.Owner {
			if it.Thread == tid {
				gotCards = append(gotCards, it.Phase+" "+it.Detail)
			}
		}
		for _, it := range append(p.Home, p.Desk...) {
			if it.Thread == tid && it.State == resultOwner {
				gotRows = append(gotRows, it.Title+" "+it.Detail)
			}
		}
		if len(gotCards) != cards || len(gotRows) != rows {
			t.Fatalf("want %d owner cards and %d desk rows, got %q and %q", cards, rows, gotCards, gotRows)
		}
	}
}

func TestDeskOwnerApproval(t *testing.T) {
	for _, via := range []string{"web", "feishu"} {
		t.Run(via, func(t *testing.T) {
			r := newChoiceRig(t)
			res := r.begins("推送分支")
			r.ask(res, "apr_push", "git push")
			checkOwnerRows(t, r.h, res.ThreadID, 1, 1)
			switch via {
			case "feishu":
				if resp := r.tap("apr_push", "approve"); resp.Toast == nil || resp.Toast.Type != "success" {
					t.Fatalf("approve: %+v", resp)
				}
			case "web":
				if w := r.web("POST", "/api/v1/approvals/apr_push/resolve", map[string]any{"approved": true}); w.Code != 200 {
					t.Fatal(w.Body)
				}
			}
			checkOwnerRows(t, r.h, res.ThreadID, 0, 0)
		})
	}
}

func TestDeskOwnerChoice(t *testing.T) {
	for _, via := range []string{"web", "feishu", "typed", "archive", "stop"} {
		t.Run(via, func(t *testing.T) {
			r := newChoiceRig(t)
			res := r.begins("安排导出功能")
			id := r.asks(res)
			checkOwnerRows(t, r.h, res.ThreadID, 1, 1)
			switch via {
			case "web":
				r.picked(id, 1)
			case "feishu":
				if resp := r.taps(id, 1, res.ThreadID); resp.Card == nil {
					t.Fatal(resp.Toast)
				}
			case "typed":
				r.say(res.ThreadID, "先发一版")
			case "archive":
				if w := r.web("PATCH", "/api/v1/threads/"+string(res.ThreadID), map[string]any{"archived": true}); w.Code != 200 {
					t.Fatal(w.Body)
				}
			case "stop":
				mustStop(t, r.h, res.ThreadID, "")
			}
			checkOwnerRows(t, r.h, res.ThreadID, 0, 0)
			if via == "archive" || via == "stop" {
				return
			}
			if next := nextDispatch(t, r.to); next.SessionID != res.SessionID {
				t.Fatalf("wrong session: %+v", next)
			}
			r.device(res, protocol.EventAssistantMessage, map[string]any{"text": "已发第一版。"})
			r.finish(res)
			checkOwnerRows(t, r.h, res.ThreadID, 0, 0)
		})
	}
}

func TestDeskOwnerStoppedApproval(t *testing.T) {
	r := newApprovalRig(t)
	r.connect(r.sess.ID)
	r.ask("apr_stop")
	checkOwnerRows(t, r.h, r.th.ID, 1, 1)
	r.stop()
	checkOwnerRows(t, r.h, r.th.ID, 0, 0)
	r.event(protocol.EventSessionError, map[string]any{"stopped": true, "command_id": "cmd_push"})
	checkOwnerRows(t, r.h, r.th.ID, 0, 0)
}

// Stopping a turn does not answer what it already wrote down. A question that
// stays can be put aside with one click, one that vanishes is forgotten.
func TestDeskOwnerStoppedWrap(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "安排展览", nil)
	first := mac.dispatched(1)
	mac.works(first, "work")
	asks(t, h, first, map[string]any{"action": "wrap", "need_owner": []string{"选日期"}})
	mustStop(t, h, res.ThreadID, "")
	mac.killed(first)
	checkOwnerRows(t, h, res.ThreadID, 0, 1)
	row := wrapRows(t, h)["选日期"]
	if err := h.store.SettleRemainder(t.Context(), res.ThreadID, row.ID, "complete", row.Version); err != nil {
		t.Fatal(err)
	}
	checkOwnerRows(t, h, res.ThreadID, 0, 0)
}

func TestDeskOwnerRelease(t *testing.T) {
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	now := time.Now()
	h.SetClock(func() time.Time { return now })
	commit := strings.Repeat("b", 40)
	board := func(name, state string) {
		writeBoard(t, h, name, "", map[string]any{"commit": commit, "title": "更新图标", "state": state})
	}
	board("site", "queued")
	res := chat(t, h, "上线后核对", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "release", "commit": commit[:9], "then": "核对图标"})
	mac.answers(cmd, "已登记")
	// Its turn comes by itself, however long the line is.
	for range 2 {
		now = now.Add(stallInterval + time.Minute)
		if err := os.Chtimes(boardAt(t, h, "site"), now, now); err != nil {
			t.Fatal(err)
		}
		h.tickControls(t.Context())
		checkOwnerRows(t, h, res.ThreadID, 0, 0)
	}
	// Nothing heard from the tool any more: that is for him to know.
	now = now.Add(releaseQuiet)
	h.tickControls(t.Context())
	checkOwnerRows(t, h, res.ThreadID, 1, 1)
	// It is back, and the question goes away again.
	if err := os.Chtimes(boardAt(t, h, "site"), now, now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * conditionInterval)
	h.tickControls(t.Context())
	checkOwnerRows(t, h, res.ThreadID, 0, 0)
	now = now.Add(releaseQuiet + stallInterval)
	h.tickControls(t.Context())
	checkOwnerRows(t, h, res.ThreadID, 1, 1)
	board("another", "live")
	checkOwnerRows(t, h, res.ThreadID, 1, 1)
	writeBoard(t, h, "site", "", map[string]any{"commit": commit[:9] + strings.Repeat("c", 31), "state": "live"}, map[string]any{"commit": commit, "state": "queued"})
	checkOwnerRows(t, h, res.ThreadID, 1, 1)
	board("site", "live")
	checkOwnerRows(t, h, res.ThreadID, 0, 0)
	p, err := h.progress(t.Context())
	if err != nil || len(p.Waiting) != 1 || p.Waiting[0].AskAt != nil || !strings.Contains(p.Waiting[0].Detail, "已上线") {
		t.Fatalf("release before wake: %+v %v", p.Waiting, err)
	}
	mac.noMore(1)
	now = now.Add(2 * conditionInterval)
	h.tickControls(t.Context())
	next := mac.dispatched(2)
	mac.answers(next, "已核对")
	checkOwnerRows(t, h, res.ThreadID, 0, 0)
}

// A device upgrade has no link to free-form notes. Its new registration
// does end the offline notice of the work it took back.
func TestDeskOwnerDeviceReturnsUpgraded(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	r.says("派出去整理记录", nil)
	first := r.turn(1)
	id := eventAbout(t, first, "整理记录")
	tid := r.starts(first, id, 1, "整理记录")
	r.settles(first, "todo", "等记录", id)
	r.ends(first, "已交出去")
	task := r.work(tid, 1)
	r.mac.begins(task)
	r.mac.drop()
	now := time.Now().Add(25 * time.Minute)
	setTestNow(r.h, now)
	deskNews(t.Context(), r.h, r.desk)
	setTestNow(r.h, now.Add(askAfterNotice+time.Minute))
	checkDelay(t, r.h, tid, "offline", true)
	checkOwnerRows(t, r.h, tid, 1, 1)
	r.mac.version, r.mac.commit = "3.0.2", upgradeNew
	r.mac.connect(task.SessionID)
	checkDelay(t, r.h, tid, "", false)
	checkOwnerRows(t, r.h, tid, 0, 0)
	deskNews(t.Context(), r.h, r.desk)
	if open, err := r.h.store.OpenDeskDelays(t.Context()); err != nil || len(open) != 0 {
		t.Fatalf("offline notice after upgrade: %+v %v", open, err)
	}
}
