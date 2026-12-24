package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
)

// lastState is what the classifier was shown with the last sentence.
func (d *decider) lastState(t *testing.T) (state struct {
	Talks  []decide.Talk `json:"conversations"`
	Before any           `json:"just_before"`
}) {
	t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := json.Unmarshal([]byte(d.state[len(d.state)-1]), &state); err != nil {
		t.Fatal(err)
	}
	return state
}

// "None of these" and "the first one" right after a question of Alex's only make
// sense to whoever knows the question, the classifier and the executor alike.
func TestWhatIsSaidAfterAQuestionIsUnderstood(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	d.knows(map[string][2]string{"那件弄到哪了": {decide.Which}, "都不对": {decide.Chat}, "头一个": {decide.Say, "核对发布清单"}})
	for i, what := range []string{"整理值班手册", "核对发布清单"} {
		chat(t, h, what, map[string]string{"harness": "cc"})
		mac.rest(i + 1)
	}
	say := sayOnWeb(viaLocal)
	if res := say(t, h, "", "那件弄到哪了"); res.RouteAction != "ask" {
		t.Fatalf("%+v", res)
	}
	if list := waitingOnPage(t, h, viaLocal); len(list) != 1 || list[0].Passed {
		t.Fatalf("%+v", list)
	}

	say(t, h, "", "都不对")
	cmd := mac.dispatched(3)
	if shown, _ := json.Marshal(d.lastState(t).Before); !strings.Contains(string(shown), "那件弄到哪了") || !strings.Contains(string(shown), "1. T1, 2. T2") {
		t.Fatalf("%s", shown)
	}
	for _, want := range []string{"都不对", "那件弄到哪了", "「接着说「核对发布清单」」、「接着说「整理值班手册」」"} {
		if !strings.Contains(cmd.UserPrompt, want) {
			t.Fatalf("no %s in %s", want, cmd.UserPrompt)
		}
	}
	if shown := openThread(t, h, cmd.ThreadID).said(); strings.Contains(shown, "没听准") {
		t.Fatal(shown)
	}
	// It is out of the way now, and nothing is lost.
	if list := waitingOnPage(t, h, viaLocal); len(list) != 1 || !list[0].Passed {
		t.Fatalf("%+v", list)
	}
	mac.rest(3)

	say(t, h, "", "那件弄到哪了")
	picked := say(t, h, "", "头一个")
	cmd = mac.dispatched(4)
	if cmd.ThreadID != picked.ThreadID || !strings.Contains(cmd.UserPrompt, "那件弄到哪了") {
		t.Fatalf("%+v", cmd)
	}
	// Answered in words, the question is gone. The other one still waits.
	if list := waitingOnPage(t, h, viaLocal); len(list) != 1 {
		t.Fatalf("%+v", list)
	}
}

// A conversation is told by what was said in it, not by its last "go on".
func TestABareGoOnDoesNotStandForItsConversation(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	list := chat(t, h, "把发布清单按负责人重新排一遍", map[string]string{"harness": "cc"})
	mac.rest(1)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "继续", "thread_id": string(list.ThreadID)}, viaLocal)
	mac.rest(2)
	d.says(decide.New, "", 0.99)
	sayOnWeb(viaLocal)(t, h, "", "翻译一段话")
	state := d.lastState(t)
	if got := state.Talks[0].LastUser; got != "把发布清单按负责人重新排一遍" {
		t.Fatal(got)
	}
	if shown, _ := json.Marshal(state.Before); !strings.Contains(string(shown), "继续") {
		t.Fatalf("%s", shown)
	}
}
