package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func homeRows(t *testing.T, h *Hub) map[string]deskMatter {
	t.Helper()
	w := webCall(t, h, http.MethodGet, "/api/v1/progress", nil, viaLocal)
	var p Progress
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Home == nil {
		t.Fatalf("read home: %d %s", w.Code, w.Body)
	}
	out := map[string]deskMatter{}
	for i, it := range p.Home {
		if out[it.ID].ID != "" || i > 0 && it.Since.After(p.Home[i-1].Since) {
			t.Fatalf("duplicate or out of order: %+v", p.Home)
		}
		out[it.ID] = it
	}
	return out
}

func TestDeskOpenWithoutExecutor(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	old := time.Now().AddDate(-1, 0, 0).UTC()
	message := func(id domain.ThreadID, kind string) domain.MessageID {
		th := mustThread(t, h, id) //nolint:contextcheck // it reads with the context of the test
		msg, err := h.store.AppendMessage(ctx, domain.Message{ThreadID: id, ChatID: th.ChatID, SenderType: kind, SenderID: "web", Content: "已完成", CreatedAt: old})
		if err != nil {
			t.Fatal(err)
		}
		return msg.ID
	}
	for _, tc := range []struct {
		status string
		reply  bool
		want   string
	}{
		{"completed", true, "replied"}, {"completed", false, resultFailed}, {"interrupted", true, resultFailed}, {"failed", false, resultFailed}, {"outcome_unknown", false, resultFailed}, {"running", false, resultDoing}, {"waiting_approval", false, resultOwner},
	} {
		id := newConversation(t, h, "同名", tc.status)
		input := message(id, "user")
		if tc.reply {
			message(id, "assistant")
		}
		if _, err := h.store.Writer().ExecContext(ctx, "UPDATE threads SET updated_at=? WHERE id=?", old.Format(time.RFC3339Nano), id); err != nil {
			t.Fatal(err)
		}
		got := homeRows(t, h)[string(id)]
		if got.State != tc.want {
			t.Errorf("%s reply=%t: %+v", tc.status, tc.reply, got)
		}
		if tc.want != "replied" {
			continue
		}
		change := map[string]any{"settle": "shelve", "input": input}
		path := "/api/v1/threads/" + string(id)
		if w := webCall(t, h, "PATCH", path, change, notThePage); w.Code != 403 {
			t.Fatalf("not owner: %d", w.Code)
		}
		if w := webCall(t, h, "PATCH", path, change, viaLocal); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if got := homeRows(t, h)[string(id)]; got.ID != "" {
			t.Errorf("settled: %+v", got)
		}
		message(id, "user")
		if w := webCall(t, h, "PATCH", path, change, viaLocal); w.Code != 409 {
			t.Fatalf("stale tab: %d", w.Code)
		}
		if got := homeRows(t, h)[string(id)]; got.State != resultFailed {
			t.Errorf("new request: %+v", got)
		}
	}
}

// What broke off and was put aside is in one list, with or without a desk. What
// he calls done, what still asks him and what he goes on with are not.
func TestShelvedConversations(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	say := func(id domain.ThreadID, kind string) domain.MessageID {
		t.Helper()
		th := mustThread(t, h, id) //nolint:contextcheck // it reads with the context of the test
		msg, err := h.store.AppendMessage(ctx, domain.Message{ThreadID: id, ChatID: th.ChatID, SenderType: kind, SenderID: "web", Content: "整理手册"})
		if err != nil {
			t.Fatal(err)
		}
		return msg.ID
	}
	settle := func(id domain.ThreadID, how string) {
		t.Helper()
		if w := webCall(t, h, "PATCH", "/api/v1/threads/"+string(id), map[string]any{"settle": how, "input": say(id, "user")}, viaLocal); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	broke, done, open, answered := newConversation(t, h, "放下的", "failed"), newConversation(t, h, "算做完的", "failed"), newConversation(t, h, "没表态的", "interrupted"), newConversation(t, h, "答过的", "completed")
	settle(broke, "shelve")
	settle(done, "complete")
	say(open, "user")
	say(answered, "user")
	say(answered, "assistant")
	shelved := func() []domain.ThreadID {
		t.Helper()
		var p Progress
		w := webCall(t, h, http.MethodGet, "/api/v1/progress", nil, viaLocal)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		ids := []domain.ThreadID{}
		for _, it := range p.Shelved {
			if it.Title == "" || it.Detail == "" {
				t.Errorf("says nothing: %+v", it)
			}
			ids = append(ids, it.Thread)
		}
		slices.Sort(ids)
		return ids
	}
	both := []domain.ThreadID{broke, open}
	slices.Sort(both)
	if got := shelved(); !slices.Equal(got, both) {
		t.Errorf("without a desk: %v", got)
	}
	if err := writeDesk(ctx, h, frontDesk{On: true}); err != nil {
		t.Fatal(err)
	}
	if got := shelved(); !slices.Equal(got, []domain.ThreadID{broke}) {
		t.Errorf("the desk still asks about the other: %v", got)
	}
	say(broke, "user")
	if got := shelved(); len(got) != 0 {
		t.Errorf("he went on with it: %v", got)
	}
}

func TestDeskOpenWakeAndOldArchives(t *testing.T) {
	h, dep, mid, _ := controlPair(t)
	ctx := t.Context()
	if _, err := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Instruction: "接着核对"}); err != nil {
		t.Fatal(err)
	}
	if got := homeRows(t, h)[string(mid)]; got.State != "waiting" {
		t.Fatalf("wake: %+v", got)
	}
	id := newConversation(t, h, "之前的对话", "completed")
	th := mustThread(t, h, id)
	m, _, err := h.store.CreateLinkedMission(ctx, domain.Mission{AgentID: th.AgentID, Title: "旧事项"}, "旧事项", nil, nil, "owner", "", id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.Writer().ExecContext(ctx, `UPDATE threads SET archived_at='2025-01-01T00:00:00Z' WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if got := homeRows(t, h)[string(m.ID)]; got.ID != "" {
		t.Errorf("archived: %+v", got)
	}
	got, _, err := h.store.GetMission(ctx, m.ID)
	if err != nil || got.Status != domain.MissionArchived {
		t.Fatalf("%s %v", got.Status, err)
	}
	var stored string
	if err := h.store.Reader().QueryRowContext(ctx, `SELECT status FROM missions WHERE id=?`, m.ID).Scan(&stored); err != nil || stored != "active" {
		t.Fatalf("rewrote history: %s %v", stored, err)
	}
	if err := h.store.ChangeMission(ctx, m.ID, store.MissionChange{Revision: 1, Action: "restore"}); err != nil {
		t.Fatal(err)
	}
	if got := homeRows(t, h)[string(m.ID)]; got.ID == "" {
		t.Fatal("restore did not bring back goal")
	}
}

func TestDeskOpenChecksAllThreadsAndWakeBeforeSettling(t *testing.T) {
	h, dep, mid, _ := controlPair(t)
	ctx := t.Context()
	a, b := newConversation(t, h, "甲", "completed"), newConversation(t, h, "乙", "completed")
	for _, tid := range []domain.ThreadID{a, b} {
		if ok, err := h.store.LinkMissionThread(ctx, dep, tid); err != nil || !ok {
			t.Fatalf("link %s: %v", tid, err)
		}
	}
	add := func(tid domain.ThreadID) domain.MessageID {
		th := mustThread(t, h, tid) //nolint:contextcheck // it reads with the context of the test
		m, err := h.store.AppendMessage(ctx, domain.Message{ThreadID: tid, ChatID: th.ChatID, SenderType: "user", SenderID: "web", Content: "再查一次"})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	first := add(a)
	if got := homeRows(t, h)[string(dep)]; got.Input != first || got.State != resultFailed {
		t.Fatalf("missing reply: %+v", got)
	}
	second := add(b)
	change := store.MissionChange{Revision: 1, Action: "shelve", ExpectedInput: &first}
	if err := h.store.ChangeMission(ctx, dep, change); err != store.ErrStaleControl {
		t.Fatalf("closed a new request: %v", err)
	}
	if got := homeRows(t, h)[string(dep)]; got.Input != second {
		t.Fatalf("latest input: %+v", got)
	}
	if _, err := h.registerWait(ctx, mid, waitRequest{Kind: "mission", Mission: dep, Instruction: "核对余额"}); err != nil {
		t.Fatal(err)
	}
	empty := domain.MessageID("")
	change.ExpectedInput = &empty
	if err := h.store.ChangeMission(ctx, mid, change); err != store.ErrStaleControl {
		t.Fatalf("closed a new wake: %v", err)
	}
	control, err := h.store.Control(ctx, mid)
	if err != nil || control.WaitID == "" {
		t.Fatal("lost wake", err)
	}
	change.ExpectedWait = control.WaitID
	if err := h.store.ChangeMission(ctx, mid, change); err != nil {
		t.Fatal(err)
	}
	if tr, err := h.store.GetTrigger(ctx, control.WaitID); err != nil || tr.Enabled {
		t.Fatalf("wake still enabled: %v %v", tr.Enabled, err)
	}
	if got := homeRows(t, h)[string(mid)]; got.ID != "" {
		t.Fatalf("still open: %+v", got)
	}
}

func TestDeskOpenEarlierReleaseCannotSettleNewWords(t *testing.T) {
	now := time.Now()
	d := deskRecords{threads: map[domain.ThreadID]store.DeskThread{"t": {ID: "t", Input: "new", Asked: now, Answered: true}}}
	past := now.Add(-time.Minute)
	r := store.Result{At: past, Changed: now.Add(time.Hour), Products: []store.Product{{Thread: "t", At: past, Known: true, State: releaseLive, Kind: "code"}}}
	if d.currentResult(r, "t") {
		t.Fatal("later receipt was applied to new request")
	}
	it, _ := d.outcome(ProgressItem{Thread: "t", Phase: "replied", Live: liveNow, LiveAt: &past}, "replied")
	if deskOutcome(it) == delivered {
		t.Fatal("old wake closed the new request")
	}
	row := deskMatter{ID: "old", Result: "old", Mission: "goal"}
	d.actions(&row, &Progress{openGoals: map[domain.MissionID]int{"goal": 1}})
	if row.Revision != 0 {
		t.Fatal("previous result can close the current goal")
	}
}

func TestDeskReleaseBeforeWake(t *testing.T) {
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	commit := strings.Repeat("b", 40)
	writeBoard(t, h, "site", "", map[string]any{"commit": commit, "title": "更新图标", "state": "queued"})
	res := chat(t, h, "上线后核对", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "release", "commit": commit, "then": "核对图标"})
	mac.answers(cmd, "已登记")
	mid := mustThread(t, h, res.ThreadID).MissionID
	check := func(state, detail string) {
		t.Helper()
		rows := homeRows(t, h)
		got := rows[string(mid)]
		if len(rows) != 1 || got.State != state || got.Revision == 0 || detail != "" && got.Detail != detail {
			t.Fatalf("want %s %q: %+v", state, detail, rows)
		}
	}
	// The very same commit is failing on a different board.
	writeBoard(t, h, "another", "", map[string]any{"commit": commit, "title": "另一个项目", "state": "failed", "reason": "不相干的原因"})
	check("waiting", "")
	for state, want := range map[string]string{"failed": "没过检查：用例失败", "held": "发布扣住了：用例失败"} {
		writeBoard(t, h, "site", "", map[string]any{"commit": commit, "title": "更新图标", "state": state, "reason": "用例失败\n更多诊断"})
		check(resultFailed, want)
	}
	writeBoard(t, h, "site", "", map[string]any{"commit": commit, "title": "更新图标", "state": "checking"})
	check("waiting", "")
	mac.noMore(1)
}

// Whatever is on the desk can be closed there, also once it is live.
func TestDeskDeliveredGoalCanBeClosed(t *testing.T) {
	d := deskRecords{latest: map[domain.MissionID]store.DeskThread{"goal": {Input: "asked"}}}
	row := deskMatter{ID: "goal", Mission: "goal", State: delivered, Released: true}
	d.actions(&row, &Progress{openGoals: map[domain.MissionID]int{"goal": 2}})
	if row.Revision != 2 || row.Input != "asked" {
		t.Fatalf("no way to close it: %+v", row)
	}
}

func TestDeskClosesWhatOthersAsked(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	for i, by := range []string{"trigger", "hub-control"} {
		tid := chat(t, h, "核对目录", nil).ThreadID
		cmd := mac.dispatched(i + 1)
		mac.works(cmd, "work")
		mac.answers(cmd, "目录没变。")
		kind := map[string]string{"trigger": "user", "hub-control": "system"}[by]
		for _, q := range []string{
			`UPDATE threads SET begun_by='schedule' WHERE id=?`,
			`DELETE FROM system_state WHERE key IN (SELECT 'owner-word:'||id FROM messages WHERE thread_id=?)`,
			`UPDATE messages SET sender_id='` + by + `',sender_type='` + kind + `' WHERE sender_type='user' AND thread_id=?`,
		} {
			if _, err := h.store.Writer().ExecContext(t.Context(), q, tid); err != nil {
				t.Fatal(err)
			}
		}
		row := homeRows(t, h)[string(tid)]
		if row.State != "replied" || row.Input == "" {
			t.Fatalf("%s: no way to close it: %+v", by, row)
		}
		w := webCall(t, h, http.MethodPatch, "/api/v1/threads/"+string(tid), map[string]any{"settle": "complete", "input": row.Input}, viaLocal)
		if w.Code != http.StatusOK || homeRows(t, h)[string(tid)].ID != "" {
			t.Fatalf("%s: %d %s", by, w.Code, w.Body)
		}
	}
}
