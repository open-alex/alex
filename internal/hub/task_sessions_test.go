package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func TestMissionTaskSessions(t *testing.T) {
	h := newTestHub(t)
	letHimIn(t, h)
	ctx := t.Context()
	mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) {
		d.dirs, d.runs = []string{"/work"}, []domain.HarnessKind{domain.HarnessCC}
	})
	m, _, err := h.store.CreateMission(ctx, domain.Mission{Title: "版本核验", AgentID: "a"}, "检查版本", nil, nil, "owner")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/missions/" + string(m.ID)
	start := map[string]any{"revision": 1, "node": "mac", "cwd": "/work", "steps": 2, "harness": "cc", "request_id": "task-session"}
	if w := webCall(t, h, http.MethodPost, path+"/advance", start, viaCommand); w.Code != http.StatusAccepted {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	type detail struct {
		Sessions map[domain.TaskID]taskSession `json:"task_sessions"`
		Tasks    []domain.Task                 `json:"tasks"`
		Mailbox  []store.MissionMailboxItem    `json:"mailbox"`
		Latest   string                        `json:"latest_result"`
	}
	get := func(as func(*http.Request)) detail {
		t.Helper()
		w := webCall(t, h, http.MethodGet, path, nil, as)
		var body detail
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("read: %d", w.Code)
		}
		if strings.Contains(w.Body.String(), "private-executor-id") {
			t.Fatal("native session reference exposed")
		}
		return body
	}
	read := func(as func(*http.Request)) map[domain.TaskID]taskSession { return get(as).Sessions }
	var items []store.MissionMailboxItem
	for i, answer := range []string{
		`{"action":"work","task":"检查版本","check":"显示正确"}`,
		`{"action":"failed","summary":"版本有误","evidence":"检查未通过"}`,
		`{"action":"work","task":"修复版本","check":"显示正确"}`,
		`{"action":"passed","summary":"版本正确","evidence":"检查通过"}`,
		`{"action":"ready","summary":"请核对"}`,
	} {
		turn := mac.dispatched(i + 1)
		mac.works(turn, "private-executor-id")
		if i == 1 {
			it := items[i]
			pending := read(viaLocal)[it.Advance.TaskID]
			if pending.SessionID != turn.SessionID || pending.ReplyID != "" || pending.SourceID == "" {
				t.Fatalf("missing or incorrect in-flight task: %+v", pending)
			}
		}
		mac.answers(turn, answer)
		waitForCondition(t, 4*time.Second, func() bool {
			items, err = h.store.ListMissionMailbox(ctx, m.ID)
			return err == nil && len(items) > i && items[i].Status == "done"
		}, "work settlement")
		h.drainPendingMissions(ctx)
	}
	sessions := read(viaDomain)
	if len(sessions) != 2 {
		t.Fatalf("expected both work sessions, got %d", len(sessions))
	}
	for _, it := range []store.MissionMailboxItem{items[1], items[3]} {
		got := sessions[it.Advance.TaskID]
		if got.SessionID != it.SessionID || got.ThreadID != it.ThreadID || got.ReplyID != it.ReplyID ||
			got.SourceID != it.InputID || got.Harness != domain.HarnessCC || got.NodeID != mac.id {
			t.Fatalf("wrong work receipt: %+v", got)
		}
	}
	if got := read(func(r *http.Request) { r.Header.Del("X-Alex-Web"); r.Header.Del("Origin") }); len(got) != 0 {
		t.Fatal("non-owner received task links")
	}
	first, other := items[1], items[3]
	write := func(query string, args ...any) {
		t.Helper()
		res, err := h.store.Writer().ExecContext(ctx, query, args...)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := res.RowsAffected(); n != 1 || err != nil {
			t.Fatalf("fixture update: %d %v", n, err)
		}
	}
	missing := func(reason string) {
		t.Helper()
		got := read(viaDomain)
		if len(got) != 1 || got[other.Advance.TaskID] != sessions[other.Advance.TaskID] {
			t.Fatalf("%s: mixed task receipts: %+v", reason, got)
		}
	}
	// A same-title legacy report without an advance receipt is independent.
	legacy, err := h.store.CreateTask(ctx, domain.Task{MissionID: m.ID, Title: first.Instruction, ReportSummary: "历史记录"})
	if err != nil {
		t.Fatal(err)
	}
	before := get(viaDomain)
	if len(before.Tasks) != 3 || before.Tasks[0].ReportSummary == "" || before.Mailbox[1].Result == "" {
		t.Fatal("expected report and source preview before withdrawal")
	}
	for _, id := range []domain.MessageID{first.InputID, first.ReplyID} {
		var text string
		if err := h.store.Reader().QueryRowContext(ctx, "SELECT content FROM messages WHERE id=?", id).Scan(&text); err != nil {
			t.Fatal(err)
		}
		write("UPDATE messages SET recalled=1,content='' WHERE id=?", id)
		missing("withdrawn message")
		d := get(viaDomain)
		if len(d.Tasks) != 3 || len(d.Mailbox) != len(before.Mailbox) || d.Tasks[0].Status != domain.TaskFailed ||
			d.Tasks[0].ReportSummary != "" || d.Mailbox[1].Result != "" || d.Mailbox[1].Advance.Summary != "" || d.Mailbox[1].Advance.Evidence != "" {
			t.Fatal("withdrawal must hide the work report and evidence without losing the task")
		}
		if d.Tasks[1].ReportSummary != before.Tasks[1].ReportSummary || d.Tasks[2].ID != legacy.ID || d.Tasks[2].ReportSummary != legacy.ReportSummary ||
			d.Mailbox[3].Result != before.Mailbox[3].Result || d.Mailbox[3].Advance.Evidence != other.Advance.Evidence || d.Latest != before.Latest {
			t.Fatal("withdrawal affected an unrelated work receipt")
		}
		write("UPDATE messages SET recalled=0,content=? WHERE id=?", text, id)
		if get(viaDomain).Tasks[0].ReportSummary != before.Tasks[0].ReportSummary {
			t.Fatal("reading a withdrawn report changed the stored task")
		}
	}
	var raw string
	if err := h.store.Reader().QueryRowContext(ctx, "SELECT item FROM instructions WHERE id=?", first.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	for field, value := range map[string]any{
		"others": true, "advance.phase": "review", "advance.task_id": other.Advance.TaskID,
		"reply_message_id": other.ReplyID, "input_message_id": other.InputID,
		"session_id": "unknown", "mission_id": "different", "node_id": "other",
	} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		write("UPDATE instructions SET item=json_set(item,?,json(?)) WHERE id=?", "$."+field, string(encoded), first.ID)
		missing(field)
		write("UPDATE instructions SET item=? WHERE id=?", raw, first.ID)
	}
	write("UPDATE tasks SET transcript_ref='other' WHERE id=?", first.Advance.TaskID)
	missing("unverified transcript")
	write("UPDATE tasks SET transcript_ref=? WHERE id=?", first.ReplyID, first.Advance.TaskID)

	// Unlike a failed check with an answer above, executor failure can leave
	// no answer at all. The only valid target then is the original input.
	start["request_id"] = "without-reply"
	if w := webCall(t, h, http.MethodPost, path+"/advance", start, viaCommand); w.Code != http.StatusAccepted {
		t.Fatalf("restart: %d %s", w.Code, w.Body)
	}
	mac.answers(mac.dispatched(6), `{"action":"work","task":"再次检查","check":"确认版本"}`)
	waitForCondition(t, 4*time.Second, func() bool {
		items, err = h.store.ListMissionMailbox(ctx, m.ID)
		return err == nil && len(items) == 7
	}, "second plan")
	h.drainPendingMissions(ctx)
	failed := mac.dispatched(7)
	mac.works(failed, "private-executor-id")
	mac.fails(failed, "other", "device failed")
	waitForCondition(t, 4*time.Second, func() bool {
		items, err = h.store.ListMissionMailbox(ctx, m.ID)
		return err == nil && items[6].Status == "failed"
	}, "failed command")
	last := items[6]
	got := read(viaDomain)[last.Advance.TaskID]
	if got.SessionID != failed.SessionID || got.SourceID == "" || got.SourceID != last.InputID || got.ReplyID != "" {
		t.Fatalf("failed task had no verified input: %+v", got)
	}
	write("UPDATE chats SET trust_domain='ext:group' WHERE id=(SELECT chat_id FROM threads WHERE id=?)", failed.ThreadID)
	if len(read(viaDomain)) > 0 {
		t.Fatal("external chat has a task link")
	}
}
