package hub

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// The owner opened this mission on the domain and has a reply from a real
// turn. Nothing in the tests fabricates an execution result in storage.
type reviewDesk struct {
	*testing.T
	h    *Hub
	mac  *stopDevice
	mid  domain.MissionID
	item store.MissionMailboxItem
}

func reviewableMission(t *testing.T) *reviewDesk {
	t.Helper()
	h, mac := ownerDesk(t)
	ag, _, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := h.store.CreateMission(t.Context(), domain.Mission{AgentID: ag.ID, Title: "值班说明"}, "写一份值班说明", nil, []string{"列出联系人", "说明升级流程", "补充交接时间", "写明轮换规则"}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	d := &reviewDesk{T: t, h: h, mac: mac, mid: m.ID}
	d.post("instruct", map[string]any{"instruction": "先交一版", "request_id": "start"}, 200)
	first := mac.dispatched(1)
	mac.answers(first, "已整理值班说明")
	settled(t, h, first.ThreadID)
	items, err := h.store.ListMissionMailbox(t.Context(), m.ID)
	if err != nil || len(items) != 1 || items[0].Status != "done" || items[0].ReplyID == "" {
		t.Fatalf("no result: %+v %v", items, err)
	}
	d.item = items[0]
	return d
}
func (d *reviewDesk) path() string { return "/api/v1/missions/" + string(d.mid) }
func (d *reviewDesk) post(action string, body map[string]any, code int) []byte {
	d.Helper()
	w := webCall(d.T, d.h, "POST", d.path()+"/"+action, body, viaDomain)
	if w.Code != code {
		d.Fatalf("%s %v: %d %s", action, body, w.Code, w.Body)
	}
	return w.Body.Bytes()
}
func (d *reviewDesk) ask() map[string]any {
	return map[string]any{"request_id": "check-again", "thread_id": d.item.ThreadID, "revision": 1, "result_id": d.item.ReplyID, "failed": []int{3, 1}, "instruction": "保持简洁"}
}
func (d *reviewDesk) hasResult(want domain.MessageID) {
	d.Helper()
	w := webCall(d.T, d.h, "GET", d.path(), nil, viaDomain)
	var got struct {
		Review struct {
			Result domain.MessageID `json:"result_id"`
			Thread domain.ThreadID  `json:"thread_id"`
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Review.Result != want || want != "" && got.Review.Thread != d.item.ThreadID {
		d.Fatalf("expected review of %s: %s", want, w.Body)
	}
}

func TestMissionReviewReturnsOnlySelectedCriteria(t *testing.T) {
	d := reviewableMission(t)
	d.hasResult(d.item.ReplyID)
	check := map[string]any{"revision": 1, "checked": []int{0}, "result_id": d.item.ReplyID}
	d.post("workspace", check, 200)
	d.hasResult(d.item.ReplyID)
	q := d.ask()
	var receipt struct {
		Item struct {
			ID          string
			Failed      []int
			ResultID    domain.MessageID `json:"result_id"`
			Instruction string
		}
	}
	if err := json.Unmarshal(d.post("instruct", q, 200), &receipt); err != nil || receipt.Item.ID == "" || receipt.Item.ResultID != d.item.ReplyID || !slices.Equal(receipt.Item.Failed, []int{1, 3}) {
		t.Fatalf("missing repair receipt: %+v %v", receipt, err)
	}
	next := d.mac.dispatched(2)
	if next.ThreadID != d.item.ThreadID || !strings.Contains(next.UserPrompt, receipt.Item.Instruction) || !strings.Contains(next.UserPrompt, "2. 说明升级流程\n4. 写明轮换规则") || !strings.Contains(next.UserPrompt, "保持简洁") || strings.Contains(next.UserPrompt, "列出联系人") || strings.Contains(next.UserPrompt, "补充交接时间") {
		t.Fatalf("wrong repair instruction: %s %s", next.ThreadID, next.UserPrompt)
	}
	d.hasResult("")
	d.post("workspace", check, 409)
	d.post("instruct", q, 200)
	d.mac.answers(next, "升级流程和轮换规则已改")
	settled(t, d.h, next.ThreadID)
	items, err := d.h.store.ListMissionMailbox(t.Context(), d.mid)
	if err != nil || len(items) != 2 || items[1].ID != receipt.Item.ID || items[1].Status != "done" || items[1].ReplyID == "" {
		t.Fatalf("wrong history: %+v %v", items, err)
	}
	d.hasResult(items[1].ReplyID)
	d.h = rebootHub(t, d.h, d.mac)
	d.hasResult(items[1].ReplyID)
	if got := string(d.post("instruct", q, 200)); !strings.Contains(got, receipt.Item.ID) {
		t.Fatal(got)
	}
	q["request_id"] = "other-tab"
	d.post("instruct", q, 409)
	d.post("workspace", check, 409)
	w, err := d.h.store.MissionWorkspace(t.Context(), d.mid, 1)
	if err != nil || !slices.Equal(w.Checked, []int{0}) {
		t.Fatalf("lost checks: %+v %v", w, err)
	}
	d.mac.noMore(2)
}

func TestMissionReviewRejectsInvalidSelections(t *testing.T) {
	d := reviewableMission(t)
	d.post("workspace", map[string]any{"revision": 1, "checked": []int{0}}, 200)
	for _, bad := range []map[string]any{
		{"failed": []int{}}, {"failed": []int{1, 1}}, {"failed": []int{-1}}, {"failed": []int{4}},
		{"failed": []int{1, 0}}, {"revision": 2}, {"revision": 0}, {"result_id": ""}, {"thread_id": ""}, {"request_id": ""},
		{"goal": "新目标"}, {"node": "other"}, {"resume": true}, {"failed": []any{nil}},
	} {
		q := d.ask()
		maps.Copy(q, bad)
		w := webCall(t, d.h, "POST", d.path()+"/instruct", q, viaDomain)
		if w.Code != 400 && w.Code != 409 {
			t.Fatalf("accepted %v: %d %s", bad, w.Code, w.Body)
		}
	}
	d.post("revise", map[string]any{"goal": "另写一份值班说明", "milestones": []string{"甲", "乙", "丙", "丁"}}, 200)
	d.hasResult("")
	page := webCall(t, d.h, "GET", d.path(), nil, viaDomain)
	var detail struct {
		Latest  string `json:"latest_result"`
		Mailbox []store.MissionMailboxItem
	}
	if err := json.Unmarshal(page.Body.Bytes(), &detail); err != nil || detail.Latest != "" || len(detail.Mailbox) != 1 || detail.Mailbox[0].Result != "已整理值班说明" {
		t.Fatalf("old result must appear only in history: %s", page.Body)
	}
	q := d.ask()
	d.post("instruct", q, 409)
	q["revision"] = 2
	d.post("instruct", q, 409)
	d.mac.noMore(1)
}

func TestMissionReviewCheckedProgress(t *testing.T) {
	d := reviewableMission(t)
	d.post("workspace", map[string]any{"revision": 1, "checked": []int{2, 0}}, 200)
	m, _, err := d.h.store.GetMission(t.Context(), d.mid)
	if err != nil {
		t.Fatal(err)
	}
	got := askWhetherDone(t.Context(), d.h, m, ProgressItem{Thread: d.item.ThreadID}, &d.item, "有结果")
	raw, _ := json.Marshal(got)
	var line struct{ Checked []int }
	if err := json.Unmarshal(raw, &line); err != nil || got.ResultID != d.item.ReplyID || !slices.Equal(line.Checked, []int{0, 2}) {
		t.Fatalf("where to go on: %s", raw)
	}
}

func TestMissionReviewConcurrentReturns(t *testing.T) {
	d := reviewableMission(t)
	request := d.ask()
	request["instruction"] = ""
	replies := make(chan int, 2)
	for _, name := range []string{"phone", "desktop"} {
		q := maps.Clone(request)
		q["request_id"] = name
		go func() {
			w := webCall(t, d.h, "POST", d.path()+"/instruct", q, viaDomain)
			replies <- w.Code
		}()
	}
	codes := []int{<-replies, <-replies}
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409}) {
		t.Fatalf("concurrent results: %v", codes)
	}
	next := d.mac.dispatched(2)
	if next.ThreadID != d.item.ThreadID || !strings.Contains(next.UserPrompt, "只返修以下未通过的验收条件") {
		t.Fatal(next.UserPrompt)
	}
	d.mac.answers(next, "改好了")
	settled(t, d.h, next.ThreadID)
	items, err := d.h.store.ListMissionMailbox(t.Context(), d.mid)
	if err != nil || len(items) != 2 {
		t.Fatalf("%+v %v", items, err)
	}
	q := d.ask()
	q["request_id"] = items[1].RequestID
	d.post("instruct", q, 409) // same key, different note
	d.post("workspace", map[string]any{"action": "complete", "revision": 1, "checked": []int{0, 1, 2, 3}, "result_id": items[1].ReplyID}, 200)
	d.hasResult("")
	q["request_id"] = "after-completion"
	q["result_id"] = items[1].ReplyID
	d.post("instruct", q, 409)
	d.mac.noMore(2)
}

func TestMissionReviewRequiresAnOwnerAndAFinishedResult(t *testing.T) {
	d := reviewableMission(t)
	if w := webCall(t, d.h, "POST", d.path()+"/instruct", d.ask(), func(r *http.Request) { r.Header.Del("X-Alex-Web"); r.Header.Del("Origin") }); w.Code != 403 {
		t.Fatalf("repair outside the owner's page: %d %s", w.Code, w.Body)
	}
	c, err := d.h.store.Control(t.Context(), d.mid)
	if err != nil {
		t.Fatal(err)
	}
	c.Phase, c.Revision, c.Thread = "checking", 1, d.item.ThreadID
	c, err = d.h.store.ChangeControl(t.Context(), d.mid, store.ControlChange{Now: d.h.now(), State: c})
	if err != nil {
		t.Fatal(err)
	}
	d.hasResult("")
	d.post("instruct", d.ask(), 409)
	if now, err := d.h.store.Control(t.Context(), d.mid); err != nil || now.Generation != c.Generation || now.Phase != "checking" {
		t.Fatalf("displaced check: %+v %v", now, err)
	}
	c.Phase = "review"
	if _, err = d.h.store.ChangeControl(t.Context(), d.mid, store.ControlChange{Now: d.h.now(), State: c}); err != nil {
		t.Fatal(err)
	}
	if err = d.h.store.UpdateMissionStatus(t.Context(), d.mid, MissionPausedStatus); err != nil {
		t.Fatal(err)
	}
	d.post("instruct", d.ask(), 409)
	d.hasResult("")
	if err = d.h.store.UpdateMissionStatus(t.Context(), d.mid, domain.MissionActive); err != nil {
		t.Fatal(err)
	}
	if _, err = d.h.store.Writer().ExecContext(t.Context(), "UPDATE messages SET recalled=1 WHERE id=?", d.item.ReplyID); err != nil {
		t.Fatal(err)
	}
	d.hasResult("")
	d.post("instruct", d.ask(), 409)
	d.mac.noMore(1)
}

func TestMissionReviewRechecksBeforeDelayedDispatch(t *testing.T) {
	for _, how := range []string{"目标更新", "已勾选"} {
		t.Run(how, func(t *testing.T) {
			d := reviewableMission(t)
			item := store.MissionMailboxItem{RequestID: "queued", OwnerEntry: "web", AuthorID: "owner", ThreadID: d.item.ThreadID}
			raw, _ := json.Marshal(d.ask())
			if err := json.Unmarshal(raw, &item); err != nil {
				t.Fatal(err)
			}
			// The previous turn's goOn can be about to claim another item
			// even after AtRest. Keep the FIFO closed until the owner has
			// changed the target, then let either caller claim it.
			func() {
				d.h.missionMu.Lock()
				defer d.h.missionMu.Unlock()
				ctx := t.Context()
				c, err := d.h.store.Control(ctx, d.mid)
				if err != nil {
					t.Fatal(err)
				}
				c.Phase, c.Revision, c.Thread = "queued", 1, d.item.ThreadID
				if _, err := d.h.store.ChangeControl(ctx, d.mid, store.ControlChange{Now: d.h.now(), State: c, Enqueue: &item}); err != nil {
					t.Fatal(err)
				}
				if how == "目标更新" {
					_, _, err = d.h.store.ReviseMission(ctx, d.mid, "新目标，旧版不再返修", nil, nil, "owner", "")
				} else {
					err = d.h.store.ChangeMission(ctx, d.mid, store.MissionChange{Revision: 1, Checked: &[]int{1}})
				}
				if err != nil {
					t.Fatal(err)
				}
			}()
			if _, res, err := d.h.DispatchNextMissionItem(t.Context(), d.mid); res != nil || err != nil && !errors.Is(err, store.ErrStaleControl) {
				t.Fatalf("unexpected dispatch of a stale repair: %+v %v", res, err)
			}
			items, err := d.h.store.ListMissionMailbox(t.Context(), d.mid)
			if err != nil || len(items) != 2 || items[1].Status != "cancelled" || items[1].Error == "" {
				t.Fatalf("no explanation: %+v %v", items, err)
			}
			d.mac.noMore(1)
		})
	}
}

func TestMissionReviewConcurrentChecks(t *testing.T) {
	d := reviewableMission(t)
	responses := make(chan int, 2)
	for _, i := range []int{0, 1} {
		go func() {
			w := webCall(t, d.h, "POST", d.path()+"/workspace", map[string]any{"result_id": d.item.ReplyID, "revision": 1, "expected_checked": []int{}, "checked": []int{i}}, viaDomain)
			responses <- w.Code
		}()
	}
	got := []int{<-responses, <-responses}
	slices.Sort(got)
	if !slices.Equal(got, []int{200, 409}) {
		t.Fatalf("a newer check was overwritten: %v", got)
	}
	w, err := d.h.store.MissionWorkspace(t.Context(), d.mid, 1)
	if err != nil || len(w.Checked) != 1 {
		t.Fatalf("%+v %v", w, err)
	}
	d.post("workspace", map[string]any{"revision": 1, "expected_checked": []int{}, "action": "complete", "checked": []int{0, 1, 2, 3}}, 409)
	d.post("workspace", map[string]any{"revision": 1, "expected_checked": w.Checked, "checked": []int{1, 0}}, 200)
	d.post("workspace", map[string]any{"revision": 1, "expected_checked": []int{0, 1}, "checked": []int{1, 0, 2}}, 200)
}

func TestMissionReviewRetryOnlyBeforeDispatch(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(map[bool]string{true: "unknown", false: "not sent"}[unknown], func(t *testing.T) {
			d := reviewableMission(t)
			calls := 0
			d.h.missionDispatchFn = func(context.Context, SendRequest) (SendResult, error) {
				calls++
				if unknown {
					return SendResult{}, errMissionSendUncertain
				}
				return SendResult{}, ErrNoCapable
			}
			q := d.ask()
			d.post("instruct", q, 200)
			d.post("instruct", q, 200)
			if calls != 1 {
				t.Fatalf("same request dispatched %d times", calls)
			}
			d.h.missionDispatchFn = nil
			q["request_id"] = "retry"
			d.post("instruct", q, 409)
			q["retry_of"] = "check-again"
			if unknown {
				d.hasResult("")
				d.post("instruct", q, 409)
				d.mac.noMore(1)
				return
			}
			d.hasResult(d.item.ReplyID)
			d.post("instruct", q, 200)
			d.post("instruct", q, 200)
			next := d.mac.dispatched(2)
			if !strings.Contains(next.UserPrompt, "保持简洁") {
				t.Fatal(next.UserPrompt)
			}
			d.mac.answers(next, "返修完成")
			settled(t, d.h, next.ThreadID)
			d.mac.noMore(2)
		})
	}
}

// A device flag is authoritative even when the source fits the preview
// budget. Keep the flags per message, including older inbox rows.
func TestMissionReplyCompletenessFollowsOriginal(t *testing.T) {
	d := reviewableMission(t)
	ctx := t.Context()
	for _, tc := range []struct {
		truncated, unfinished, hidden bool
	}{
		{true, false, false}, {false, true, false}, {false, false, false}, {false, false, true},
	} {
		if _, err := d.h.store.Writer().ExecContext(ctx, "UPDATE messages SET truncated=?,unfinished=?,recalled=? WHERE id=?", tc.truncated, tc.unfinished, tc.hidden, d.item.ReplyID); err != nil {
			t.Fatal(err)
		}
		want := tc.truncated || tc.unfinished
		page := webCall(t, d.h, "GET", d.path(), nil, viaDomain)
		var detail struct {
			Latest  string `json:"latest_result"`
			Mailbox []store.MissionMailboxItem
		}
		if page.Code != 200 || json.Unmarshal(page.Body.Bytes(), &detail) != nil || len(detail.Mailbox) != 1 {
			t.Fatalf("missing receipt %d", page.Code)
		}
		line := detail.Mailbox[0]
		if line.ResultIncomplete != want || (line.Result == "") != tc.hidden || line.Result != detail.Latest {
			t.Fatalf("wrong preview flags %+v: incomplete=%v empty=%v", tc, line.ResultIncomplete, line.Result == "")
		}
		msg, err := d.h.store.Words(ctx, []domain.MessageID{d.item.ReplyID}, 0)
		if err != nil || msg[d.item.ReplyID].Unfinished != tc.unfinished || msg[d.item.ReplyID].Truncated != tc.truncated {
			t.Fatalf("timeline lost the receipt: %v", err)
		}
		other := d.item
		other.ThreadID = "another"
		if text, partial := d.h.store.MissionReplyPreview(ctx, other); text != "" || partial {
			t.Fatal("another thread inherited the receipt")
		}
	}
}
