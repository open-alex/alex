package hub

import (
	"cmp"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// tierDesk is where the cases below speak. One device counts the turns.
type tierDesk struct {
	*testing.T
	h    *Hub
	mac  *stopDevice
	d    *decider
	made int // conversations
	seen int // turns
}

func newTierDesk(t *testing.T) *tierDesk {
	t.Helper()
	h, mac := hostedDesk(t)
	onlyThese(t, h, domain.HarnessCC, domain.HarnessFake)
	return &tierDesk{T: t, h: h, mac: mac, d: sorted(t, h)}
}

func (w *tierDesk) next() protocol.DispatchCommandParams {
	w.Helper()
	w.seen++
	return w.mac.dispatched(w.seen)
}

// A limit event may start the next executor or save a wake-up before
// NodeHub.take acknowledges the sequence. Wait on the wire instead of
// polling the entire device catalog while the Hub is processing the event.
func (w *tierDesk) limitEvent(cmd protocol.DispatchCommandParams, payload map[string]any) {
	w.Helper()
	d := w.mac
	d.mu.Lock()
	seen := len(d.got)
	d.mu.Unlock()
	start := time.Now()
	seq := d.emit(cmd.SessionID, protocol.EventSessionError, ending(cmd, payload))
	var confirmed int64
	var replay bool
	for {
		d.mu.Lock()
		arrived := slices.Clone(d.got[seen:])
		seen = len(d.got)
		d.mu.Unlock()
		for _, msg := range arrived {
			if msg.ID == "again" {
				replay = true
			}
			if msg.Method == protocol.MethodAckEvents {
				var ack protocol.AckEventsParams
				if err := json.Unmarshal(msg.Params, &ack); err != nil {
					w.Fatalf("invalid event ack for %s session %s seq %d: %v", cmd.CommandID, cmd.SessionID, seq, err)
				}
				confirmed = max(confirmed, ack.UpToSeq)
			}
		}
		if confirmed >= seq || time.Since(start) >= 10*time.Second {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	// An acknowledgement alone is not proof the sequence was committed.
	n, err := w.h.store.GetNode(w.Context(), d.id)
	if err != nil || confirmed < seq || n.LastHubEventSeq < seq {
		w.Fatalf("limit event %v on %s after %s: command=%s session=%s seq=%d ack=%d stored=%d replay=%t err=%v",
			payload["error_class"], d.id, time.Since(start), cmd.CommandID, cmd.SessionID, seq, confirmed, n.LastHubEventSeq, replay, err)
	}
}

// quiet checks that nothing goes out that the case does not know of.
func (w *tierDesk) quiet() {
	w.Helper()
	if n := w.mac.count(protocol.MethodDispatchCommand); n != w.seen {
		w.Fatalf("%d turns reached the device, want %d", n, w.seen)
	}
}

// conversation begins one that works in this tier, and is done with its first turn.
func (w *tierDesk) conversation(tier domain.PermissionMode) (domain.ThreadID, string) {
	w.Helper()
	w.made++
	title := fmt.Sprintf("整理第 %d 份值班手册", w.made)
	id := chat(w.T, w.h, title, map[string]string{"harness": "", "tier": "workhorse", "permission_mode": string(lesser(tier, domain.PermAuto))}).ThreadID
	w.mac.done(w.next())
	if tier == domain.PermBypass { // choose this after it has joined the default hosted project
		tell(w.T, w.h, id, "放开做", picks(tier))
		w.mac.done(w.next())
	}
	wantTier(w.T, w.h, id, string(tier))
	return id, title
}

// runs has a turn begin there that goes by the conversation.
func (w *tierDesk) runs(id domain.ThreadID) protocol.DispatchCommandParams {
	w.Helper()
	tell(w.T, w.h, id, "先核对名单", nil)
	return w.begun()
}

// begun has the next turn begin.
func (w *tierDesk) begun() protocol.DispatchCommandParams {
	w.Helper()
	cmd := w.next()
	w.mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "native-" + string(cmd.SessionID)})
	return cmd
}

func (w *tierDesk) home(words string, tier domain.PermissionMode) SendResult {
	w.Helper()
	more := map[string]string{}
	if tier != "" {
		more["permission_mode"] = string(tier)
	}
	return atHome(w.T, w.h, words, more)
}

func (w *tierDesk) commandLine(words string, id domain.ThreadID, tier domain.PermissionMode) {
	w.Helper()
	w.program("/api/v1/chat/send", SendRequest{Channel: "cli", ExternalChatID: "main", ThreadID: id, Prompt: words, PermissionMode: tier})
}

// program calls Alex from this device, but not from the owner's page.
func (w *tierDesk) program(path string, body any) {
	w.Helper()
	if got := webCall(w.T, w.h, "POST", path, body, notThePage); got.Code != 200 {
		w.Fatalf("%d %s", got.Code, got.Body)
	}
}

// asked says something on the home page that Alex cannot place by itself.
func (w *tierDesk) asked(words, near string, tier domain.PermissionMode) string {
	w.Helper()
	w.d.says(decide.Say, near, 0.4)
	res := w.home(words, tier)
	if res.Asking == nil {
		w.Fatalf("not asked: %+v", res)
	}
	return res.Asking.ID
}

func (w *tierDesk) tap(id, choice string) {
	w.Helper()
	if code, body := pick(w.T, w.h, id, choice, viaLocal); code != 200 {
		w.Fatalf("%d %s", code, body)
	}
}

// misplaced puts a sentence into a conversation of its own that it is not for.
func (w *tierDesk) misplaced(words string, tier domain.PermissionMode) (id string) {
	w.Helper()
	wrong, title := w.conversation(domain.PermAuto)
	w.d.says(decide.Say, title, 0.9)
	if res := w.home(words, tier); res.ThreadID != wrong {
		w.Fatalf("wrong fixture: %+v", res)
	}
	w.mac.done(w.next())
	wantTier(w.T, w.h, wrong, "auto")
	return routeOf(w.T, w.h, wrong, words)
}

func (w *tierDesk) moved(id string, to domain.ThreadID) {
	w.Helper()
	if code, _, body := move(w.T, w.h, id, to); code != 200 {
		w.Fatalf("%d %s", code, body)
	}
}

func (w *tierDesk) busy(cmd protocol.DispatchCommandParams) {
	w.Helper()
	turnedAway(w.Context(), w.h, cmd.CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "session busy or node stopping"})
	flushAll(w.T, w.h)
}

// Where a sentence of the owner's gets its tier from when he picks none, and
// what the page shows him while he says it.
const (
	there    = "said in the conversation"    // the tier of the conversation, which he sees
	put      = "put into a conversation"     // the narrower of that and the one from the settings, which he sees
	anew     = "begins a conversation"       // the one from the settings, which he sees
	toOld    = "moved to a conversation"     // like put, and a tier he picked is no wider than the conversation
	toNew    = "moved to a new one"          // like anew, and a tier he picked is no wider than the settings
	others   = "somebody else says it there" // he sees what it has, and they only read, see startOfRead
	onItsOwn = "a step in one of its own"    // like put for the sentence that led to it, and no wider than the settings
	later    = "said there, done elsewhere"  // like there for the sentence that led to it, and no wider than the settings
	alone    = "done while nobody looks"     // he handed it over: that of the conversation, but never full access
	noChoice = ""
)

// startOfTurn is one way in which a turn begins.
type startOfTurn struct {
	name, kind string
	by         []string                                               // the functions it goes through that begin a turn
	picks      func(settings, has, picked domain.PermissionMode) bool // whether a tier can come with it, no if nil
	run        func(w *tierDesk, id domain.ThreadID, title, words string, picked domain.PermissionMode) protocol.DispatchCommandParams
}

func anyTier(_, _, _ domain.PermissionMode) bool { return true }

// waitsForTurn leaves out a sentence with less than the turn that runs, which stops that one by itself.
func waitsForTurn(_, has, picked domain.PermissionMode) bool { return !narrower(picked, has) }

// More than it would get anyway is chosen on the page only.
func fromProgram(settings, has, picked domain.PermissionMode) bool {
	return !narrower(lesser(settings, has), picked)
}

func startsOfTurns() []startOfTurn {
	return []startOfTurn{
		{"the conversation's page", there, []string{"submitWeb", "Send", "sendInto", "startTurn"}, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				tell(w.T, w.h, id, words, picks(picked))
				return w.next()
			}},
		{"the conversation's page while a turn runs", there, []string{"keepWords", "sendWaitingWord"}, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				cmd := w.runs(id)
				stops := w.mac.count(protocol.MethodInterruptTurn)
				tell(w.T, w.h, id, words, picks(picked))
				if picked != "" && narrower(picked, cmd.PermissionMode) {
					w.mac.stopped(stops + 1)
					w.mac.killed(cmd)
				} else {
					w.mac.done(cmd)
				}
				return w.next()
			}},
		{"a sentence of his said anew", there, []string{"sayAnew"}, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.mac.done(w.runs(id))
				more := map[string]any{}
				for _, m := range openThread(w.T, w.h, id).Messages {
					if m.SenderType == "user" && m.Content == "先核对名单" {
						more["replaces"] = m.ID
					}
				}
				if picked != "" {
					more["permission_mode"] = picked
				}
				tell(w.T, w.h, id, words, more)
				return w.next()
			}},
		{"what waits there, heard now", there, []string{"cutInHeld"}, waitsForTurn,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				stops := w.mac.count(protocol.MethodInterruptTurn)
				back := w.waits(id, words, picked)
				if got := webCall(w.T, w.h, "POST", "/api/v1/followups/"+back+"/now", nil, nil); got.Code != 409 || w.mac.count(protocol.MethodInterruptTurn) != stops {
					w.Fatalf("%d %s", got.Code, got.Body)
				}
				w.mac.done(w.mac.dispatched(w.seen))
				return w.next()
			}},
		{"the device was too busy at first", there, nil, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				tell(w.T, w.h, id, words, picks(picked))
				w.busy(w.next())
				return w.next()
			}},
		{"given back and sent once more", there, nil, nil,
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				w.sendAgain(w.givenBack(id, words))
				return w.next()
			}},
		{"sent once more under its number, with less", there, []string{"sayNarrower"},
			func(_, has, picked domain.PermissionMode) bool { return narrower(picked, has) },
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				number := map[string]any{"external_msg_id": "web_" + string(id)}
				tell(w.T, w.h, id, words, number)
				cmd := w.next()
				if picked == "" {
					return cmd
				}
				stops := w.mac.count(protocol.MethodInterruptTurn)
				number["permission_mode"] = picked
				tell(w.T, w.h, id, words, number)
				w.mac.stopped(stops + 1)
				w.mac.killed(cmd)
				return w.next()
			}},
		{"picked from what it asked", there, []string{"sayPicked"}, nil,
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				cmd := w.runs(id)
				putsQuestion(w.T, w.h, cmd, w.mac.id, map[string]any{"question": "接下来做哪个？", "options": []map[string]string{{"name": words, "result": "旧的没了"}, {"name": "先不动", "result": "都留着"}}})
				w.mac.done(cmd)
				open := must(w.h.store.OpenChoices(w.Context(), id))
				if got := webCall(w.T, w.h, "POST", "/api/v1/choices/"+open[0].ID+"/pick", map[string]any{"option": 0, "permission_mode": "bypass"}, nil); got.Code != 200 {
					w.Fatalf("%d %s", got.Code, got.Body)
				}
				return w.next()
			}},
		{"picked on its card in Feishu", there, nil, nil,
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				cmd := w.runs(id)
				putsQuestion(w.T, w.h, cmd, w.mac.id, map[string]any{"question": "接下来做哪个？", "options": []map[string]string{{"name": words, "result": "旧的没了"}, {"name": "先不动", "result": "都留着"}}})
				w.mac.done(cmd)
				open := must(w.h.store.OpenChoices(w.Context(), id))
				resp, err := w.h.handleFeishuCardAction(w.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
					Operator: &callback.Operator{OpenID: "ou_owner"},
					Action:   &callback.CallBackAction{Value: map[string]any{"action": "choice", "choice": open[0].ID, "option": "0", "thread_id": string(id)}},
				}})
				if err != nil || resp.Card == nil {
					w.Fatal(resp, err)
				}
				return w.next()
			}},
		{"an answer to work that waits for it", there, []string{"answerAsked", "dispatchNextMissionItemLocked"}, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.mac.done(w.asksOwner(id))
				w.overdue(id)
				tell(w.T, w.h, id, words, picks(picked))
				return w.next()
			}},
		{"an answer to work that goes on meanwhile", there, nil, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				cmd := w.asksOwner(id)
				w.asksMeanwhile(id)
				stops := w.mac.count(protocol.MethodInterruptTurn)
				tell(w.T, w.h, id, words, picks(picked))
				if picked != "" && narrower(picked, cmd.PermissionMode) {
					w.mac.stopped(stops + 1)
					w.mac.killed(cmd)
				} else {
					w.mac.done(cmd)
				}
				return w.next()
			}},
		{"an answer on the page of a goal", there, []string{"answerControl"}, nil,
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				w.mac.done(w.asksOwner(id))
				w.overdue(id)
				mid, c := w.control(id)
				if got := webCall(w.T, w.h, "POST", "/api/v1/missions/"+string(mid)+"/answer", ownerAnswer{Generation: c.Generation, Instruction: words}, nil); got.Code != 200 {
					w.Fatalf("%d %s", got.Code, got.Body)
				}
				return w.next()
			}},
		{"a next step on the page of a goal while its device is away", there, []string{"keepNextStep"}, nil,
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				w.goalIn(id, w.runs(id))
				settled(w.T, w.h, id)
				w.h.tickControls(w.Context())
				w.mac.drop()
				mid, c := w.control(id)
				if got := webCall(w.T, w.h, "POST", "/api/v1/missions/"+string(mid)+"/answer", ownerAnswer{Generation: c.Generation, Instruction: words}, nil); got.Code != 200 || !allDone(c) {
					w.Fatalf("%d %s %+v", got.Code, got.Body, c)
				}
				w.mac.connect()
				sendWaiting(w.Context(), w.h)
				return w.next()
			}},
		{"somebody else takes over at the limit", there, []string{"handOn"}, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				tell(w.T, w.h, id, words, map[string]any{"tier": "workhorse", "permission_mode": picked})
				cmd := w.next()
				w.limitEvent(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"})
				took := w.next()
				if took.Harness == cmd.Harness {
					w.Fatalf("nobody took over: %+v", took)
				}
				return took
			}},
		{"the quota is back and it goes on by itself", there, []string{"goOnAfterLimit"},
			func(_, _, picked domain.PermissionMode) bool { return picked != domain.PermBypass },
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				tell(w.T, w.h, id, words, map[string]any{"tier": "workhorse", "permission_mode": picked})
				back := time.Now().Add(time.Hour)
				for range 2 { // and nobody in its tier has any left
					cmd := w.next()
					if cmd.PermissionMode == domain.PermBypass { // it does not, see TestFullAccessDoesNotGoOnAfterALimit
						return cmd
					}
					w.limitEvent(cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit", "resets_at": back.Unix()})
				}
				waitForCondition(w.T, 5*time.Second, func() bool { return w.h.AtRest(w.Context(), id) }, "the turn to end")
				w.h.SetClock(func() time.Time { return back.Add(time.Minute) })
				defer w.h.SetClock(time.Now)
				sendWaiting(w.Context(), w.h)
				return w.next()
			}},
		{"the device restarted and goes on by itself", there, []string{"continueInterrupted"}, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				tell(w.T, w.h, id, words, picks(picked))
				cmd := w.next()
				w.mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-" + string(cmd.SessionID), "checkpoint_ready": true, "unrestricted": true})
				w.mac.drop()
				w.mac.connect()
				waitForCondition(w.T, 5*time.Second, func() bool {
					w.mac.heartbeat()
					return w.mac.count(protocol.MethodDispatchCommand) > w.seen
				}, "the turn to go on")
				again := w.next()
				if again.PriorCommandID != cmd.CommandID {
					w.Fatalf("%+v", again)
				}
				again.UserPrompt = words // it is only told to go on
				return again
			}},

		{"the home page", put, []string{"IntakeSend", "carryOut"}, anyTier,
			func(w *tierDesk, _ domain.ThreadID, title, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.d.says(decide.Say, title, 0.9)
				w.home(words, picked)
				return w.next()
			}},
		{"the home page after reviewing a progress decision", put, []string{"reviewProgress"}, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				// This chat already has its own tier. Choosing to answer in it
				// may not widen that tier or inherit an unrelated task's rights.
				route := store.Route{ID: domain.NewID("rte"), Message: domain.NewID("msg"), ThreadID: id, At: w.h.now(), Channel: "web", By: byOwner, Choice: decide.Chat}
				if err := w.h.store.SaveRoute(w.Context(), route); err != nil {
					w.Fatal(err)
				}
				w.d.mu.Lock()
				w.d.pick = func(options map[string]string, _ string) (string, float64) {
					if options["assessment"] != "" {
						return "assessment", .96
					}
					return decide.Overall, .61
				}
				w.d.mu.Unlock()
				if res := w.home(words, picked); res.ThreadID != id {
					w.Fatalf("review chose a different chat: %+v", res)
				}
				return w.next()
			}},
		{"the home page while a turn runs", put, nil, anyTier,
			func(w *tierDesk, id domain.ThreadID, title, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				cmd := w.runs(id)
				w.d.says(decide.Say, title, 0.9)
				w.home(words, picked)
				w.mac.done(cmd)
				return w.next()
			}},
		{"the home page, and Alex asked where it belongs", put, []string{"pickRoute"}, anyTier,
			func(w *tierDesk, id domain.ThreadID, title, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.tap(w.asked(words, title, picked), decide.Say+"_"+string(id))
				return w.next()
			}},
		{"the home page, and the device was too busy at first", put, nil, anyTier,
			func(w *tierDesk, _ domain.ThreadID, title, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.d.says(decide.Say, title, 0.9)
				w.home(words, picked)
				w.busy(w.next())
				return w.next()
			}},
		{"Feishu", put, []string{"startFromFeishu"}, nil,
			func(w *tierDesk, _ domain.ThreadID, title, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				w.d.says(decide.Say, title, 0.9)
				sayInFeishu(w.T, w.h, "", words)
				return w.next()
			}},
		{"Feishu, and Alex asked where it belongs", put, nil, nil,
			func(w *tierDesk, id domain.ThreadID, title, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				w.d.says(decide.Say, title, 0.4)
				tapRoute(w.T, w.h, "ou_owner", sayInFeishu(w.T, w.h, "", words).Asking.ID, decide.Say+"_"+string(id))
				return w.next()
			}},
		{"the retry button in Feishu", put, []string{"sayAgain"}, nil,
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				tell(w.T, w.h, id, words, nil)
				w.mac.done(w.next())
				w.retry(id)
				return w.next()
			}},
		{"the command line", others, nil, fromProgram,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.commandLine(words, id, picked)
				return w.next()
			}},
		{"a step of the meeting, after the owner declined on its card", there, []string{"tellConversation"}, nil,
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				if _, err := tellConversation(w.Context(), w.h, id, "不看以前的对话，接着聊。", words, ""); err != nil {
					w.Fatal(err)
				}
				return w.next()
			}},
		{"another conversation's program", others, []string{"carryWords"}, nil, // which works in the tier of the settings here
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				last, err := w.h.store.GetLatestSessionByThread(w.Context(), id)
				if err != nil {
					w.Fatal(err)
				}
				if _, err := w.h.gateway.sender()(w.Context(), domain.Session{PermissionMode: w.h.defaultTier(w.Context())}, last.ID, words, false); err != nil {
					w.Fatal(err)
				}
				return w.next()
			}},
		{"the command line, through the other address", others, nil, fromProgram,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.program("/api/v1/intake/send", SendRequest{ThreadID: id, Prompt: words, PermissionMode: picked})
				return w.next()
			}},
		{"a program has a goal go on", others, nil, nil,
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				w.program("/api/v1/missions/"+string(w.goalIn(id, w.runs(id)))+"/instruct", MissionInstructRequest{ThreadID: id, Instruction: words})
				return w.next()
			}},
		// What Alex does later goes by what he said then, and by what the conversation
		// has now. What was said there in between does not count.
		{"the time has come for what the home page put off", toOld, nil, anyTier,
			func(w *tierDesk, id domain.ThreadID, title, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.d.says(decide.Say, title, 0.9)
				w.home("过一会儿再动手", picked)
				w.putOff(w.begun(), words)
				w.mac.done(w.runs(id))
				return w.wakes()
			}},
		{"the time has come for what the conversation put off", there, nil, anyTier,
			func(w *tierDesk, id domain.ThreadID, title, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				tell(w.T, w.h, id, "过一会儿再动手", picks(picked))
				w.putOff(w.begun(), words)
				if picked != domain.PermDefault { // a look at something, with less
					w.d.says(decide.Say, title, 0.9)
					w.home("先看看", domain.PermDefault)
					w.mac.done(w.next())
				}
				return w.wakes()
			}},
		{"a goal goes on by itself", onItsOwn, nil, anyTier,
			func(w *tierDesk, id domain.ThreadID, title, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.d.says(decide.Say, title, 0.9)
				w.home("一直做到日志都理好", picked)
				mid := w.goalIn(id, w.begun())
				if got := webCall(w.T, w.h, "POST", "/api/v1/missions/"+string(mid)+"/advance", AdvanceRequest{Revision: 1, RequestID: "x", Node: "mac", Harness: domain.HarnessCC, CWD: hostedRepo, Steps: 2}, nil); got.Code != 202 {
					w.Fatalf("%d %s", got.Code, got.Body)
				}
				plans := w.next()
				if plans.PermissionMode != domain.PermPlan {
					w.Fatalf("it makes its plan in %s", plans.PermissionMode)
				}
				w.mac.answers(plans, fmt.Sprintf(`{"action":"work","task":%q,"check":"旧的都不在了"}`, words))
				return w.next()
			}},
		{"a piece of what he handed over", alone, nil, nil,
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				at, _ := w.conversation(domain.PermAuto)
				tell(w.T, w.h, id, words, nil)
				cmd := w.next()
				w.mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "native-" + string(cmd.SessionID)})
				w.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "exit 1"}))
				if _, err := takeOver(w.Context(), w.h, at, time.Time{}, true); err != nil {
					w.Fatal(err)
				}
				carryOn(w.Context(), w.h)
				return w.next()
			}},
		{"moved there", toOld, []string{"moveRoute"}, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.moved(w.misplaced(words, picked), id)
				return w.next()
			}},

		{"the page for a new conversation", anew, nil, anyTier,
			func(w *tierDesk, _ domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				chat(w.T, w.h, words, map[string]string{"harness": "", "tier": "workhorse", "permission_mode": string(picked)})
				return w.next()
			}},
		{"the home page, something new", anew, nil, anyTier,
			func(w *tierDesk, _ domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.d.says(decide.New, "", 0.95)
				w.home(words, picked)
				return w.next()
			}},
		{"the home page, and Alex asked if it is new", anew, nil, anyTier,
			func(w *tierDesk, _ domain.ThreadID, title, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.tap(w.asked(words, title, picked), decide.New)
				return w.next()
			}},
		{"the home page, and there was no room at first", anew, []string{"sendQueued", "sendPromoted", "dispatchPromoted"}, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.h.slots.SetCaps(map[domain.NodeID]int{w.mac.id: 1})
				cmd := w.runs(id)
				w.d.says(decide.New, "", 0.95)
				w.home(words, picked)
				w.quiet()
				w.mac.done(cmd)
				return w.next()
			}},
		{"the home page, both confirmed parts", anew, []string{"sendParts"},
			func(_, _, picked domain.PermissionMode) bool { return picked != domain.PermBypass },
			func(w *tierDesk, _ domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				splitClassifier(w.T, w.h, nil)
				res := w.home(words+"，另查一下展览的开放时间", picked)
				if res.Asking == nil {
					w.Fatalf("split without confirmation: %+v", res)
				}
				w.tap(res.Asking.ID, labelled(w.T, res.Asking, "分开做"))
				first := w.next()
				w.mac.done(first) // these share the same hosted checkout
				second := w.next()
				if first.ThreadID == second.ThreadID || first.PermissionMode != second.PermissionMode || first.By != second.By || !strings.Contains(second.UserPrompt, "另查一下展览的开放时间") {
					w.Fatal("each part must start independently with the confirmed tier")
				}
				wantTier(w.T, w.h, first.ThreadID, string(second.PermissionMode))
				return second
			}},
		{"Feishu, something new", anew, nil, nil,
			func(w *tierDesk, _ domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				w.d.says(decide.New, "", 0.95)
				sayInFeishu(w.T, w.h, "", words)
				return w.next()
			}},
		{"the command line, something new", anew, nil,
			func(settings, _, picked domain.PermissionMode) bool { return !narrower(settings, picked) },
			func(w *tierDesk, _ domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.commandLine(words, "", picked)
				return w.next()
			}},
		{"a schedule", anew, []string{"beginRun"}, nil,
			func(w *tierDesk, _ domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				comesDue(w.T, w.h, newTask(w.T, w.h, map[string]any{"prompt": words}))
				return w.next()
			}},
		{"a schedule, and the device was too busy at first", anew, nil, nil,
			func(w *tierDesk, _ domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				comesDue(w.T, w.h, newTask(w.T, w.h, map[string]any{"prompt": words}))
				w.busy(w.next())
				return w.next()
			}},
		{"a schedule he asked for in a conversation", later, nil, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				comesDue(w.T, w.h, w.scheduled(id, words, picked))
				return w.next()
			}},
		{"a schedule he asked for there, and the device was too busy at first", later, nil, anyTier,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				comesDue(w.T, w.h, w.scheduled(id, words, picked))
				w.busy(w.next())
				return w.next()
			}},
		{"a schedule that goes on in its own conversation", put, nil, nil,
			func(w *tierDesk, id domain.ThreadID, _, words string, _ domain.PermissionMode) protocol.DispatchCommandParams {
				settings := w.h.defaultTier(w.Context())
				has, _ := shownTier(w.T, w.h, id)
				daily := newTask(w.T, w.h, map[string]any{"prompt": words, "mode": "enqueue"})
				fires := func(settings string) protocol.DispatchCommandParams {
					inSettings(w.T, w.h, settings)
					comesDue(w.T, w.h, daily)
					return w.next()
				}
				first := fires(has) // which that conversation has from then on
				w.mac.done(first)
				settled(w.T, w.h, first.ThreadID)
				again := fires(string(settings))
				if again.ThreadID != first.ThreadID {
					w.Fatalf("not the same conversation: %+v", again)
				}
				return again
			}},
		{"what waits there, in a conversation of its own", later, []string{"transferFollowup"}, waitsForTurn,
			func(w *tierDesk, id domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				back := w.waits(id, words, picked)
				runs := w.mac.dispatched(w.seen)
				if got := webCall(w.T, w.h, "POST", "/api/v1/followups/"+back+"/apart", nil, nil); got.Code != 200 {
					w.Fatalf("%d %s", got.Code, got.Body)
				}
				w.mac.done(runs) // these share the same hosted checkout
				return w.next()
			}},
		{"moved to a new conversation", toNew, nil, anyTier,
			func(w *tierDesk, _ domain.ThreadID, _, words string, picked domain.PermissionMode) protocol.DispatchCommandParams {
				w.moved(w.misplaced(words, picked), "")
				return w.next()
			}},
	}
}

// seldom comes once a year and months from now, so that no case runs across it.
func seldom() string {
	if time.Now().Month() < time.July {
		return "0 3 1 10 *"
	}
	return "0 3 1 4 *"
}

// scheduled has the owner ask in a conversation for something to be done again and again.
func (w *tierDesk) scheduled(id domain.ThreadID, then string, picked domain.PermissionMode) domain.TriggerID {
	w.Helper()
	tell(w.T, w.h, id, "每天夜里做一遍", picks(picked))
	cmd := w.begun()
	got := asks(w.T, w.h, cmd, map[string]any{"action": "schedule", "what": "do", "then": then, "cron": seldom()})
	w.mac.done(cmd)
	settled(w.T, w.h, id)
	return domain.TriggerID(got["schedule_id"].(string))
}

// comesDue has a scheduled task run because it is time.
func comesDue(t *testing.T, h *Hub, id domain.TriggerID) {
	t.Helper()
	tr := must(h.store.GetTrigger(t.Context(), id))
	tr.NextRunAt = h.now()
	if err := h.store.UpdateTrigger(t.Context(), tr); err != nil {
		t.Fatal(err)
	}
	if n := h.TickTriggers(t.Context()); n != 1 {
		t.Fatalf("%d runs: %s", n, must(h.store.GetTrigger(t.Context(), id)).LastError)
	}
}

// asksOwner has a turn begin in which the model sets up work that waits for an hour.
func (w *tierDesk) asksOwner(id domain.ThreadID) protocol.DispatchCommandParams {
	w.Helper()
	cmd := w.runs(id)
	asks(w.T, w.h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "继续整理日志"})
	return cmd
}

// putOff has the model of this turn put something off for a minute.
func (w *tierDesk) putOff(cmd protocol.DispatchCommandParams, then string) {
	w.Helper()
	asks(w.T, w.h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 60, "then": then})
	w.mac.done(cmd)
}

// wakes is a look at the clock two minutes later, and the turn that begins then.
func (w *tierDesk) wakes() protocol.DispatchCommandParams {
	w.Helper()
	w.h.SetClock(func() time.Time { return time.Now().Add(2 * time.Minute) })
	defer w.h.SetClock(time.Now)
	w.h.tickControls(w.Context())
	return w.next()
}

// goalIn has the model of this turn take on a goal.
func (w *tierDesk) goalIn(id domain.ThreadID, cmd protocol.DispatchCommandParams) domain.MissionID {
	w.Helper()
	asks(w.T, w.h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "整理日志"})
	w.leaves(cmd, "b")
	return mustThread(w.T, w.h, id).MissionID
}

func (w *tierDesk) control(id domain.ThreadID) (domain.MissionID, store.MissionControl) {
	w.Helper()
	mid := mustThread(w.T, w.h, id).MissionID
	c, err := w.h.store.Control(w.Context(), mid)
	if err != nil {
		w.Fatal(err)
	}
	return mid, c
}

// overdue ends the wait. Now Alex wants to know what comes next.
func (w *tierDesk) overdue(id domain.ThreadID) {
	w.Helper()
	mid, c := w.control(id)
	if _, err := w.h.answerControl(w.Context(), mid, ownerAnswer{Generation: c.Generation}, true); err != nil {
		w.Fatal(err)
	}
	if _, c = w.control(id); !asksOwner(w.h, c, id) {
		w.Fatalf("it asks nothing: %+v", c)
	}
}

// asksMeanwhile is the same for work that is still being done.
func (w *tierDesk) asksMeanwhile(id domain.ThreadID) {
	w.Helper()
	mid, c := w.control(id)
	c.Phase, c.Asked, c.AskAt, c.WaitID, c.Thread = "working", true, time.Time{}, "", id
	w.saves(mid, c)
}

func (w *tierDesk) saves(mid domain.MissionID, c store.MissionControl) {
	w.Helper()
	if _, err := w.h.store.ChangeControl(w.Context(), mid, store.ControlChange{State: c, Now: w.h.now()}); err != nil {
		w.Fatal(err)
	}
}

func picks(tier domain.PermissionMode) map[string]any {
	if tier == "" {
		return nil
	}
	return map[string]any{"permission_mode": tier}
}

// waits says something while a turn runs, which goes on.
func (w *tierDesk) waits(id domain.ThreadID, words string, picked domain.PermissionMode) string {
	w.Helper()
	w.runs(id)
	tell(w.T, w.h, id, words, picks(picked))
	list := waitingIn(w.T, w.h, id)
	if len(list) != 1 || list[0].Text != words || list[0].Status != "held" {
		w.Fatalf("%q does not wait: %+v", words, list)
	}
	return list[0].ID
}

// givenBack says something while a turn runs, and stops that one.
func (w *tierDesk) givenBack(id domain.ThreadID, words string) (back string) {
	w.Helper()
	cmd := w.runs(id)
	tell(w.T, w.h, id, words, nil)
	mustStop(w.T, w.h, id, "")
	w.mac.killed(cmd)
	return w.unsent(id, words)
}

func (w *tierDesk) unsent(id domain.ThreadID, words string) (back string) {
	w.Helper()
	waitForCondition(w.T, 3*time.Second, func() bool {
		for _, f := range waitingIn(w.T, w.h, id) {
			if f.Text == words && f.Status == "unsent" {
				back = f.ID
			}
		}
		return back != ""
	}, words+" to be given back")
	return back
}

func (w *tierDesk) sendAgain(back string) {
	w.Helper()
	if got := webCall(w.T, w.h, "POST", "/api/v1/followups/"+back+"/resend", nil, nil); got.Code != 200 {
		w.Fatalf("%d %s", got.Code, got.Body)
	}
}

func (w *tierDesk) retry(id domain.ThreadID) {
	w.Helper()
	// The card says which sentence it answers.
	last, _, err := w.h.store.LastTurn(w.Context(), id)
	if err != nil {
		w.Fatal(err)
	}
	card := "om_" + string(last.Item.InputID)
	payload, _ := json.Marshal(OutboxPayload{ChatID: "oc_dm", ChatType: "p2p", ReplyTo: card, OwnerScope: feishuOwnerBinding(w.h.GetFeishuConfig(w.Context())), Shown: feishu.Shown{Turn: last.Item.InputID, Message: card}})
	if _, err := w.h.store.CreateOutbox(w.Context(), domain.OutboxEntry{Channel: "feishu", ThreadID: id, IdempotencyKey: "feishu-reply-" + card, PayloadJSON: string(payload), Status: "sent"}); err != nil {
		w.Fatal(err)
	}
	resp := tap(w.T, w.h, card, map[string]any{"action": "retry", "thread_id": string(id)})
	if !retryAccepted(resp) {
		w.Fatalf("unexpected retry receipt: %+v", resp)
	}
	// The caller still takes this command with w.next() and checks the
	// original words and effective tier, even if Feishu already timed out.
	retryDispatch(w.T, w.h, w.mac, w.seen+1, id, card, card)
}

// No turn begins with more than the owner picked for it or, if he picked nothing,
// than the page showed him. Another way to begin one gets a row here as well, see
// TestEveryStartOfATurnHasARow.
func TestNoTurnBeginsWithMoreThanTheOwnerSees(t *testing.T) {
	const ask, auto, full = domain.PermDefault, domain.PermAuto, domain.PermBypass
	for _, way := range startsOfTurns() {
		t.Run(way.name, func(t *testing.T) {
			t.Parallel()
			w := newTierDesk(t)
			var at string
			defer func() { // it may have waited in vain
				if t.Failed() {
					t.Log("got as far as " + at)
				}
			}()
			// What the settings say and what the conversation has. All tiers with all
			// others would take minutes and tell nothing more.
			pairs := [][2]domain.PermissionMode{{auto, full}, {full, ask}, {full, full}}
			if way.kind == anew || way.kind == toNew { // the conversation there is has no part in it
				pairs = [][2]domain.PermissionMode{{auto, auto}, {full, auto}}
			}
			for _, pair := range pairs {
				settings, has := pair[0], pair[1]
				for _, picked := range []domain.PermissionMode{noChoice, ask, full} {
					if picked != "" && (way.picks == nil || !way.picks(settings, has, picked)) {
						continue
					}
					at = fmt.Sprintf("settings %s, conversation %s, picked %q", settings, has, picked)
					inSettings(t, w.h, string(settings))
					id, title := w.conversation(has)
					words := fmt.Sprintf("把第 %d 份旧的都删了", w.made)
					var sees, want domain.PermissionMode
					switch way.kind {
					case there:
						sees = cmp.Or(picked, has)
						want = sees
					case put:
						sees = cmp.Or(picked, settings)
						want = cmp.Or(picked, lesser(settings, has))
					case others:
						sees = cmp.Or(picked, lesser(settings, has))
						want = domain.PermPlan
					case toOld:
						sees = cmp.Or(picked, settings)
						want = lesser(sees, has)
					case anew:
						sees = cmp.Or(picked, settings)
						want = sees
					case toNew:
						sees = cmp.Or(picked, settings)
						want = lesser(sees, settings)
					case alone:
						sees = has
						want = lesser(has, auto)
					case later:
						sees = cmp.Or(picked, has)
						want = lesser(sees, settings)
					case onItsOwn:
						sees = cmp.Or(picked, settings)
						want = lesser(lesser(sees, settings), cmp.Or(picked, has))
					}
					cmd := way.run(w, id, title, words, picked)
					if t.Failed() {
						t.Fatal(at)
					}
					if !strings.Contains(cmd.UserPrompt, words) {
						t.Fatalf("%s: %q runs, want %q", at, cmd.UserPrompt, words)
					}
					if narrower(sees, cmd.PermissionMode) {
						t.Errorf("%s: begins in %s, which is WIDER than the owner sees", at, cmd.PermissionMode)
					}
					if cmd.PermissionMode != want {
						t.Errorf("%s: begins in %s, want %s", at, cmd.PermissionMode, want)
					}
					if ofAProgram := way.kind == others || strings.HasPrefix(way.name, "the command line"); (cmd.By == "") != ofAProgram {
						t.Errorf("%s: the device hears that it is a turn of %q", at, cmd.By)
					}
					// Only what he picks in the conversation itself turns it.
					if way.kind == there || way.kind == later {
						wantTier(t, w.h, id, string(sees))
					} else {
						wantTier(t, w.h, id, string(has))
					}
					if way.kind == anew || way.kind == toNew {
						wantTier(t, w.h, cmd.ThreadID, string(want))
					}
					shown, _ := shownTier(t, w.h, cmd.ThreadID)
					line := fmt.Sprintf("这一轮按「%s」执行，这条对话仍是「%s」。", tierName(cmd.PermissionMode), tierName(domain.PermissionMode(shown)))
					if said := openThread(t, w.h, cmd.ThreadID).said(); strings.Contains(said, line) != (shown != string(cmd.PermissionMode)) {
						t.Errorf("%s: the conversation is in %s, the turn in %s, and it says\n%s", at, shown, cmd.PermissionMode, said)
					}
					if t.Failed() {
						return
					}
					cmd.UserPrompt = "" // what it was asked does not matter any more
					w.mac.done(cmd)
					w.h.slots.SetCaps(nil)
					w.h.circuit.ResetNode(w.mac.id)
				}
			}
			w.quiet()
		})
	}
}

// Whoever adds a function that begins turns has to say in which row above it is
// tried, or else nobody knows whether it keeps to the tiers.
func TestEveryStartOfATurnHasARow(t *testing.T) {
	begins := map[string]bool{
		"Send": true, "IntakeSend": true, "start": true, "startTurn": true, "sendInto": true,
		"carryOut": true, "sendQueued": true, "sendPromoted": true, "sendWaitingWord": true, "keepWords": true,
		// A queued handoff keeps the original receipt but may send a new
		// command ID. Both paths issue a real device command.
		"SendDispatch": true, "sendDispatch": true,
	}
	elsewhere := map[string]string{
		// These events have no owner words or permission picker. The wire
		// tests send the real envelopes with a full-access default, require
		// a plan-only dispatch and try a forbidden owner operation.
		"acknowledgeOK":       "TestFeishuOKGoesToTheActualReplyOnce",
		"readForward":         "TestFeishuForwardIsQuotedNotAnInstruction",
		"routeHandlers":       "the taps on a question and on a wrong place, in pickRoute and moveRoute",
		"routeFromCard":       "the taps in Feishu, in pickRoute",
		"sendHeld":            "words that waited, in sendWaitingWord",
		"sayNarrower":         "",
		"startLess":           "TestWhatHasNotBegunGoesByWhatIsAllowedByThen",
		"continueInterrupted": "",
		"toDesk":              "TestDeskKeepsToTheTiers",
		"tendDesk":            "TestDeskKeepsToTheTiers",
		"deskStart":           "TestDeskKeepsToTheTiers",
		"deskPass":            "TestPassingWordsOnKeepsToTheTiers",
		"dispatch":            "TestAgentPlansParallelWork: only read-only child and synthesis commands",
		"startReading":        "TestTheStepsOfAMeetingReadAndNobodyJudgesThem",
		"sendCheck":           "TestWhatLooksDoneIsCheckedBySomebodyElse: whoever checks a goal only reads",
		"start":               "every row whose words go to a device, through Send, sendInto or sendWaitingWord",
	}
	rows := map[string]bool{}
	for _, way := range startsOfTurns() {
		for _, name := range way.by {
			rows[name] = true
		}
	}
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.SelectorExpr:
					on, _ := x.X.(*ast.Ident)
					through, _ := x.X.(*ast.SelectorExpr)
					if begins[x.Sel.Name] && (on != nil && on.Name == "h" || through != nil && through.Sel.Name == "nodes") {
						found[fn.Name.Name] = true
					}
				case *ast.CallExpr:
					if f, ok := x.Fun.(*ast.Ident); ok && begins[f.Name] {
						found[fn.Name.Name] = true
					}
				}
				return true
			})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		if _, known := elsewhere[name]; !rows[name] && !known {
			t.Errorf("%s begins turns, and no row in startsOfTurns says so. Add one that goes through it", name)
		}
	}
	for name := range rows {
		if !found[name] && name != "submitWeb" {
			t.Errorf("a row names %s, which begins no turns any more", name)
		}
	}
}

// What was said and has not begun yet begins with no more than the owner allows by
// then. Everything here was said in full access, or on a page that showed that.
func TestWhatHasNotBegunGoesByWhatIsAllowedByThen(t *testing.T) {
	const words = "把旧的都删了"
	settings := func(w *tierDesk, _ domain.ThreadID) { inSettings(w.T, w.h, "default") }
	conversation := func(w *tierDesk, id domain.ThreadID) {
		tell(w.T, w.h, id, "先别自己动手", map[string]any{"permission_mode": "default"})
		w.mac.done(w.next())
	}
	// Another conversation has the only slot.
	full := func(w *tierDesk) protocol.DispatchCommandParams {
		other, _ := w.conversation(domain.PermAuto)
		if err := setDeviceTurns(w.Context(), w.h, w.mac.id, 1); err != nil {
			w.Fatal(err)
		}
		return w.runs(other)
	}
	begins := func(w *tierDesk, title string) {
		if title == "" {
			w.d.says(decide.New, "", 0.95)
		} else {
			w.d.says(decide.Say, title, 0.9)
		}
	}
	type way struct {
		name    string
		narrows func(*tierDesk, domain.ThreadID)
		isNew   bool
		want    domain.PermissionMode
		run     func(w *tierDesk, id domain.ThreadID, title string, picked domain.PermissionMode, narrow func()) protocol.DispatchCommandParams
	}
	ask := func(choice string) func(*tierDesk, domain.ThreadID, string, domain.PermissionMode, func()) protocol.DispatchCommandParams {
		return func(w *tierDesk, id domain.ThreadID, title string, picked domain.PermissionMode, narrow func()) protocol.DispatchCommandParams {
			q := w.asked(words, cmp.Or(title, "值班手册"), picked)
			narrow()
			if choice == decide.Say {
				w.tap(q, decide.Say+"_"+string(id))
			} else {
				w.tap(q, choice)
			}
			return w.next()
		}
	}
	queued := func(w *tierDesk, _ domain.ThreadID, title string, picked domain.PermissionMode, narrow func()) protocol.DispatchCommandParams {
		other := full(w)
		begins(w, title)
		if res := w.home(words, picked); !res.Queued {
			w.Fatalf("not queued: %+v", res)
		}
		narrow()
		w.quiet()
		w.mac.done(other)
		return w.next()
	}
	away := func(w *tierDesk, _ domain.ThreadID, title string, picked domain.PermissionMode, narrow func()) protocol.DispatchCommandParams {
		full(w)
		begins(w, title)
		w.home(words, picked)
		w.mac.drop()
		narrow()
		w.mac.connect()
		return w.next()
	}
	refused := func(w *tierDesk, _ domain.ThreadID, title string, picked domain.PermissionMode, narrow func()) protocol.DispatchCommandParams {
		begins(w, title)
		w.home(words, picked)
		turnedAway(w.Context(), w.h, w.next().CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "session busy or node stopping"})
		narrow()
		flushAll(w.T, w.h)
		return w.next()
	}
	for _, way := range []way{
		{"asked where it belongs, then the settings", settings, false, domain.PermDefault, ask(decide.Say)},
		{"asked where it belongs, then the conversation", conversation, false, domain.PermDefault, ask(decide.Say)},
		{"asked, and it is something new", settings, true, domain.PermDefault, ask(decide.New)},
		{"no room at first", settings, false, domain.PermDefault, queued},
		{"no room at first for something new", settings, true, domain.PermDefault, queued},
		{"the device was away", settings, false, domain.PermDefault, away},
		{"the device was away, something new", settings, true, domain.PermDefault, away},
		{"the device was too busy", settings, false, domain.PermDefault, refused},
		{"the device was too busy, something new", settings, true, domain.PermDefault, refused},
		{"behind a turn that runs", settings, false, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, title string, picked domain.PermissionMode, narrow func()) protocol.DispatchCommandParams {
			cmd := w.runs(id)
			begins(w, title)
			w.home(words, picked)
			narrow()
			w.mac.done(cmd)
			return w.next()
		}},
		{"given back, then the settings", settings, false, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, title string, picked domain.PermissionMode, narrow func()) protocol.DispatchCommandParams {
			cmd := w.runs(id)
			begins(w, title)
			w.home(words, picked)
			mustStop(w.T, w.h, id, "")
			w.mac.killed(cmd)
			narrow()
			w.sendAgain(w.unsent(id, words))
			return w.next()
		}},
		{"the Hub restarted, something new", settings, true, domain.PermDefault, func(w *tierDesk, _ domain.ThreadID, title string, picked domain.PermissionMode, narrow func()) protocol.DispatchCommandParams {
			other := full(w)
			begins(w, title)
			w.home(words, picked)
			narrow()
			w.h = rebootHub(w.T, w.h, w.mac, other.SessionID)
			w.mac.done(other)
			return w.next()
		}},
		{"the turn could not be stopped, and somebody else takes over", nil, false, domain.PermDefault, func(w *tierDesk, id domain.ThreadID, _ string, picked domain.PermissionMode, _ func()) protocol.DispatchCommandParams {
			tell(w.T, w.h, id, words, picks(picked))
			cmd := w.next()
			w.mac.refuse = "没有权限停下它"
			tell(w.T, w.h, id, "先别自己动手", map[string]any{"permission_mode": "default"})
			w.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			took := w.next()
			w.mac.done(took)
			wantTurn(w.T, w.next(), "先别自己动手", domain.PermDefault)
			return took
		}},
		// The settings say that conversations there are already keep their own.
		{"said in the conversation, and no room at first", settings, false, domain.PermBypass, func(w *tierDesk, id domain.ThreadID, _ string, picked domain.PermissionMode, narrow func()) protocol.DispatchCommandParams {
			other := full(w)
			tell(w.T, w.h, id, words, picks(picked))
			narrow()
			w.mac.done(other)
			return w.next()
		}},
	} {
		for _, picked := range []domain.PermissionMode{noChoice, domain.PermBypass} {
			t.Run(way.name+", picked "+cmp.Or(string(picked), "nothing"), func(t *testing.T) {
				t.Parallel()
				w := newTierDesk(t)
				inSettings(t, w.h, "bypass")
				id, title := w.conversation(domain.PermBypass)
				if way.isNew {
					title = ""
				}
				cmd := way.run(w, id, title, picked, func() { way.narrows(w, id) })
				wantTurn(t, cmd, words, way.want)
				if shown, _ := shownTier(t, w.h, cmd.ThreadID); shown != string(cmd.PermissionMode) {
					line := fmt.Sprintf("system: 这一轮按「%s」执行，这条对话仍是「%s」。", tierName(cmd.PermissionMode), tierName(domain.PermissionMode(shown)))
					if said := openThread(t, w.h, cmd.ThreadID).said(); strings.Count(said, line) != 1 && way.narrows != nil {
						t.Errorf("it is in %s and says\n%s", shown, said)
					}
				}
				w.mac.done(cmd)
				w.mac.noMore(w.seen)
			})
		}
	}
}

// A turn in full access that was cut off does not go on by itself unless its device says
// that it may, see TestFullAccessGoesOnAfterItsDeviceRestarted. Older ones do not.
func TestFullAccessDoesNotGoOnByItself(t *testing.T) {
	for _, tier := range []domain.PermissionMode{domain.PermAuto, domain.PermBypass} {
		t.Run(string(tier), func(t *testing.T) {
			w := newTierDesk(t)
			id, _ := w.conversation(tier)
			tell(t, w.h, id, "把旧的都删了", nil)
			cmd := w.next()
			w.mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-2", "checkpoint_ready": true})
			w.mac.drop()
			w.mac.connect()
			waitForCondition(t, 5*time.Second, func() bool {
				w.mac.heartbeat()
				if tier == domain.PermAuto {
					return w.mac.count(protocol.MethodDispatchCommand) > w.seen
				}
				return openThread(t, w.h, id).Session.Status != domain.SessionRunning
			}, "the turn to be settled")
			if tier == domain.PermBypass {
				w.mac.noMore(w.seen)
			}
		})
	}
}
