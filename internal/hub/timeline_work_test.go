package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// altered answers with the files that the turn left different.
func (d *stopDevice) altered(cmd protocol.DispatchCommandParams, text string, files ...protocol.TurnFile) {
	d.t.Helper()
	d.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": text}))
	d.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{"files": files}))
}

// behind is what a row says about the turn behind it, as the page gets it.
func behind(t *testing.T, h *Hub, r *timelineRow) string {
	t.Helper()
	files, _ := json.Marshal(r.Files)
	v := wholeOf(t, h, r.ID)
	ran, _ := json.Marshal(v.Ran)
	used, _ := json.Marshal(v.Usage)
	return strings.Join([]string{string(files), string(ran), string(used)}, "\n")
}

func TestTimelineTellsWhatATurnTookAndChanged(t *testing.T) {
	h, mac := ownerDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc", "model": "sonnet", "effort": "high"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	tid := another(t, h, "整理手册", nil).ThreadID
	first := mac.dispatched(1)
	time.Sleep(30 * time.Millisecond)
	mac.spent(first, map[string]any{"model": "claude-sonnet", "input_tokens": 40, "cached_tokens": 900, "cache_write": 60, "output_tokens": 50, "cost_usd": 1})
	mac.altered(first, "分成三章", protocol.TurnFile{Path: "docs/手册.md", Added: 12, Removed: 3}, protocol.TurnFile{Path: "图.png"})
	wantTimeline(t, h, "网页：整理手册 [done]", "答：分成三章 ← 整理手册")

	// Another executor of the same goes on with it, and reports twice, each
	// time all that it has used by then.
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "再短一点", "thread_id": string(tid), "harness": "agy", "model": "gemini", "effort": "low"}, viaDomain)
	second := mac.dispatched(2)
	mac.spent(second, map[string]any{"input_tokens": 100, "cached_tokens": 80, "output_tokens": 5})
	mac.spent(second, map[string]any{"input_tokens": 200, "cached_tokens": 100, "output_tokens": 7})
	mac.answers(second, "短了一半")
	rows := wantTimeline(t, h, "网页：整理手册 [done]", "答：分成三章 ← 整理手册", "域名：再短一点 [done]", "答：短了一半 ← 再短一点")

	for r, want := range map[*timelineRow]string{
		rows[1]: `[{"path":"docs/手册.md","added":12,"removed":3},{"path":"图.png"}]
{"harness":"cc","model":"sonnet","effort":"high","tier":"日常主力","node":"mac"}
{"input_tokens":1000,"cached_input_tokens":900,"output_tokens":50}`,
		rows[3]: `null
{"harness":"agy","model":"gemini","effort":"low","node":"mac"}
{"input_tokens":300,"cached_input_tokens":100,"output_tokens":7}`,
	} {
		if got := behind(t, h, r); got != want {
			t.Errorf("%q says\n%s\n\nnot\n%s", r.Text, got, want)
		}
		if r.Took <= 0 || r.Took > 60_000 {
			t.Errorf("%q took %d ms", r.Text, r.Took)
		}
	}
	if rows[1].Took < 30 {
		t.Errorf("the first took %d ms", rows[1].Took)
	}
	if rows[0].Took != 0 || rows[0].Files != nil {
		t.Errorf("what he said took %d ms and changed %v", rows[0].Took, rows[0].Files)
	}

	// Nobody knows when a turn ended that was lost.
	if _, err := h.store.Writer().ExecContext(t.Context(), `UPDATE instructions SET delivery='needs_review'`); err != nil {
		t.Fatal(err)
	}
	if r := timelineOf(t, h, "").Rows[1]; r.Took != 0 {
		t.Errorf("a lost turn took %d ms", r.Took)
	}
	// Nobody noted any of it for a turn of an older version.
	for _, q := range []string{`UPDATE instructions SET delivery='done'`, `UPDATE instructions SET files='',item=json_remove(item,'$.started_at')`, `UPDATE usage_events SET command_id=''`, `UPDATE sessions SET model='',effort='',tier=''`} {
		if _, err := h.store.Writer().ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	old := timelineOf(t, h, "").Rows[1]
	if got := behind(t, h, old); got != "null\n"+`{"harness":"cc","node":"mac"}`+"\nnull" || old.Took != 0 {
		t.Errorf("an old turn says\n%s\nand took %d ms", got, old.Took)
	}
}

// Whoever had it last is the one it ran with. What all of them changed is there.
func TestTimelineTellsWhatSeveralExecutorsDidForOneSentence(t *testing.T) {
	h, mac := ownerDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "agy"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	another(t, h, "统计慢查询", nil)
	first := mac.dispatched(1)
	time.Sleep(30 * time.Millisecond)
	mac.spent(first, map[string]any{"input_tokens": 7, "output_tokens": 7, "cost_usd": 1})
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429",
		"files": []protocol.TurnFile{{Path: "a.sql", Added: 3}, {Path: "b.sql", Added: 1, Removed: 1}}}))
	second := mac.dispatched(2)
	mac.spent(second, map[string]any{"model": "gemini", "input_tokens": 20, "output_tokens": 2})
	if rows := timelineOf(t, h, "").Rows; len(rows) > 1 && rows[1].Took != 0 {
		t.Errorf("it still goes on, and took %d ms", rows[1].Took)
	}
	mac.altered(second, "慢查询有三条", protocol.TurnFile{Path: "a.sql", Added: 1, Removed: 2}, protocol.TurnFile{Path: "c.sql", Added: 5})
	rows := wantTimeline(t, h, "网页：统计慢查询 [done]", "答：慢查询有三条 ← 统计慢查询")
	want := `[{"path":"a.sql","added":4,"removed":2},{"path":"b.sql","added":1,"removed":1},{"path":"c.sql","added":5}]
{"harness":"agy","model":"gemini","tier":"日常主力","node":"mac"}
{"input_tokens":20,"cached_input_tokens":0,"output_tokens":2}`
	if got := behind(t, h, rows[1]); got != want || rows[1].Took < 30 { // all of them together
		t.Errorf("took %d ms and says\n%s\n\nnot\n%s", rows[1].Took, got, want)
	}
}

// Work that broke off has changed files too.
func TestTimelineTellsWhatAFailedTurnChanged(t *testing.T) {
	h, mac := ownerDesk(t)
	sayOnWeb(viaDomain)(t, h, "", "拆开账单")
	cmd := mac.dispatched(1)
	time.Sleep(30 * time.Millisecond)
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "exit 1", "files": []protocol.TurnFile{{Path: "账单.go", Added: 2}}}))
	var rows []*timelineRow
	waitForCondition(t, 5*time.Second, func() bool { rows = timelineOf(t, h, "").Rows; return len(rows) == 2 && rows[1].Kind == "failed" }, "the failure")
	if got := fmt.Sprint(rows[1].Files); got != "[{账单.go 2 0}]" || rows[1].Took < 30 {
		t.Errorf("changed %s in %d ms", got, rows[1].Took)
	}
}

// What is said in a goal takes from the device's start on it, as anywhere else, and not
// from when it got in line.
func TestTimelineDoesNotCountTheWaitOfAGoal(t *testing.T) {
	h, mac := ownerDesk(t)
	if err := setDeviceTurns(t.Context(), h, mac.id, 1); err != nil {
		t.Fatal(err)
	}
	chat(t, h, "占着", withCC(nil))
	busy := mac.dispatched(1)
	began := time.Now()
	if code, body := tellGoal(t, h, newGoal(t, h, "登录页上线", viaDomain), map[string]any{"instruction": "先写页面", "harness": "cc"}, viaDomain); code != 200 {
		t.Fatal(code, body)
	}
	mac.noMore(1)
	time.Sleep(500 * time.Millisecond)
	waited := time.Since(began).Milliseconds()
	mac.answers(busy, "好了。")
	mac.answers(mac.dispatched(2), "写好了。")
	var last *timelineRow
	waitForCondition(t, 5*time.Second, func() bool {
		rows := timelineOf(t, h, "").Rows
		last = rows[len(rows)-1]
		return last.Text == "写好了。"
	}, "the answer")
	if last.Took <= 0 || last.Took >= waited {
		t.Errorf("took %d ms after waiting %d ms", last.Took, waited)
	}
}
