package hub

import (
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const (
	docsDone = "三处文档已改好，还没有提交"
	docsLeft = "三处文档按本人决定先不提交，留在本机 ~/work/docs"
)

// leftDesk is a conversation that changed something, asked whether to commit it, and put down
// that it is not committed.
func leftDesk(t *testing.T) (h *Hub, mac *stopDevice, tid domain.ThreadID, choice string) {
	t.Helper()
	h, mac = ownerDesk(t)
	tid = chat(t, h, "把三处文档改对", map[string]string{"harness": "cc"}).ThreadID
	cmd := mac.dispatched(1)
	mac.works(cmd, "work")
	asks(t, h, cmd, map[string]any{"action": "wrap", "pending": []string{docsDone}})
	if _, why := calls(t, h, cmd, protocol.ChoiceTool, map[string]any{"question": "文档已改好，要提交吗？", "options": []map[string]string{
		{"name": "提交", "result": "推送分支并发起请求"}, {"name": "先不提交", "result": "改动留在本机，等您看过再说"}}}); why != "" {
		t.Fatal(why)
	}
	mac.answers(cmd, "改好了，要提交吗？")
	open := must(h.store.OpenChoices(t.Context(), tid))
	if len(open) != 1 {
		t.Fatal(open)
	}
	return h, mac, tid, open[0].ID
}

func answersChoice(t *testing.T, h *Hub, id, what string, body any) {
	t.Helper()
	if w := webCall(t, h, http.MethodPost, "/api/v1/choices/"+id+"/"+what, body, viaLocal); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func comesTo(t *testing.T, h *Hub, title, state string) deskMatter {
	t.Helper()
	var row deskMatter
	waitForCondition(t, 3*time.Second, func() bool { row = wrapRows(t, h)[title]; return row.State == state }, title+" to be "+state)
	return row
}

const (
	noteRests = "decided not to go on"
	noteOpen  = "asked for work"
)

// tellsRests has the local model answer by what it is shown.
func tellsRests(t *testing.T, h *Hub, what map[string]string) {
	t.Helper()
	d := newDecider(t)
	d.sure, d.where = .99, what
	if err := writeClassifier(t.Context(), h, Classifier{On: true, Candidates: []ClassifierCandidate{{Endpoint: d.url, ModelCandidate: domain.ModelCandidate{Model: "test-model"}}}}); err != nil {
		t.Fatal(err)
	}
}

// He had picked 先不提交, and the change went on standing under 没做完 in red. It stays on the
// list as something that noteRests, and what comes up after that is told as ever.
func TestDeskLeavesWhatHeDecidedToLeave(t *testing.T) {
	for name, mark := range map[string]string{"marked": "~ ", "marked with a space": " ~ ", "marked with none": " ~", "only in words": " "} {
		t.Run(name, func(t *testing.T) {
			h, mac, tid, choice := leftDesk(t)
			was := must(h.store.DeskRemainders(t.Context(), tid))[0]
			if row, listed := wrapRows(t, h)[docsDone]; listed {
				t.Fatalf("the question says it already: %+v", row)
			}
			if name == "only in words" {
				tellsRests(t, h, map[string]string{docsLeft: noteRests, "又改了一版": noteOpen, "链接检查失败": noteOpen})
			}
			answersChoice(t, h, choice, "pick", map[string]any{"option": 1})
			next := mac.dispatched(2)
			mac.works(next, "work")
			ref := "#" + was.ID[4:12]
			asks(t, h, next, map[string]any{"action": "wrap", "pending": []string{ref + mark + docsLeft, "链接检查失败，原因没查清"}})
			mac.answers(next, "好，不提交。")
			left := comesTo(t, h, docsLeft, "waiting")
			if left.ID != was.ID || left.Detail == "" || len(left.History) != 1 {
				t.Fatalf("it has to be found still: %+v", left)
			}
			comesTo(t, h, "链接检查失败，原因没查清", resultFailed)

			// The same matter has moved since: his old word does not cover that.
			tell(t, h, tid, "把第三处再核对一遍", nil)
			later := mac.dispatched(3)
			mac.works(later, "work")
			asks(t, h, later, map[string]any{"action": "wrap", "pending": []string{ref + " 第三处又改了一版，检查没过"}})
			mac.answers(later, "没过。")
			if row := comesTo(t, h, "第三处又改了一版，检查没过", resultFailed); row.ID != was.ID {
				t.Fatalf("%+v", row)
			}
		})
	}
}

// A turn that breaks after his decision is a failure of its own.
func TestDeskTellsOfAFailureAfterHisDecision(t *testing.T) {
	h, mac, tid, choice := leftDesk(t)
	tellsRests(t, h, map[string]string{docsDone: noteRests})
	answersChoice(t, h, choice, "pick", map[string]any{"option": 1})
	next := mac.dispatched(2)
	mac.works(next, "work")
	mac.answers(next, "好，不提交。") // without a word on what is left
	comesTo(t, h, docsDone, "waiting")
	tell(t, h, tid, "再检查一遍链接", nil)
	broke := mac.dispatched(3)
	mac.works(broke, "work")
	mac.event(broke.SessionID, protocol.EventSessionError, ending(broke, map[string]any{"error_class": domain.ErrProtocol, "message": "boom"}))
	waitForCondition(t, 3*time.Second, func() bool { return homeRows(t, h)[string(tid)].State == resultFailed }, "the failure to be listed")
	comesTo(t, h, docsDone, "waiting")
}

// Putting the question aside begins no turn, so nothing is put down anew.
func TestDeskLeavesWhatHePutAside(t *testing.T) {
	h, _, _, choice := leftDesk(t)
	tellsRests(t, h, map[string]string{"先放着": noteRests, "把三处文档改对": noteOpen})
	reconcileWraps(t.Context(), h, "")
	if row, listed := wrapRows(t, h)[docsDone]; listed {
		t.Fatalf("the question says it already: %+v", row)
	}
	answersChoice(t, h, choice, "dismiss", nil)
	comesTo(t, h, docsDone, "waiting")
}

// What he chose to have done is not done yet, and words that are not his decide nothing.
func TestDeskKeepsWhatIsOpen(t *testing.T) {
	h, _, _, choice := leftDesk(t)
	tellsRests(t, h, map[string]string{"选了「先不提交」": noteRests, "选了「提交」": noteOpen})
	answersChoice(t, h, choice, "pick", map[string]any{"option": 0})
	reconcileWraps(t.Context(), h, "")
	for _, d := range must(h.store.DeskRemainders(t.Context(), "")) {
		if d.Kind != "pending" || d.Unread {
			t.Fatalf("%+v", d)
		}
	}
	h, _, _, _ = leftDesk(t)
	tellsRests(t, h, map[string]string{docsDone: noteRests})
	if _, err := h.store.Writer().ExecContext(t.Context(), `DELETE FROM system_state WHERE key GLOB 'owner-word:*'`); err != nil {
		t.Fatal(err)
	}
	reconcileWraps(t.Context(), h, "")
	for _, d := range must(h.store.DeskRemainders(t.Context(), "")) {
		if d.Kind != "pending" {
			t.Fatalf("not his words: %+v", d)
		}
	}
}
