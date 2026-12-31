package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// choiceRig is the owner away from home, and a device whose model has questions.
type choiceRig struct {
	*awayRig
	to chan protocol.DispatchCommandParams
}

func newChoiceRig(t *testing.T) *choiceRig {
	t.Helper()
	to := make(chan protocol.DispatchCommandParams, 20)
	r := &choiceRig{newAwayRigWith(t, to), to}
	r.wait(0)
	return r
}

// begins a conversation from the phone browser, with a native session on the device.
func (r *choiceRig) begins(prompt string) SendResult {
	r.Helper()
	res := r.say("", prompt)
	r.opened(res)
	return res
}

func (r *choiceRig) opened(res SendResult) {
	r.Helper()
	if cmd := nextDispatch(r.T, r.to); cmd.SessionID != res.SessionID {
		r.Fatalf("began %s, want %s", cmd.SessionID, res.SessionID)
	}
	r.device(res, protocol.EventSessionStarted, map[string]any{"cli_session_ref": "native-1", "checkpoint_ready": true})
}

func (r *choiceRig) calls(sess domain.SessionID, tool string, args any) protocol.MCPProxyResponse {
	r.Helper()
	raw, _ := json.Marshal(args)
	return r.h.gateway.Handle(r.Context(), protocol.MCPProxyRequest{SessionID: sess, NodeID: "nod_test", ToolName: tool, Arguments: raw})
}

var threeWays = map[string]any{
	"question": "导出功能差一半，先发哪一版？", "recommended": "先发一版",
	"options": []map[string]string{
		{"name": "等做全", "result": "晚三天，一次发完"},
		{"name": "先发一版", "result": "今天能用，大文件要等下周"},
		{"name": "不发了", "result": "撤掉已经写好的入口"},
	},
}

// asks is the model asking, and its turn ending after that.
func (r *choiceRig) asks(res SendResult) string {
	r.Helper()
	id := r.asksOn(res)
	r.device(res, protocol.EventAssistantMessage, map[string]any{"text": "我把两边都看过了。"})
	r.finish(res)
	return id
}

func (r *choiceRig) asksOn(res SendResult) string {
	r.Helper()
	got := r.calls(res.SessionID, protocol.ChoiceTool, threeWays)
	if !got.Allowed || !strings.Contains(string(got.Result), "结束这一轮") {
		r.Fatalf("asking: %+v %s", got, got.Result)
	}
	return r.open(res.ThreadID).ID
}

// seenChoice is a question as the page gets it.
type seenChoice struct {
	ID       string           `json:"id"`
	Thread   domain.ThreadID  `json:"thread_id"`
	Message  domain.MessageID `json:"message_id"`
	Question string           `json:"question"`
	Options  []struct {
		Name        string `json:"name"`
		Result      string `json:"result"`
		Recommended bool   `json:"recommended"`
	} `json:"options"`
	State  string `json:"state"`
	Picked *int   `json:"picked"`
	Note   string `json:"note"`
}

func (r *choiceRig) reads(path string, out any) {
	r.Helper()
	if w := r.web("GET", path, nil); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), out) != nil {
		r.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
}

// waiting lists the questions under 等你.
func (r *choiceRig) waiting() (out []seenChoice) {
	r.Helper()
	var p struct {
		Owner []struct {
			Phase, Title, Detail string
			Choice               *seenChoice
		}
	}
	r.reads("/api/v1/progress", &p)
	for _, it := range p.Owner {
		if it.Phase == "choice" && it.Choice != nil && strings.Contains(it.Detail, it.Choice.Question) && it.Title != "" {
			out = append(out, *it.Choice)
		}
	}
	return out
}

func (r *choiceRig) open(tid domain.ThreadID) seenChoice {
	r.Helper()
	for _, c := range r.waiting() {
		if c.Thread == tid {
			return c
		}
	}
	r.Fatalf("nothing asked in %s: %+v", tid, r.waiting())
	return seenChoice{}
}

// inThread lists what was asked in a conversation, as its page shows it.
func (r *choiceRig) inThread(tid domain.ThreadID) []seenChoice {
	r.Helper()
	var v struct{ Choices []seenChoice }
	r.reads("/api/v1/threads/"+string(tid), &v)
	return v.Choices
}

func (r *choiceRig) stands(tid domain.ThreadID, state, note string) {
	r.Helper()
	list := r.inThread(tid)
	if len(list) == 0 || list[len(list)-1].State != state || !strings.Contains(list[len(list)-1].Note, note) {
		r.Fatalf("want %s 「%s」, got %+v", state, note, list)
	}
	if state != "open" && slices.ContainsFunc(r.waiting(), func(c seenChoice) bool { return c.Thread == tid }) {
		r.Fatal("still waits for him")
	}
}

func (r *choiceRig) picks(id string, option int) *httptest.ResponseRecorder {
	r.Helper()
	return r.web("POST", "/api/v1/choices/"+id+"/pick", map[string]any{"option": option})
}

func (r *choiceRig) picked(id string, option int) {
	r.Helper()
	if w := r.picks(id, option); w.Code != http.StatusOK {
		r.Fatalf("picking: %d %s", w.Code, w.Body)
	}
}

// taps an option on a card in Feishu.
func (r *choiceRig) taps(id string, option int, tid domain.ThreadID) *callback.CardActionTriggerResponse {
	r.Helper()
	resp, err := r.h.handleFeishuCardAction(r.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_owner"},
		Context:  &callback.Context{OpenChatID: "oc_owner", OpenMessageID: "om_card"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "choice", "choice": id, "option": fmt.Sprint(option), "thread_id": string(tid)}},
	}})
	if err != nil {
		r.Fatal(err)
	}
	return resp
}

// said lists what he said in a conversation.
func (r *choiceRig) said(tid domain.ThreadID) (out []string) {
	r.Helper()
	for _, m := range must(r.h.store.ListMessages(r.Context(), tid, 100)) {
		if m.SenderType == "user" {
			out = append(out, m.Content)
		}
	}
	return out
}

func (r *choiceRig) nothingElse() {
	r.Helper()
	time.Sleep(50 * time.Millisecond)
	select {
	case cmd := <-r.to:
		r.Fatalf("the device got one more turn: %q", cmd.UserPrompt)
	default:
	}
}

func TestOwnerPicksOneOfThreeWays(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	id := r.asks(res)
	c := r.open(res.ThreadID)
	if c.Question != threeWays["question"] || len(c.Options) != 3 || c.State != "open" || c.Picked != nil ||
		c.Options[0].Recommended || !c.Options[1].Recommended || c.Options[1].Result != "今天能用，大文件要等下周" {
		t.Fatalf("%+v", c)
	}
	last := func() *timelineRow {
		rows := timelineOf(t, r.h, "").Rows
		return rows[len(rows)-1]
	}
	if row := last(); row.Kind != "answer" || row.Choice == nil || row.Choice.ID != id || row.Choice.State != "open" || string(row.Choice.Message) != string(c.Message) {
		t.Fatalf("the line does not ask: %+v", row)
	}
	if r.h.nodes.conn("nod_test") == nil || len(must(r.h.store.LiveTurns(t.Context(), ""))) != 0 {
		t.Fatal("a device is kept waiting")
	}

	r.picked(id, 1)
	next := nextDispatch(t, r.to)
	if next.SessionID != res.SessionID || next.ResumeRef != "native-1" || next.ThreadID != res.ThreadID {
		t.Fatalf("not the same session: %+v", next)
	}
	for _, want := range []string{"导出功能差一半，先发哪一版？", "先发一版", "今天能用，大文件要等下周"} {
		if !strings.Contains(next.UserPrompt, want) {
			t.Errorf("the model does not read %q: %s", want, next.UserPrompt)
		}
	}
	if got := r.said(res.ThreadID); !slices.Equal(got, []string{"把导出功能发出去", "选了「先发一版」"}) {
		t.Fatalf("he reads %q", got)
	}
	r.stands(res.ThreadID, "picked", "选了「先发一版」")
	if c := r.inThread(res.ThreadID)[0]; c.Picked == nil || *c.Picked != 1 {
		t.Fatalf("%+v", c)
	}
	rows := timelineOf(t, r.h, "").Rows
	if row := rows[1]; row.Choice == nil || row.Choice.State != "picked" {
		t.Fatalf("the line still asks: %+v", row.Choice)
	}
	if row := last(); row.Kind != "said" || row.Text != "选了「先发一版」" || row.From.Entry != "domain" {
		t.Fatalf("%+v", row)
	}
	r.nothingElse()
}

// The question has no end of its own, and is on record.
func TestAQuestionWaitsAsLongAsItTakes(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	id := r.asks(res)
	r.restart()
	r.wait(20 * time.Hour)
	r.stands(res.ThreadID, "open", "")
	r.picked(id, 0)
	if next := nextDispatch(t, r.to); next.SessionID != res.SessionID || !strings.Contains(next.UserPrompt, "晚三天") {
		t.Fatalf("%+v", next)
	}
}

func TestOneAnswerCounts(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	id := r.asks(res)
	var clicks sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		clicks.Go(func() { codes[i] = r.picks(id, i%3).Code })
	}
	clicks.Wait()
	slices.Sort(codes)
	if want := []int{200, 409, 409, 409, 409, 409}; !slices.Equal(codes, want) {
		t.Fatalf("%v, want %v", codes, want)
	}
	nextDispatch(t, r.to)
	if w := r.picks(id, 2); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "已经选过了") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if resp := r.taps(id, 1, res.ThreadID); resp.Toast == nil || !strings.Contains(resp.Toast.Content, "已经选过了") {
		t.Fatalf("%+v", resp)
	}
	if got := r.said(res.ThreadID); len(got) != 2 {
		t.Fatalf("%q", got)
	}
	r.nothingElse()
}

func TestOwnerPicksInFeishu(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	id := r.asks(res)
	r.wait(44 * time.Second)
	r.want(0) // like any other notice
	r.wait(2 * time.Second)
	r.want(1, "导出功能差一半，先发哪一版？", "等做全", "晚三天，一次发完", "先发一版", "推荐", "今天能用，大文件要等下周", `"action":"choice"`, id, linkTo(res))

	resp := r.taps(id, 1, res.ThreadID)
	if resp.Card == nil {
		t.Fatalf("%+v", resp.Toast)
	}
	shown, _ := json.Marshal(resp.Card.Data)
	if !strings.Contains(string(shown), "选了「先发一版」") || strings.Contains(string(shown), `"action":"choice"`) {
		t.Fatalf("the card after the tap: %s", shown)
	}
	if next := nextDispatch(t, r.to); next.SessionID != res.SessionID || next.ResumeRef != "native-1" {
		t.Fatalf("not the same session: %+v", next)
	}
	r.stands(res.ThreadID, "picked", "选了「先发一版」")
	if w := r.picks(id, 0); w.Code != http.StatusConflict {
		t.Fatalf("the page after that: %d %s", w.Code, w.Body)
	}
	// What comes of it is told where he picked.
	r.device(res, protocol.EventAssistantMessage, map[string]any{"text": "已经发了第一版。"})
	r.finish(res)
	r.settled("om_card", "已经发了第一版。")
	r.wait(time.Minute)
	r.want(1)
}

func TestTheCardFollowsWhatHappensElsewhere(t *testing.T) {
	r := newChoiceRig(t)
	for _, tc := range []struct {
		note   string
		settle func(res SendResult, id string)
		goesOn bool
	}{
		{"选了「等做全」", func(_ SendResult, id string) { r.picked(id, 0) }, true},
		{"你在对话里答了", func(res SendResult, _ string) { r.say(res.ThreadID, "都行，你看着办") }, true},
		{"先放着", func(_ SendResult, id string) { r.web("POST", "/api/v1/choices/"+id+"/dismiss", nil) }, false},
	} {
		res := r.begins("把导出功能发出去")
		id := r.asks(res)
		sent := len(r.cards())
		r.wait(time.Minute)
		r.want(sent+1, "导出功能差一半")
		tc.settle(res, id)
		waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(r.lastPatch(), tc.note) }, "the card to say "+tc.note)
		if card := r.lastPatch(); strings.Contains(card, `"action":"choice"`) {
			t.Fatalf("still asks: %s", card)
		}
		if tc.goesOn {
			nextDispatch(t, r.to)
		}
	}
	// Once is enough, also for the next process.
	before := r.mock.countPathContains("/im/v1/messages/", http.MethodPatch)
	r.restart()
	r.wait(time.Minute)
	if after := r.mock.countPathContains("/im/v1/messages/", http.MethodPatch); after != before {
		t.Fatalf("%d cards were changed again", after-before)
	}
}

// The Hub was gone while he answered on the page of the last one, or Feishu was.
func TestACardThatCouldNotChangeDoesSoLater(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	id := r.asks(res)
	r.wait(time.Minute)
	r.want(1)
	client := r.h.feishuClient
	r.h.feishuClient = &feishu.LarkCLIClient{} // as if none was connected
	r.picked(id, 0)
	r.wait(time.Minute)
	if r.lastPatch() != "" {
		t.Fatal("setup: Feishu was reached")
	}
	r.h.feishuClient = client
	r.wait(time.Minute)
	if card := r.lastPatch(); !strings.Contains(card, "选了「等做全」") {
		t.Fatalf("the card: %s", card)
	}
}

func TestAQuestionInFeishuIsACardThere(t *testing.T) {
	r := newChoiceRig(t)
	res := r.dm("om_ask", "/new 把导出功能发出去")
	r.opened(res)
	id := r.asks(res)
	card := ""
	waitForCondition(t, 3*time.Second, func() bool {
		for _, c := range r.mock.snapshotCalls() {
			if body := readable(c.Body); strings.Contains(body, `"action":"choice"`) {
				card = body
			}
		}
		return card != ""
	}, "a card right away")
	for _, want := range []string{"导出功能差一半", "先发一版", id} {
		if !strings.Contains(card, want) {
			t.Errorf("the card does not say %q: %s", want, card)
		}
	}
	r.wait(time.Hour)
	r.want(0) // and no other in his private chat
	r.dm("om_typed", "先发一版吧，大文件的事下周再说")
	waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(r.lastPatch(), "你在对话里答了") }, "the card to be over")
	r.stands(res.ThreadID, "typed", "你在对话里答了")
}

func TestTypingInsteadIsAnAnswerToo(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	id := r.asks(res)
	r.say(res.ThreadID, "都不要，先把测试补上")
	next := nextDispatch(t, r.to)
	if next.SessionID != res.SessionID || !strings.HasPrefix(next.UserPrompt, "都不要，先把测试补上") {
		t.Fatalf("%+v", next)
	}
	r.stands(res.ThreadID, "typed", "你在对话里答了")
	if got := r.said(res.ThreadID); !slices.Equal(got, []string{"把导出功能发出去", "都不要，先把测试补上"}) {
		t.Fatalf("%q", got)
	}
	if w := r.picks(id, 0); w.Code != http.StatusConflict {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.nothingElse()
}

// He answers while the turn that asked is still at work.
func TestTypingWhileItStillWorks(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	r.asksOn(res)
	if sent := r.say(res.ThreadID, "先发一版"); sent.SessionID != "" && sent.SessionID != res.SessionID {
		t.Fatalf("%+v", sent)
	}
	r.stands(res.ThreadID, "typed", "你在对话里答了")
}

func TestAPickIsNotLost(t *testing.T) {
	t.Run("the device is away", func(t *testing.T) {
		r := newChoiceRig(t)
		res := r.begins("把导出功能发出去")
		id := r.asks(res)
		device := r.h.nodes.conn("nod_test")
		r.h.nodes.detachConn("nod_test", device)
		r.picked(id, 1)
		r.stands(res.ThreadID, "picked", "选了「先发一版」")
		r.nothingElse()
		r.h.nodes.attachConn("nod_test", device)
		sendWaiting(t.Context(), r.h)
		if next := nextDispatch(t, r.to); next.SessionID != res.SessionID || !strings.Contains(next.UserPrompt, "今天能用") {
			t.Fatalf("%+v", next)
		}
		r.nothingElse()
	})
	t.Run("another turn is at work", func(t *testing.T) {
		r := newChoiceRig(t)
		res := r.begins("把导出功能发出去")
		id := r.asksOn(res) // and has not come to its end
		r.picked(id, 1)
		if len(r.to) == 0 { // or the running turn took it in
			r.finish(res)
			sendWaiting(t.Context(), r.h)
		}
		waitForCondition(t, 3*time.Second, func() bool { return slices.Contains(r.said(res.ThreadID), "选了「先发一版」") }, "the answer to arrive")
		if got := r.said(res.ThreadID); len(got) != 2 {
			t.Fatalf("%q", got)
		}
	})
	t.Run("the Hub went down in between", func(t *testing.T) {
		r := newChoiceRig(t)
		res := r.begins("把导出功能发出去")
		id := r.asks(res)
		c := must(r.h.store.GetChoice(t.Context(), id))
		req, err := pickedSentence(t.Context(), r.h, c, 1, speaker{Name: theOwner}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := r.h.store.PickChoice(t.Context(), id, 1, "web", pack(req), r.now()); !ok || err != nil {
			t.Fatal(ok, err)
		}
		r.restart()
		r.nothingElse()
		r.forward(2 * time.Minute)
		for range 2 {
			sendPicked(t.Context(), r.h)
		}
		if next := nextDispatch(t, r.to); next.SessionID != res.SessionID || !strings.Contains(next.UserPrompt, "今天能用") {
			t.Fatalf("%+v", next)
		}
		if got := r.said(res.ThreadID); len(got) != 2 {
			t.Fatalf("%q", got)
		}
		r.nothingElse()
	})
}

// What the conversation cannot take in just now leaves the question where it was.
func TestAPickThatCannotGoOutAsksAgain(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	id := r.asks(res)
	if err := r.h.store.UpdateSessionStatusOnly(t.Context(), res.SessionID, domain.SessionDetachedExternal); err != nil {
		t.Fatal(err)
	}
	if w := r.picks(id, 1); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "终端") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.stands(res.ThreadID, "open", "")
	if err := r.h.store.UpdateSessionStatusOnly(t.Context(), res.SessionID, domain.SessionCompleted); err != nil {
		t.Fatal(err)
	}
	device := must(r.h.store.GetNode(t.Context(), "nod_test"))
	signedOut := device
	signedOut.Harnesses = slices.Clone(device.Harnesses)
	for i := range signedOut.Harnesses {
		signedOut.Harnesses[i].Status = "needs_auth"
	}
	if err := r.h.store.UpsertNode(t.Context(), signedOut); err != nil {
		t.Fatal(err)
	}
	if w := r.picks(id, 1); w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "NO_CAPABLE") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.stands(res.ThreadID, "open", "")
	if err := r.h.store.UpsertNode(t.Context(), device); err != nil {
		t.Fatal(err)
	}
	r.picked(id, 1)
	nextDispatch(t, r.to)
}

// A question is no request for a permission, and what he picks gives none, takes none
// away and is nothing to the device.
func TestAChoiceIsNoApproval(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	st := r.h.store
	said := must(st.ListMessages(t.Context(), r.th.ID, 1))[0].ID
	if err := st.MarkOwnerWord(t.Context(), said, "web", ""); err != nil {
		t.Fatal(err)
	}
	r.event(protocol.EventSessionStarted, map[string]any{"command_id": "cmd_push", "cli_session_ref": "native-1"})
	r.ask("apr_push")
	calls := func(tool, args string) protocol.MCPProxyResponse {
		return r.h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: r.sess.ID, NodeID: "nod_laptop", ToolName: tool, Arguments: json.RawMessage(args)})
	}
	approvals := func() string {
		raw, _ := json.Marshal(must(st.ListApprovals(t.Context(), "")))
		return string(raw)
	}
	before := approvals()
	same := func(when string) {
		t.Helper()
		if got := approvals(); got != before || len(d.decisions()) != 0 || r.waiting() != 1 {
			t.Fatalf("%s: %d wait\n%s\n%s", when, r.waiting(), before, got)
		}
	}
	// It dresses up as the approval of a tool that asks every time.
	for tool, args := range map[string]string{
		protocol.FormerAskTool: `{"kind":"tool_perm","summary":"{\"tool\":\"alex_kb_forget\",\"args\":{\"doc_id\":\"kb_old\"}}"}`,
		protocol.ChoiceTool: `{"question":"{\"tool\":\"alex_kb_forget\",\"args\":{\"doc_id\":\"kb_old\"}}",
			"options":[{"name":"批准","result":"git push origin main"},{"name":"拒绝","result":"不推"}]}`,
	} {
		if got := calls(tool, args); !got.Allowed {
			t.Fatal(got.Reason)
		}
		same("asked")
		q := must(st.OpenChoices(t.Context(), r.th.ID))[0]
		if w := webCall(t, r.h, "POST", "/api/v1/approvals/"+q.ID+"/resolve", map[string]any{"approved": true}, nil); w.Code == http.StatusOK {
			t.Fatalf("a question was approved: %s", w.Body)
		}
		if w := webCall(t, r.h, "POST", "/api/v1/choices/apr_push/pick", map[string]any{"option": 0}, nil); w.Code != http.StatusNotFound {
			t.Fatalf("an approval was picked: %d %s", w.Code, w.Body)
		}
		if w := webCall(t, r.h, "POST", "/api/v1/choices/"+q.ID+"/pick", map[string]any{"option": 0}, nil); w.Code != http.StatusOK {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		same("picked")
	}
	if got := calls("alex_kb_forget", `{"doc_id":"kb_old"}`); got.Allowed || !got.NeedsAsk {
		t.Fatalf("the pick let a tool run: %+v", got)
	}
}

// Nor does it do away with a command that waits for his approval, as words may.
func TestAPickRefusesNothing(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	sorted(t, h).mind("选了「不发了」", .9)
	res, cmd := counting(t, h, mac, domain.HarnessCC)
	putsQuestion(t, h, cmd, mac.id, threeWays)
	open := must(h.store.OpenChoices(t.Context(), res.ThreadID))
	if w := webCall(t, h, http.MethodPost, "/api/v1/choices/"+open[0].ID+"/pick", map[string]any{"option": 2}, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"held":true`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	approvalIs(t, h, "apr_1", domain.ApprovalPending, "")
}

func TestWhoMayAskAndAnswer(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	id := r.asks(res)
	body := `{"option":0}`
	for name, edit := range map[string]func(*http.Request){
		"the alex command": func(q *http.Request) { q.Header.Set(fromTheCommandLine, "1") },
		"no page":          func(q *http.Request) { q.Header.Del("X-Alex-Web"); q.Header.Del("Origin") },
	} {
		for _, what := range []string{"pick", "dismiss"} {
			q := httptest.NewRequest("POST", "http://127.0.0.1:9740/api/v1/choices/"+id+"/"+what, strings.NewReader(body))
			q.RemoteAddr = "127.0.0.1:12345"
			q.Header.Set("X-Alex-Web", "1")
			q.Header.Set("Origin", "http://127.0.0.1:9740")
			edit(q)
			w := httptest.NewRecorder()
			if r.h.Handler().ServeHTTP(w, q); w.Code != http.StatusForbidden {
				t.Errorf("%s may %s: %d %s", name, what, w.Code, w.Body)
			}
		}
	}
	stranger := &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_else"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "choice", "choice": id, "option": "0"}},
	}}
	if resp, _ := r.h.handleFeishuCardAction(t.Context(), stranger); resp.Toast == nil || resp.Toast.Type != "error" {
		t.Errorf("somebody else tapped: %+v", resp)
	}
	r.stands(res.ThreadID, "open", "")

	// A turn that somebody else began has no question for him.
	other, err := r.h.Send(t.Context(), SendRequest{by: speaker{Name: "cli"}, Channel: "cli", ExternalChatID: "main", NodeName: "TestNode", Harness: domain.HarnessCodex, Prompt: "看看"})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.calls(other.SessionID, protocol.ChoiceTool, threeWays); got.Allowed {
		t.Error("a turn of the command line asked him")
	}
	if n := len(r.waiting()); n != 1 {
		t.Errorf("%d questions", n)
	}
	// What others are shown of the first page has none of it.
	w := httptest.NewRecorder()
	q := httptest.NewRequest("GET", "http://127.0.0.1:9740/api/v1/progress", nil)
	q.RemoteAddr = "127.0.0.1:12345"
	if r.h.Handler().ServeHTTP(w, q); strings.Contains(w.Body.String(), "晚三天") || strings.Contains(w.Body.String(), "先发哪一版") {
		t.Errorf("others read it: %s", w.Body)
	}
}

func TestNoQuestionFromAGroup(t *testing.T) {
	begun, goOn := make(chan protocol.OutsiderParams), make(chan struct{})
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		begun <- q
		<-goOn
		return repeats(q)
	})
	id := g.ask(saying{text: "手册怎么说"})
	q := soon(t, begun)
	raw, _ := json.Marshal(threeWays)
	for _, tool := range []string{protocol.ChoiceTool, protocol.FormerAskTool} {
		if slices.Contains(q.Asked.Tools, tool) {
			t.Errorf("a group is offered %s", tool)
		}
		if got := g.h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: q.Turn.SessionID, NodeID: g.mac.id, ToolName: tool, Arguments: raw}); got.Allowed {
			t.Errorf("a group used %s", tool)
		}
	}
	goOn <- struct{}{}
	g.under(id)
	if list := must(g.h.store.OpenChoices(t.Context(), "")); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
}

// A session that began before the tool had its name still has the old one.
func TestTheFormerToolAsksToo(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("看看要不要合并")
	got := r.calls(res.SessionID, protocol.FormerAskTool, map[string]string{"kind": "plan_confirm", "summary": "要不要现在合并"})
	if !got.Allowed || !strings.Contains(string(got.Result), "结束这一轮") {
		t.Fatalf("%+v", got)
	}
	r.finish(res)
	c := r.open(res.ThreadID)
	if c.Question != "要不要现在合并" || len(c.Options) != 2 || c.Options[0].Name != "可以" || c.Options[1].Name != "先不要" {
		t.Fatalf("%+v", c)
	}
	if list := must(r.h.store.ListApprovals(t.Context(), "")); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
	r.picked(c.ID, 1)
	if next := nextDispatch(t, r.to); !strings.Contains(next.UserPrompt, "先不要") {
		t.Fatal(next.UserPrompt)
	}
}

func TestWhatAQuestionHasToSay(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	way := func(name, result string) map[string]string { return map[string]string{"name": name, "result": result} }
	a, b := way("甲", "快"), way("乙", "慢")
	for name, args := range map[string]map[string]any{
		"one way":           {"question": "哪个？", "options": []any{a}},
		"five ways":         {"question": "哪个？", "options": []any{a, b, way("丙", "x"), way("丁", "x"), way("戊", "x")}},
		"no question":       {"question": " ", "options": []any{a, b}},
		"twice the same":    {"question": "哪个？", "options": []any{a, a}},
		"no result":         {"question": "哪个？", "options": []any{a, way("乙", "")}},
		"recommends others": {"question": "哪个？", "options": []any{a, b}, "recommended": "丙"},
		"an essay":          {"question": "哪个？", "options": []any{a, way(strings.Repeat("长", 200), "慢")}},
	} {
		if got := r.calls(res.SessionID, protocol.ChoiceTool, args); got.Allowed || got.Reason == "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if len(r.waiting()) != 0 {
		t.Fatal("something was asked")
	}
	if got := r.calls(res.SessionID, protocol.ChoiceTool, map[string]any{"question": "用 sk-ant-api03-" + strings.Repeat("a", 60) + " 吗？", "options": []any{a, b}}); !got.Allowed {
		t.Fatal(got.Reason)
	}
	if c := r.open(res.ThreadID); strings.Contains(c.Question, "sk-ant") {
		t.Fatalf("a key is on the page: %s", c.Question)
	}
}

func TestAConversationHasOneQuestion(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	first := r.asksOn(res)
	if again := r.asksOn(res); again != first {
		t.Fatal("the very same question is a new one")
	}
	got := r.calls(res.SessionID, protocol.ChoiceTool, map[string]any{"question": "那文档呢？", "options": []any{
		map[string]string{"name": "一起写", "result": "再晚半天"}, map[string]string{"name": "以后写", "result": "没人知道怎么用"}}})
	if !got.Allowed {
		t.Fatal(got.Reason)
	}
	r.finish(res)
	if list := r.waiting(); len(list) != 1 || list[0].Question != "那文档呢？" {
		t.Fatalf("%+v", list)
	}
	if list := r.inThread(res.ThreadID); len(list) != 2 || list[0].State != "replaced" {
		t.Fatalf("%+v", list)
	}
	if w := r.picks(first, 0); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "换了一个问题") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestAQuestionGoesWithWhatItIsAbout(t *testing.T) {
	r := newChoiceRig(t)
	for name, tc := range map[string]struct {
		state string
		do    func(res SendResult)
	}{
		"archived": {"closed", func(res SendResult) {
			if w := r.web("PATCH", "/api/v1/threads/"+string(res.ThreadID), map[string]any{"archived": true}); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		}},
		"stopped": {"stopped", func(res SendResult) {
			if w := r.web("POST", "/api/v1/threads/"+string(res.ThreadID)+"/interrupt", map[string]any{}); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		}},
	} {
		res := r.begins("把导出功能发出去")
		r.asks(res)
		tc.do(res)
		if list := r.inThread(res.ThreadID); len(list) != 1 || list[0].State != tc.state || list[0].Note == "" {
			t.Errorf("%s: %+v", name, list)
		}
	}
	if list := r.waiting(); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
	if n := len(r.to); n != 0 {
		t.Fatalf("%d turns came of it", n)
	}
}

func TestLeavingAQuestionSaysNothing(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去")
	id := r.asks(res)
	for _, want := range []int{http.StatusOK, http.StatusConflict} {
		if w := r.web("POST", "/api/v1/choices/"+id+"/dismiss", nil); w.Code != want {
			t.Fatalf("%d %s, want %d", w.Code, w.Body, want)
		}
	}
	r.stands(res.ThreadID, "dismissed", "先放着")
	if got := r.said(res.ThreadID); len(got) != 1 {
		t.Fatalf("%q", got)
	}
	r.nothingElse()
	for _, path := range []string{"/pick", "/dismiss"} {
		if w := r.web("POST", "/api/v1/choices/cho_none"+path, map[string]any{"option": 0}); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

// A turn that only asks, and one of a scheduled task, are asked for him all the same.
func TestATaskOfHisMayAsk(t *testing.T) {
	r := newChoiceRig(t)
	r.task(map[string]any{"prompt": "看看有没有新的 PR"})
	res := r.run()
	r.opened(res)
	id := r.asks(res)
	r.picked(id, 1)
	if next := nextDispatch(t, r.to); next.SessionID != res.SessionID || next.ResumeRef != "native-1" {
		t.Fatalf("not the same session: %+v", next)
	}
}

// He is told that it is done when it is, and not when it has stopped to ask.
func TestAQuestionIsNoResult(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("把导出功能发出去，好了告诉我")
	r.awayRig.asks(res, map[string]any{"action": "tell_when_done"})
	id := r.asks(res)
	r.tick(time.Minute)
	r.want(1, "先发哪一版")
	r.picked(id, 1)
	r.tick(time.Minute)
	r.want(1)
	r.opened(res)
	r.answers(res, "已经发出去了。")
	r.tick(time.Minute)
	r.want(2, "已经发出去了。")
}

// Asking changes nothing, so a turn that may only read can ask.
func TestAReadOnlyTurnMayAsk(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("先看看怎么发，别动手")
	r.finish(res)
	var plan SendResult
	if w := r.web("POST", "/api/v1/chat/send", map[string]any{"thread_id": res.ThreadID, "prompt": "再看看", "permission_mode": "plan"}); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &plan) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if res = plan; nextDispatch(t, r.to).PermissionMode != domain.PermPlan {
		t.Fatal("it may do more than read")
	}
	r.asks(res)
	if got := r.calls(res.SessionID, "alex_kb_forget", map[string]string{"query": "导出"}); got.Allowed {
		t.Fatalf("%+v", got)
	}
}

// putsQuestion is the model asking in the turn that runs.
func putsQuestion(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, node domain.NodeID, question any) {
	t.Helper()
	raw, _ := json.Marshal(question)
	if got := h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: cmd.SessionID, NodeID: node, ToolName: protocol.ChoiceTool, Arguments: raw}); !got.Allowed {
		t.Fatalf("%+v", got)
	}
}

// Work he handed over waits for him where it asked. What it has made by then is half of
// something, and is checked and committed after his answer.
func TestWhatIsHandedOverStopsToAsk(t *testing.T) {
	s := newSite(t)
	_, mid, turn := s.goal("把标题改短", "标题改短")
	s.ends(turn, "failed")
	id, step := s.handsOver()
	s.edit("title.go", "2")
	s.checks("passed")
	putsQuestion(t, s.h, step.cmd, s.mac.id, threeWays)
	s.ends(step, "done")
	if text := s.receipt(id); !strings.Contains(text, "等你 · 1") || !strings.Contains(text, "先发哪一版") || strings.Contains(text, "确认 · 1") {
		t.Fatal(text)
	}
	if len(s.left()) != 1 || len(s.took) != 0 {
		t.Fatalf("%v %v", s.left(), s.took)
	}
	open, err := s.h.store.OpenChoices(t.Context(), "")
	if err != nil || len(open) != 1 {
		t.Fatalf("%+v %v", open, err)
	}
	if w := webCall(t, s.h, http.MethodPost, "/api/v1/choices/"+open[0].ID+"/pick", map[string]any{"option": 1}, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	s.settle()
	next := s.running()
	if next == nil || next.cmd.SessionID != step.cmd.SessionID {
		t.Fatalf("%+v", next)
	}
	s.ends(next, "done")
	s.passes(mid)
}

// A step that asked has stopped for that, whether or not it says so in the form the
// steps of a goal are written in. Stopping the steps takes the question back.
func TestAStepThatAsksWaitsForHim(t *testing.T) {
	for name, words := range map[string]string{"in words": "等你选。", "it wants to go on": `{"action":"work","task":"核对输出","check":"预期值相同"}`} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) { d.dirs = []string{"/work"} })
			m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: "核对", AgentID: "a"}, "修复", nil, nil, "owner")
			if err != nil {
				t.Fatal(err)
			}
			goal := "/api/v1/missions/" + string(m.ID)
			if w := webCall(t, h, http.MethodPost, goal+"/advance", map[string]any{"revision": 1, "node": "mac", "cwd": "/work", "steps": 2, "harness": "cc", "request_id": "x"}, nil); w.Code >= 300 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			run := mac.dispatched(1)
			putsQuestion(t, h, run, mac.id, threeWays)
			mac.event(run.SessionID, protocol.EventAssistantMessage, ending(run, map[string]any{"text": words}))
			mac.event(run.SessionID, protocol.EventSessionCompleted, ending(run, map[string]any{}))
			waitForCondition(t, 10*time.Second, func() bool {
				steps, err := h.store.ListMissionMailbox(t.Context(), m.ID)
				return err == nil && len(steps) == 1 && steps[0].Status == "done" && steps[0].Advance.State == "blocked" && steps[0].Advance.Summary == threeWays["question"]
			}, "the step to wait for him")
			if _, it := placed(t, h, ofMission(m.ID)); it.Phase != "choice" || it.Choice == nil {
				t.Fatalf("%+v", it)
			}
			if w := webCall(t, h, http.MethodPost, goal+"/pause", map[string]any{}, nil); w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if open, err := h.store.OpenChoices(t.Context(), ""); err != nil || len(open) != 0 {
				t.Fatalf("%+v %v", open, err)
			}
		})
	}
}

func TestQuestionsInEnglish(t *testing.T) {
	r := newChoiceRig(t)
	res := r.begins("ship the export")
	say.Use("en")
	t.Cleanup(func() { say.Use("") })
	got := r.calls(res.SessionID, protocol.FormerAskTool, map[string]string{"summary": "Merge now?"})
	c := r.open(res.ThreadID)
	r.finish(res)
	r.wait(time.Minute)
	card := r.cards()[0]
	r.picked(c.ID, 0)
	w := r.picks(c.ID, 0)
	shown := string(got.Result) + fmt.Sprint(c, r.inThread(res.ThreadID)) + card + w.Body.String() + r.said(res.ThreadID)[1]
	for _, letter := range shown {
		if letter >= 0x4e00 && letter <= 0x9fff {
			t.Fatalf("Chinese in it: %s", shown)
		}
	}
	if !strings.Contains(r.said(res.ThreadID)[1], "Picked") {
		t.Fatal(r.said(res.ThreadID))
	}
}

func TestFeishuQuietModeKeepsChoices(t *testing.T) {
	r := newChoiceRig(t)
	showProcess(t, r.h, false)
	res := r.dm("om_quiet", "/new 把导出功能发出去")
	r.opened(res)
	r.device(res, protocol.EventActivityNote, map[string]any{"kind": "thinking", "text": "先检查文件大小"})
	id := r.asks(res)
	waitForCondition(t, 5*time.Second, func() bool {
		for _, c := range r.mock.snapshotCalls() {
			if body := readable(c.Body); strings.Contains(body, `"action":"choice"`) && strings.Contains(body, id) {
				return strings.Contains(body, "先发一版") && strings.Contains(body, "等做全") && strings.Contains(body, "不发了")
			}
		}
		return false
	}, "the three choices with progress off")
	if r.mock.countPathContains("/cardkit/v1/cards", http.MethodPost) != 0 || strings.Contains(r.mock.under("om_quiet"), "先检查文件大小") {
		t.Fatal("showed progress in quiet mode")
	}
	r.taps(id, 1, res.ThreadID)
	next := nextDispatch(t, r.to)
	if next.ThreadID != res.ThreadID || !strings.Contains(next.UserPrompt, "先发一版") {
		t.Fatalf("wrong answer: %+v", next)
	}
}
