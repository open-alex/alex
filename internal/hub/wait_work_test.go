package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// afterRig is the owner on his phone who has one piece of work begin once another is done.
type afterRig struct{ *choiceRig }

func newAfterRig(t *testing.T) *afterRig { t.Helper(); return &afterRig{newChoiceRig(t)} }

// request is the model doing what he asked of Alex in a turn that runs.
func (r *afterRig) request(at SendResult, args map[string]any) (map[string]any, string) {
	r.Helper()
	return calls(r.T, r.h, protocol.DispatchCommandParams{SessionID: at.SessionID}, "alex_owner_request", args)
}

func (r *afterRig) mustRequest(at SendResult, args map[string]any) map[string]any {
	r.Helper()
	out, refused := r.request(at, args)
	if refused != "" {
		r.Fatalf("%v was refused: %s", args, refused)
	}
	return out
}

// after says a sentence in a new conversation, which has it begin once the other one is
// done, and ends that turn.
func (r *afterRig) after(first domain.ThreadID, prompt, then string) SendResult {
	r.Helper()
	at := r.begins(prompt)
	r.mustRequest(at, map[string]any{"action": "wait", "until": "conversation", "thread_id": first, "then": then})
	r.finish(at)
	return at
}

func (r *afterRig) goal(prompt, goal string) (SendResult, domain.MissionID) {
	r.Helper()
	at := r.begins(prompt)
	return at, domain.MissionID(r.mustRequest(at, map[string]any{"action": "goal", "hold": true, "goal": goal})["mission_id"].(string))
}

// polls lets some time go by with Alex looking after what waits.
func (r *afterRig) polls(d time.Duration) {
	r.Helper()
	r.forward(d)
	r.h.tickControls(r.Context())
}

func (r *afterRig) control(at SendResult) store.MissionControl {
	r.Helper()
	c, err := r.h.store.Control(r.Context(), mustThread(r.T, r.h, at.ThreadID).MissionID)
	if err != nil {
		r.Fatal(err)
	}
	return c
}

// waits wants it to go on waiting, and what the owner reads of that.
func (r *afterRig) waits(at SendResult, says ...string) {
	r.Helper()
	r.polls(2 * time.Minute)
	if c := r.control(at); c.WaitID == "" || c.Asked {
		r.Fatalf("it waits no longer, or asks: %+v", c)
	}
	lanes, it := placed(r.T, r.h, inThread(at.ThreadID))
	if !slices.Equal(lanes, []string{"等条件"}) {
		r.Fatalf("shown in %v: %+v", lanes, it)
	}
	for _, s := range says {
		if !strings.Contains(it.Detail, s) {
			r.Errorf("he reads %q, want %q", it.Detail, s)
		}
	}
}

// begun wants it to have begun, in its own conversation and only once.
func (r *afterRig) begun(at SendResult, notice string, prompt ...string) SendResult {
	r.Helper()
	r.polls(2 * time.Minute)
	cmd := nextDispatch(r.T, r.to)
	if cmd.ThreadID != at.ThreadID {
		r.Fatalf("%s began instead of %s", cmd.ThreadID, at.ThreadID)
	}
	for _, s := range prompt {
		if !strings.Contains(cmd.UserPrompt, s) {
			r.Errorf("the model is not told %q: %s", s, cmd.UserPrompt)
		}
	}
	if !slices.ContainsFunc(messagesIn(r.T, r.h, at.ThreadID), func(m domain.Message) bool { return m.Content == notice }) {
		r.Errorf("he does not read %q", notice)
	}
	r.polls(2 * time.Minute)
	select {
	case more := <-r.to:
		r.Fatalf("began again: %q", more.UserPrompt)
	case <-time.After(50 * time.Millisecond):
	}
	return SendResult{ThreadID: cmd.ThreadID, SessionID: cmd.SessionID}
}

// asked wants him to be asked in the place of the one that waits, on the page and once.
func (r *afterRig) asked(at SendResult, says ...string) {
	r.Helper()
	r.polls(2 * time.Minute)
	lanes, it := placed(r.T, r.h, inThread(at.ThreadID))
	if !slices.Equal(lanes, []string{"等你"}) || r.control(at).WaitID == "" {
		r.Fatalf("shown in %v: %+v", lanes, it)
	}
	for _, s := range says {
		if !strings.Contains(it.Detail, s) {
			r.Errorf("he reads %q, want %q", it.Detail, s)
		}
	}
}

// waitOf is the wait of a conversation as the page gets it.
func (r *afterRig) waitOf(at SendResult) WaitInfo {
	r.Helper()
	for _, w := range board(r.T, r.h).Conditions {
		if w.Thread == at.ThreadID && w.State == "waiting" {
			return w
		}
	}
	r.Fatal("it does not wait")
	return WaitInfo{}
}

func (r *afterRig) confirms(mid domain.MissionID) {
	r.Helper()
	if w := r.web("POST", "/api/v1/missions/"+string(mid)+"/workspace", map[string]any{"revision": 1, "action": "complete", "checked": []int{}}); w.Code != http.StatusOK {
		r.Fatal(w.Code, w.Body)
	}
}

func TestWorkBeginsAfterAConversation(t *testing.T) {
	r := newAfterRig(t)
	first := r.begins("依赖升级")
	next := r.begins("等依赖升级完再发新版")
	out := r.mustRequest(next, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "then": "发新版"})
	want := "在等[《依赖升级》](/c/" + string(first.ThreadID) + ")那条做完，做完就开始这一件。它要是没做成，我会来问你。"
	if got := out["receipt"].(string); !strings.HasPrefix(got, want) || !strings.Contains(got, "发新版") || strings.Contains(got, "60 秒") {
		t.Fatalf("receipt: %s", got)
	}
	if mustThread(t, r.h, first.ThreadID).MissionID != "" {
		t.Fatal("it became a goal because something waits for it")
	}
	r.finish(next)
	r.waits(next, "在等《依赖升级》那条做完")
	if _, it := placed(t, r.h, inThread(first.ThreadID)); len(it.Holds) != 1 || !strings.Contains(it.Holds[0], "发新版") {
		t.Fatalf("the first one does not say what waits for it: %+v", it)
	}

	// What he adds to it meanwhile counts too: the latest turn is what has to be done.
	r.finish(first)
	again := r.say(first.ThreadID, "把说明也补上")
	r.opened(again)
	r.waits(next)
	r.finish(again)
	at := r.begun(next, "《依赖升级》那条做完了，现在开始这一件。", "发新版", "《依赖升级》", string(first.ThreadID), "alex_thread_list")
	r.finish(at)
	if w := r.control(next).WaitID; w != "" {
		t.Fatalf("still waits: %s", w)
	}
}

// What he adds to work that hears nothing while it runs is the next turn there, and has to
// be done as well.
func TestWorkWaitsForWhatIsInLine(t *testing.T) {
	h, mac, _ := feishuDesk(t)
	first := chat(t, h, "依赖升级", map[string]string{"harness": "cc"})
	one := mac.dispatched(1)
	next := chat(t, h, "等依赖升级那条做完再发新版", nil)
	cmd := mac.dispatched(2)
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "then": "发新版"})
	mac.done(cmd)
	if more := tell(t, h, first.ThreadID, "做完再跑一遍回归", nil); !more.Held {
		t.Fatalf("%+v", more)
	}
	still := func(when string) {
		t.Helper()
		h.tickControls(t.Context())
		if c := controlOf(t, h, next.ThreadID); c.WaitID == "" || c.Asked {
			t.Fatalf("%s: %+v", when, c)
		}
	}
	still("while it runs")
	mac.done(one)
	two := mac.dispatched(3)
	still("while what was in line runs")
	mac.done(two)
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), first.ThreadID) }, "the last turn to end")
	// What has not gone out yet, although nothing runs, is in line as well.
	kept := store.Followup{ID: "flw_test", ThreadID: first.ThreadID, Text: "再看一眼", Status: store.FollowupHeld, At: h.now(), Request: pack(SendRequest{ThreadID: first.ThreadID, NodeName: "away"})}
	if err := h.store.AddFollowup(t.Context(), kept); err != nil {
		t.Fatal(err)
	}
	still("while something has not gone out")
	kept.Status = store.FollowupDropped
	if ok, err := h.store.MoveFollowup(t.Context(), kept, store.FollowupHeld); err != nil || !ok {
		t.Fatal(ok, err)
	}
	h.tickControls(t.Context())
	if on := mac.dispatched(4); on.ThreadID != next.ThreadID {
		t.Fatalf("%+v", on)
	}
}

func TestWorkDoesNotBeginAfterWhatWasNotDone(t *testing.T) {
	for name, tc := range map[string]struct {
		ends func(r *afterRig, at SendResult)
		says string
	}{
		"失败":   {func(r *afterRig, at SendResult) { r.fail(at, domain.ErrAPI5xx, "503") }, "《依赖升级》没做完：模型服务出错"},
		"额度用完": {func(r *afterRig, at SendResult) { r.fail(at, domain.ErrRateLimit, "429") }, "《依赖升级》没做完："},
		"停下": {func(r *afterRig, at SendResult) {
			mustStop(r.T, r.h, at.ThreadID, "")
			r.fail(at, domain.ErrProtocol, "signal: killed")
		}, "《依赖升级》被停下了，没做完"},
		"断开": {func(r *afterRig, at SendResult) {
			sess, err := r.h.store.GetSession(r.Context(), at.SessionID)
			if err != nil || !r.h.reconcileSingleOrphan(r.Context(), sess, orphanLost) {
				r.Fatal(err)
			}
		}, "《依赖升级》断开了，不知道做完没有"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, when := range []string{"登记以后", "登记以前"} {
				t.Run(when, func(t *testing.T) {
					r := newAfterRig(t)
					first := r.begins("依赖升级")
					if when == "登记以后" {
						next := r.after(first.ThreadID, "等依赖升级那条做完再发新版", "发新版")
						tc.ends(r, first)
						r.asked(next, tc.says, "这一件在等它，还没开始")
						if _, it := placed(t, r.h, inThread(next.ThreadID)); strings.Contains(it.Detail, "没有新进展") {
							t.Errorf("he reads %q", it.Detail)
						}
						// He has the first one go on. The next one asks no more and begins by itself.
						again := r.say(first.ThreadID, "接着做")
						r.opened(again)
						r.waits(next)
						r.finish(again)
						r.begun(next, "《依赖升级》那条做完了，现在开始这一件。")
						return
					}
					tc.ends(r, first)
					next := r.begins("等依赖升级那条做完再发新版")
					got := r.mustRequest(next, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "then": "发新版"})["receipt"].(string)
					if !strings.Contains(got, tc.says) || !strings.Contains(got, "让它接着做，它做完这一件就开始") {
						t.Fatalf("receipt: %s", got)
					}
					r.finish(next)
					r.waits(next, tc.says) // he has just been told, so nothing asks him again
				})
			}
		})
	}
}

// Who asked for it in Feishu is asked there, once, and can say there what is to be done.
func TestTheOwnerHearsThatTheFirstOneBroke(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	setTestNow(h, time.Now())
	first := chat(t, h, "依赖升级", nil)
	one := mac.dispatched(1)
	tellFeishu(t, h, "om_1", "/new 等依赖升级那条做完再发新版")
	cmd := mac.dispatched(2)
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "then": "发新版"})
	mac.done(cmd)
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), cmd.ThreadID) }, "the turn to end")
	mac.fails(one, domain.ErrNotRun, "exit 1")
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), first.ThreadID) }, "the first one to break off")
	for range 3 {
		setTestNow(h, h.now().Add(2*time.Minute))
		h.tickControls(t.Context())
		if _, err := h.DrainOutboxOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if n := sentToFeishu(mock, "《依赖升级》没做完", "这一件在等它，还没开始", "让它接着做"); n != 1 {
		t.Fatalf("asked %d times in Feishu", n)
	}
	tellFeishu(t, h, "om_2", "不等了，现在就开始")
	answer := mac.dispatched(3)
	if c := controlOf(t, h, cmd.ThreadID); answer.ThreadID != cmd.ThreadID || c.WaitID != "" || !strings.Contains(answer.UserPrompt, "《依赖升级》那条做完") {
		t.Fatalf("%+v %q", c, answer.UserPrompt)
	}
}

// A question to the owner is no result, and he has it already.
func TestWorkWaitsForWhatTheFirstOneAsks(t *testing.T) {
	r := newAfterRig(t)
	first := r.begins("依赖升级")
	next := r.after(first.ThreadID, "等依赖升级那条做完再发新版", "发新版")
	id := r.asks(first)
	r.waits(next, "《依赖升级》在等你选一个做法")
	for range 10 {
		r.polls(time.Hour)
	}
	r.waits(next)
	r.picked(id, 1)
	on := nextDispatch(t, r.to)
	r.waits(next)
	r.finish(SendResult{ThreadID: on.ThreadID, SessionID: on.SessionID})
	r.begun(next, "《依赖升级》那条做完了，现在开始这一件。")
}

func TestWorkWaitsThroughTheNight(t *testing.T) {
	r := newAfterRig(t)
	first := r.begins("依赖升级")
	next := r.after(first.ThreadID, "等依赖升级那条做完再发新版", "发新版")
	for range 11 {
		r.polls(50 * time.Minute)
		r.restart()
	}
	r.waits(next, "在等《依赖升级》那条做完")
	r.finish(first)
	r.restart()
	r.begun(next, "《依赖升级》那条做完了，现在开始这一件。")
}

// A goal that only waits for his word has the next one begin. Both he and the model are
// told that he has not confirmed it.
func TestWorkBeginsBeforeTheOwnerConfirms(t *testing.T) {
	notice := "《依赖升级》那条做完了，你还没确认，现在开始这一件。"
	prompt := []string{"发新版", "《依赖升级》", "本人还没确认", "alex_thread_list", "先"}
	t.Run("只有回答", func(t *testing.T) {
		r := newAfterRig(t)
		first, mid := r.goal("依赖升级，你负责到底", "依赖升级")
		next := r.begins("等依赖升级那条做完再发新版")
		out := r.mustRequest(next, map[string]any{"action": "wait", "until": "mission", "mission_id": mid, "then": "发新版"})
		want := "在等[《依赖升级》](/missions/" + string(mid) + ")那条做完，做完就开始这一件，不用等你确认。它要是没做成，我会来问你。"
		if got := out["receipt"].(string); !strings.HasPrefix(got, want) {
			t.Fatalf("receipt: %s", got)
		}
		r.finish(next)
		r.waits(next, "在等《依赖升级》那条做完")
		r.finish(first)
		r.begun(next, notice, append(prompt, string(mid), string(first.ThreadID))...)
		if m, _, err := r.h.store.GetMission(t.Context(), mid); err != nil || m.Status != domain.MissionActive {
			t.Fatalf("closed without him: %+v %v", m, err)
		}
	})
	t.Run("检查过，提交了", func(t *testing.T) {
		h, cmds := ownerSite(t)
		newOnWeb(viaDomain)(t, h, "", "登录页你盯到上线")
		one := nextDispatch(t, cmds)
		mid := domain.MissionID(asks(t, h, one, map[string]any{"action": "goal", "hold": true, "goal": "登录页上线"})["mission_id"].(string))
		edited(t, h, one, "b", "c")
		_, cmd, _ := waits(t, h, cmds, "登录页做完再发新版", map[string]any{"until": "mission", "mission_id": mid, "then": "发新版"})
		finishReply(t, h, cmd)
		h.tickControls(t.Context())
		if c := controlOf(t, h, cmd.ThreadID); c.WaitID == "" || c.Asked {
			t.Fatalf("began before it was checked: %+v", c)
		}
		passes(t, h, mid)
		waitsForWord(t, h, mid, "提交以后")
		h.tickControls(t.Context())
		if on := nextDispatch(t, cmds); on.ThreadID != cmd.ThreadID || !strings.Contains(on.UserPrompt, "本人还没确认") {
			t.Fatalf("%+v", on)
		}
	})
	t.Run("他说等我确认以后", func(t *testing.T) {
		r := newAfterRig(t)
		first, mid := r.goal("依赖升级，你负责到底", "依赖升级")
		next := r.begins("等我确认依赖升级做完以后再发新版")
		out := r.mustRequest(next, map[string]any{"action": "wait", "until": "mission", "mission_id": mid, "confirmed": true, "then": "发新版"})
		want := "在等你确认[《依赖升级》](/missions/" + string(mid) + ")做完，你确认了就开始这一件。"
		if got := out["receipt"].(string); !strings.HasPrefix(got, want) {
			t.Fatalf("receipt: %s", got)
		}
		r.finish(next)
		r.finish(first)
		r.waits(next, "在等你确认《依赖升级》做完")
		if lanes, it := placed(t, r.h, ofMission(mid)); !slices.Equal(lanes, []string{"等你"}) || it.Phase != "confirm" {
			t.Fatalf("he is not asked to confirm it: %v %+v", lanes, it)
		}
		if w := r.web("POST", "/api/v1/missions/"+string(mid)+"/workspace", map[string]any{"revision": 1, "action": "complete", "checked": []int{}}); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
		r.begun(next, "你确认《依赖升级》做完了，现在开始这一件。", "发新版")
	})
	t.Run("升级以前登记的", func(t *testing.T) {
		r := newAfterRig(t)
		first, mid := r.goal("依赖升级，你负责到底", "依赖升级")
		next, own := r.goal("发新版，你负责到底", "发新版")
		r.finish(next)
		r.polls(time.Minute)
		if w := r.web("POST", "/api/v1/missions/"+string(own)+"/wait", map[string]any{"kind": "mission", "mission_id": mid, "instruction": "发新版"}); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
		r.finish(first)
		r.waits(next)
	})
}

// What was changed and is not committed, or lies in a copy, is for him to look at first.
func TestWorkWaitsForWhatHeHasToLookAt(t *testing.T) {
	t.Run("没提交", func(t *testing.T) {
		h, cmds := ownerSite(t)
		tid, _ := failsForGood(t, h, cmds, newOnWeb(viaDomain))
		_, cmd, receipt := waits(t, h, cmds, "那处小修做完再发新版", map[string]any{"until": "conversation", "thread_id": tid, "then": "发新版"})
		finishReply(t, h, cmd)
		for range 5 {
			setTestNow(h, h.now().Add(time.Hour))
			h.tickControls(t.Context())
		}
		if c := controlOf(t, h, cmd.ThreadID); c.WaitID == "" || c.Asked {
			t.Fatalf("%s %+v", receipt, c)
		}
		if _, it := placed(t, h, inThread(cmd.ThreadID)); !strings.Contains(it.Detail, "改动还没提交，在等你看") {
			t.Fatalf("he reads %q", it.Detail)
		}
	})
	t.Run("在副本里", func(t *testing.T) {
		r := newCopyRig(t)
		other, _ := r.say("整理台账", nil)
		first, req := r.say("写周报", nil)
		r.put(req.CWD, "weekly.md", "一\n")
		r.ends(first)
		r.ends(other)
		row := r.untilWorkspace(first, "weekly.md")
		if w := webCall(t, r.h, http.MethodPost, "/api/v1/progress/seen", map[string]string{"message_id": row.Message}, nil); w.Code != 200 {
			t.Fatal(w.Code)
		}
		var q waitRequest
		if err := json.Unmarshal([]byte(`{"kind":"thread","after_thread_id":"`+first.ThreadID+`"}`), &q); err != nil {
			t.Fatal(err)
		}
		if s := r.h.checkCondition(t.Context(), "", store.MissionControl{}, q); s.ready || !strings.Contains(s.note, "改动还在副本里") {
			t.Fatalf("%+v", s)
		}
		r.calls(first, http.MethodPost, "merge", map[string]any{}, http.StatusOK, `"merged":true`)
		r.untilItIsGone(first)
		if s := r.h.checkCondition(t.Context(), "", store.MissionControl{}, q); !s.ready {
			t.Fatalf("%+v", s)
		}
	})
}

func TestWorkThatIsDoneAlreadyIsNotWaitedFor(t *testing.T) {
	r := newAfterRig(t)
	first := r.begins("依赖升级")
	r.finish(first)
	goal, mid := r.goal("清理日志，你负责到底", "清理日志")
	r.finish(goal)
	r.polls(time.Minute)
	for _, tc := range []struct {
		args          map[string]any
		receipt, note string
	}{
		{map[string]any{"until": "conversation", "thread_id": first.ThreadID}, "[《依赖升级》](/c/" + string(first.ThreadID) + ")那条已经做完了，不用等，现在就开始。", "这一轮就"},
		{map[string]any{"until": "mission", "mission_id": mid}, "[《清理日志》](/missions/" + string(mid) + ")那条已经做完了，你还没确认。不用等，现在就开始。", "本人还没确认"},
	} {
		next := r.begins("那条做完再发新版")
		tc.args["action"], tc.args["then"] = "wait", "发新版"
		out := r.mustRequest(next, tc.args)
		if out["receipt"] != tc.receipt || !strings.Contains(out["note"].(string), tc.note) || out["wait_id"] != nil {
			t.Fatalf("%v", out)
		}
		if th := mustThread(t, r.h, next.ThreadID); th.MissionID != "" {
			t.Fatal("made a goal for nothing")
		}
		// Of two that he named, the other can still be waited for.
		other := r.begins("跑一遍回归")
		r.mustRequest(next, map[string]any{"action": "wait", "until": "conversation", "thread_id": other.ThreadID, "then": "发新版"})
		r.mustRequest(next, map[string]any{"action": "cancel_wait"})
		r.finish(next)
		r.finish(other)
	}
	// On the page of a goal it is chosen by hand, and no turn runs there that could go on.
	next, own := r.goal("发新版，你负责到底", "发新版")
	r.finish(next)
	r.polls(time.Minute)
	w := r.web("POST", "/api/v1/missions/"+string(own)+"/wait", map[string]any{"kind": "mission", "mission_id": mid, "early": true, "instruction": "发新版"})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "那条已经做完了，你还没确认。不用等，现在就开始。") {
		t.Fatal(w.Code, w.Body)
	}
	r.begun(next, "《清理日志》那条做完了，你还没确认，现在开始这一件。", "发新版", "本人还没确认")
}

func TestWhatCannotBeWaitedFor(t *testing.T) {
	r := newAfterRig(t)
	refused := func(at SendResult, args map[string]any, want string) {
		t.Helper()
		args["action"], args["then"] = "wait", "接着做"
		if _, why := r.request(at, args); !strings.Contains(why, want) {
			t.Fatalf("%q, want %q", why, want)
		}
		if at.ThreadID != "" && mustThread(t, r.h, at.ThreadID).MissionID != "" && r.control(at).WaitID != "" {
			t.Fatal("registered all the same")
		}
	}
	a := r.begins("依赖升级")
	refused(a, map[string]any{"until": "conversation", "thread_id": a.ThreadID}, "不能等它自己")
	refused(a, map[string]any{"until": "conversation", "thread_id": "thr_gone"}, "没有找到")
	refused(a, map[string]any{"until": "conversation"}, "thread_id")

	// Two that would wait for each other, and three in a ring of conversations and goals.
	b := r.after(a.ThreadID, "等依赖升级做完再发新版", "发新版")
	refused(a, map[string]any{"until": "conversation", "thread_id": b.ThreadID}, "互相等")
	c := r.begins("发新版以后写公告")
	r.mustRequest(c, map[string]any{"action": "wait", "until": "mission", "mission_id": mustThread(t, r.h, b.ThreadID).MissionID, "then": "写公告"})
	refused(a, map[string]any{"until": "conversation", "thread_id": c.ThreadID}, "互相等")
	refused(a, map[string]any{"until": "mission", "mission_id": mustThread(t, r.h, c.ThreadID).MissionID}, "互相等")

	d := r.begins("旧的那条")
	r.finish(d)
	if w := r.web("PATCH", "/api/v1/threads/"+string(d.ThreadID), map[string]any{"archived": true}); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	refused(a, map[string]any{"until": "conversation", "thread_id": d.ThreadID}, "已经归档")
}

// He said that he looks at it first, or that it has to be deployed. Of a conversation
// without a goal nothing here ever tells that, so he hears that it is not registered.
func TestAConversationHasNothingToConfirm(t *testing.T) {
	for _, until := range []string{"conversation", "mission"} {
		for said, says := range map[string]string{"confirmed": "看过以后", "released": "部署好以后"} {
			t.Run(until+" "+said, func(t *testing.T) {
				r := newAfterRig(t)
				first := r.begins("依赖升级")
				next := r.begins("等我看过依赖升级那条再发新版")
				_, refused := r.request(next, map[string]any{"action": "wait", "until": until, "thread_id": first.ThreadID, said: true, "then": "发新版"})
				for _, want := range []string{"没有登记", "《依赖升级》", says, "说一声"} {
					if !strings.Contains(refused, want) {
						t.Errorf("%q, want %q", refused, want)
					}
				}
				r.finish(next)
				r.finish(first)
				r.polls(2 * time.Minute)
				r.nothingElse()
			})
		}
	}
	// What Alex opened itself for one change ends with the checks of that, without him.
	t.Run("Alex 为一处改动开的", func(t *testing.T) {
		h, cmds := ownerSite(t)
		first := newOnWeb(viaDomain)(t, h, "", "把登录页的错别字改掉").ThreadID
		edited(t, h, nextDispatch(t, cmds), "b", "c")
		mid := mustThread(t, h, first).MissionID
		if mid == "" {
			t.Fatal("no goal was opened for the change")
		}
		newOnWeb(viaDomain)(t, h, "", "等我看过登录页那条再发新版")
		cmd := nextDispatch(t, cmds)
		for _, args := range []map[string]any{{"until": "conversation", "thread_id": first}, {"until": "mission", "mission_id": mid}, {"until": "mission", "mission_id": mid, "released": true}} {
			args["action"], args["confirmed"], args["then"] = "wait", true, "发新版"
			if out, refused := calls(t, h, cmd, "alex_owner_request", args); !strings.Contains(refused, "没有可以确认的事项") {
				t.Errorf("%v: %q %v", args, refused, out)
			}
		}
		own := asks(t, h, cmd, map[string]any{"action": "goal", "goal": "发新版"})["mission_id"].(string)
		finishReply(t, h, cmd)
		if w := webCall(t, h, "POST", "/api/v1/missions/"+own+"/wait", map[string]any{"kind": "mission", "mission_id": mid, "early": false, "instruction": "发新版"}, viaDomain); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "没有可以确认的事项") {
			t.Error(w.Code, w.Body)
		}
	})
	t.Run("已经确认过的", func(t *testing.T) {
		r := newAfterRig(t)
		first, mid := r.goal("依赖升级，你负责到底", "依赖升级")
		r.finish(first)
		r.confirms(mid)
		next := r.begins("等我确认依赖升级那条以后再发新版")
		out := r.mustRequest(next, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "confirmed": true, "then": "发新版"})
		if got := out["receipt"].(string); !strings.Contains(got, "那条已经做完了，不用等，现在就开始。") {
			t.Fatal(got)
		}
	})
	t.Run("说过做完了，又在做别的", func(t *testing.T) { // his word was on something else
		r := newAfterRig(t)
		first, mid := r.goal("依赖升级，你负责到底", "依赖升级")
		r.finish(first)
		all := []int{}
		c := r.control(first)
		if err := r.h.store.ChangeMission(r.Context(), mid, store.MissionChange{Action: "complete", Checked: &all, Revision: 1, Word: &store.Word{Thread: first.ThreadID, Generation: c.Generation}}); err != nil {
			t.Fatal(err)
		}
		r.opened(r.say(first.ThreadID, "再把锁文件也升一下"))
		next := r.begins("等我确认依赖升级那条以后再发新版")
		if out, refused := r.request(next, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "confirmed": true, "then": "发新版"}); !strings.Contains(refused, "没有可以确认的事项") {
			t.Errorf("%q %v", refused, out)
		}
	})
	// By the button it is opened again with his next words, so it is there to confirm.
	// What he confirmed before does not count for that.
	t.Run("按过确认，又接着说", func(t *testing.T) {
		r := newAfterRig(t)
		first, mid := r.goal("依赖升级，你负责到底", "依赖升级")
		r.finish(first)
		r.confirms(mid)
		more := r.say(first.ThreadID, "再把锁文件也升一下")
		r.opened(more)
		next := r.begins("等我确认依赖升级那条以后再发新版")
		out := r.mustRequest(next, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "confirmed": true, "then": "发新版"})
		if got, want := out["receipt"].(string), "在等你确认[《依赖升级》](/missions/"+string(mid)+")做完，你确认了就开始这一件。"; !strings.HasPrefix(got, want) {
			t.Fatalf("%q, want %q", got, want)
		}
		r.finish(next)
		r.waits(next, "《依赖升级》")
		r.finish(more)
		r.waits(next, "在等你确认《依赖升级》做完")
		r.confirms(mid)
		r.polls(2 * time.Minute)
		if cmd := nextDispatch(t, r.to); cmd.ThreadID != next.ThreadID || !strings.Contains(cmd.UserPrompt, "发新版") {
			t.Errorf("%s began: %q", cmd.ThreadID, cmd.UserPrompt)
		}
	})
}

// It asked him something and he left that, so it is not done. He is told once.
func TestWorkDoesNotBeginOnAQuestionHeLeft(t *testing.T) {
	for name, tc := range map[string]struct {
		leaves func(r *afterRig, first SendResult, id string)
		says   string
	}{
		"先放着": {func(r *afterRig, _ SendResult, id string) {
			if w := r.web("POST", "/api/v1/choices/"+id+"/dismiss", nil); w.Code != http.StatusOK {
				r.Fatal(w.Code, w.Body)
			}
		}, "《依赖升级》问你的问题先放着了，没做完"},
		"停下": {func(r *afterRig, first SendResult, _ string) { mustStop(r.T, r.h, first.ThreadID, "") }, "《依赖升级》被停下了，没做完"},
		"归档又恢复": {func(r *afterRig, first SendResult, _ string) {
			for _, away := range []bool{true, false} {
				if w := r.web("PATCH", "/api/v1/threads/"+string(first.ThreadID), map[string]any{"archived": away}); w.Code != http.StatusOK {
					r.Fatal(w.Code, w.Body)
				}
				r.polls(time.Minute)
			}
		}, "《依赖升级》问你的问题还没答，没做完"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAfterRig(t)
			first := r.begins("依赖升级")
			next := r.after(first.ThreadID, "等依赖升级那条做完再发新版", "发新版")
			mustSteer(t, r.h, r.say(first.ThreadID, "顺便把锁文件也升了"))
			id := r.asks(first)
			r.waits(next, "《依赖升级》在等你选一个做法")
			tc.leaves(r, first, id)
			for range 3 {
				r.asked(next, tc.says, "这一件在等它，还没开始")
				r.nothingElse()
			}
			if got := r.waitOf(next).Way; got != "让它接着做，它做完这一件就开始。" {
				t.Errorf("he reads %q", got)
			}
			again := r.say(first.ThreadID, "先发一版")
			r.opened(again)
			r.waits(next)
			r.finish(again)
			r.begun(next, "《依赖升级》那条做完了，现在开始这一件。")
		})
	}
}

// The one that asked had been begun by Alex, once its own turn came, and not by a sentence of his.
func TestWorkDoesNotBeginOnAQuestionOfWhatAlexBegan(t *testing.T) {
	r := newAfterRig(t)
	tests := r.begins("跑一遍回归")
	first := r.after(tests.ThreadID, "等回归做完再升依赖", "依赖升级")
	next := r.after(first.ThreadID, "依赖升级做完再发新版", "发新版")
	r.finish(tests)
	at := r.begun(first, "《跑一遍回归》那条做完了，现在开始这一件。")
	r.device(at, protocol.EventSessionStarted, map[string]any{"cli_session_ref": "native-1", "checkpoint_ready": true})
	id := r.asks(at)
	r.waits(next, "在等你选一个做法")
	if w := r.web("POST", "/api/v1/choices/"+id+"/dismiss", nil); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	r.asked(next, "问你的问题先放着了，没做完")
	r.nothingElse()
}

// A laptop that naps all night is no reason to ask him anything.
func TestWorkWaitsForADeviceThatNaps(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	setTestNow(h, time.Now())
	first := chat(t, h, "依赖升级", nil)
	one := mac.dispatched(1)
	tellFeishu(t, h, "om_1", "/new 等依赖升级那条做完再发新版")
	cmd := mac.dispatched(2)
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "then": "发新版"})
	mac.done(cmd)
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), cmd.ThreadID) }, "the turn to end")
	device := h.nodes.conn(mac.id)
	for range 3 {
		h.nodes.detachConn(mac.id, device)
		for range 9 {
			setTestNow(h, h.now().Add(10*time.Minute))
			h.tickControls(t.Context())
		}
		if _, err := h.DrainOutboxOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		lanes, it := placed(t, h, inThread(cmd.ThreadID))
		if !slices.Equal(lanes, []string{"等条件"}) || !strings.Contains(it.Detail, "《依赖升级》没有进展：") || !strings.Contains(it.Detail, "不在线") {
			t.Fatalf("%v %q", lanes, it.Detail)
		}
		if n := sentToFeishu(mock, "还没满足"); n != 0 {
			t.Fatalf("asked %d times in Feishu", n)
		}
		h.nodes.attachConn(mac.id, device)
		setTestNow(h, h.now().Add(time.Minute))
		h.tickControls(t.Context())
	}
	mac.done(one)
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), first.ThreadID) }, "the first one to be done")
	h.tickControls(t.Context())
	if on := mac.dispatched(3); on.ThreadID != cmd.ThreadID {
		t.Fatalf("%+v", on)
	}
}

// His word that a goal is done counts for its conversation as well, however the last turn
// there ended. What he says there afterwards is judged by itself.
func TestWorkBeginsOnceHeConfirmsWhatBrokeOff(t *testing.T) {
	r := newAfterRig(t)
	first, mid := r.goal("依赖升级", "依赖升级")
	next := r.after(first.ThreadID, "等依赖升级那条做完再发新版", "发新版")
	r.fail(first, domain.ErrAPI5xx, "503")
	r.asked(next, "《依赖升级》没做完")
	r.confirms(mid)
	on := r.begun(next, "你确认《依赖升级》做完了，现在开始这一件。", "本人已经确认")
	r.finish(on)

	more := r.say(first.ThreadID, "再把锁文件也升一下")
	r.opened(more)
	third := r.after(first.ThreadID, "等依赖升级那条做完再写公告", "写公告")
	r.waits(third)
	r.fail(more, domain.ErrAPI5xx, "503")
	r.asked(third, "《依赖升级》没做完")
}

// What else is not done yet, or cannot begin yet.
func TestWorkWaitsForAllOfIt(t *testing.T) {
	t.Run("还没部署", func(t *testing.T) {
		r := newAfterRig(t)
		first, mid := r.goal("依赖升级，你负责到底", "依赖升级")
		next := r.begins("等依赖升级部署好再写公告")
		out := r.mustRequest(next, map[string]any{"action": "wait", "until": "mission", "mission_id": mid, "released": true, "then": "写公告"})
		if got := out["receipt"].(string); !strings.Contains(got, "部署好，部署好就开始这一件") {
			t.Fatal(got)
		}
		r.finish(next)
		r.finish(first)
		r.waits(next, "在等《依赖升级》部署好", "《依赖升级》还没有部署")
		r.nothingElse()
	})
	t.Run("子任务没完", func(t *testing.T) {
		r := newAfterRig(t)
		first, mid := r.goal("依赖升级", "依赖升级")
		todo, err := r.h.store.CreateTask(t.Context(), domain.Task{MissionID: mid, Title: "跑一遍回归", Status: domain.TaskPending})
		if err != nil {
			t.Fatal(err)
		}
		next := r.after(first.ThreadID, "等依赖升级那条做完再发新版", "发新版")
		r.finish(first)
		r.waits(next, "《依赖升级》还有 1 个子任务没完成")
		r.nothingElse()
		if err = r.h.store.UpdateTaskReport(t.Context(), todo.ID, domain.TaskDone, "通过", ""); err != nil {
			t.Fatal(err)
		}
		r.begun(next, "《依赖升级》那条做完了，你还没确认，现在开始这一件。")
	})
	t.Run("接到终端里", func(t *testing.T) {
		r := newAfterRig(t)
		first := r.begins("依赖升级")
		next := r.after(first.ThreadID, "等依赖升级那条做完再发新版", "发新版")
		r.finish(first)
		inTerminal(t, r.h, protocol.DispatchCommandParams{SessionID: first.SessionID}, nil)
		r.waits(next, "《依赖升级》接到终端里了，交回来才接着算")
		r.nothingElse()
	})
	t.Run("后一件自己还在忙", func(t *testing.T) {
		r := newAfterRig(t)
		first := r.begins("依赖升级")
		next := r.after(first.ThreadID, "等依赖升级那条做完再发新版", "发新版")
		word := r.say(next.ThreadID, "顺便看一眼发布清单")
		r.opened(word)
		r.finish(first)
		r.polls(2 * time.Minute)
		r.nothingElse()
		if c := r.control(next); c.WaitID == "" || c.Asked {
			t.Fatalf("%+v", c)
		}
		r.finish(word)
		r.begun(next, "《依赖升级》那条做完了，现在开始这一件。")
	})
}

// The one that is waited for is put away meanwhile.
func TestWorkAsksWhenTheFirstOneIsPutAway(t *testing.T) {
	r := newAfterRig(t)
	first := r.begins("依赖升级")
	next := r.after(first.ThreadID, "等依赖升级那条做完再发新版", "发新版")
	r.asks(first)
	if w := r.web("PATCH", "/api/v1/threads/"+string(first.ThreadID), map[string]any{"archived": true}); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	r.asked(next, "《依赖升级》已经归档")
}

// More time needs no hour of the clock: he only wants it to go on waiting.
func TestWaitForWorkGoesOnInWords(t *testing.T) {
	r := newAfterRig(t)
	first := r.begins("依赖升级")
	next := r.after(first.ThreadID, "等依赖升级那条做完再发新版", "发新版")
	r.fail(first, domain.ErrAPI5xx, "503")
	r.asked(next, "没做完")
	again := r.say(first.ThreadID, "接着做")
	r.opened(again)
	word := r.say(next.ThreadID, "我让它接着做了，继续等")
	r.opened(word)
	r.mustRequest(word, map[string]any{"action": "extend_wait"})
	r.finish(word)
	r.waits(next, "在等《依赖升级》那条做完")
	r.finish(again)
	r.begun(next, "《依赖升级》那条做完了，现在开始这一件。")
}

func TestWaitForWorkInEnglish(t *testing.T) {
	say.Use("en")
	t.Cleanup(func() { say.Use("") })
	r := newAfterRig(t)
	first := r.begins("Upgrade dependencies")
	next := r.begins("Release once that one is done")
	got := r.mustRequest(next, map[string]any{"action": "wait", "until": "conversation", "thread_id": first.ThreadID, "then": "Release"})["receipt"].(string)
	if want := "Waiting for [“Upgrade dependencies”](/c/" + string(first.ThreadID) + ") to be done; this starts right after. If it does not work out, I will ask you."; !strings.HasPrefix(got, want) {
		t.Fatal(got)
	}
	r.finish(next)
	r.waits(next, "Waiting for “Upgrade dependencies” to be done")
	r.finish(first)
	r.begun(next, "“Upgrade dependencies” is done, starting this now.")
}
