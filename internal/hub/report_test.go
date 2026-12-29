package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// began puts the start of the last turn back, for one that takes longer than a test.
func began(t *testing.T, h *Hub, ago time.Duration) {
	t.Helper()
	if _, err := h.store.Writer().ExecContext(t.Context(), `UPDATE instructions SET item=json_set(item,'$.started_at',?) WHERE rowid=(SELECT MAX(rowid) FROM instructions WHERE source='chat')`,
		time.Now().Add(-ago).UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
}

func lastRow(t *testing.T, h *Hub) *timelineRow {
	t.Helper()
	rows := timelineOf(t, h, "").Rows
	return rows[len(rows)-1]
}

func TestWorkIsReported(t *testing.T) {
	long := "两处都改好了，测试全过。\n\n" + strings.Repeat("- 逐项核对过，和写的一致\n", 5)
	files := map[string]any{"files": []protocol.TurnFile{{Path: "a.go", Added: 3}, {Path: "b.go", Removed: 1}}}
	for name, tc := range map[string]struct {
		took         time.Duration
		done         map[string]any
		text         string
		last         int
		report, says string
		more         bool
	}{
		"问答":        {time.Second, nil, long, 0, "", strings.TrimSpace(long), false},
		"改了文件":      {time.Second, files, long, 0, "done", "两处都改好了，测试全过。", true},
		"做得久":       {3 * time.Minute, nil, "**都对**，不用改。", 0, "done", "都对，不用改。", false},
		"后台跑完又答了一次": {3 * time.Minute, nil, "已经在后台跑，等结果。\n\n" + long, len(strings.TrimSpace(long)), "done", "两处都改好了，测试全过。", true},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			sayOnWeb(viaLocal)(t, h, "", "改两处")
			cmd := mac.dispatched(1)
			began(t, h, tc.took)
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": strings.TrimSpace(tc.text), "last_answer": tc.last}))
			if tc.done == nil {
				tc.done = map[string]any{}
			}
			mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, tc.done))
			row := lastRow(t, h)
			if row.Report != tc.report || strings.ReplaceAll(row.Text, "*", "") != tc.says || row.More != tc.more {
				t.Fatalf("%q %q more=%v", row.Report, row.Text, row.More)
			}
			if whole := wholeOf(t, h, row.ID); whole.Text != strings.TrimSpace(tc.text) {
				t.Fatalf("the whole answer is %q", whole.Text)
			}
		})
	}
}

// What waits for him and what did not get done say so, and a question he has answered
// does not pass for something done.
func TestReportSaysHowItCameOut(t *testing.T) {
	h, mac := ownerDesk(t)
	sayOnWeb(viaLocal)(t, h, "", "改标题")
	cmd := mac.dispatched(1)
	began(t, h, 3*time.Minute)
	putsQuestion(t, h, cmd, mac.id, threeWays)
	mac.answers(cmd, "改了两版，等你选。")
	row := lastRow(t, h)
	if row.Report != "owner" || row.Choice == nil {
		t.Fatalf("%q %+v", row.Report, row.Choice)
	}
	if w := webCall(t, h, "POST", "/api/v1/choices/"+row.Choice.ID+"/dismiss", nil, viaLocal); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if got := lastRow(t, h).Report; got != "asked" {
		t.Fatal(got)
	}
	newOnWeb(viaLocal)(t, h, "", "拷备份")
	cmd = mac.dispatched(2)
	began(t, h, 3*time.Minute)
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": "protocol_error", "message": "disk is gone"}))
	if row = lastRow(t, h); row.Report != "failed" || row.Took < reportAfter.Milliseconds() {
		t.Fatalf("%q %d", row.Report, row.Took)
	}
}
