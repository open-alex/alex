package hub

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// notThePage is the command line, or anything else on this device that is not
// the owner's page.
func notThePage(r *http.Request) {
	r.Header.Del("X-Alex-Web")
	r.Header.Del("Origin")
	r.Header.Del("Sec-Fetch-Site")
}

// firstTurn has a turn begin on a program that hears nothing while it runs.
func firstTurn(t *testing.T, h *Hub, mac *stopDevice) (SendResult, protocol.DispatchCommandParams) {
	t.Helper()
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "native"})
	return res, cmd
}

func wantTier(t *testing.T, h *Hub, id domain.ThreadID, want string) {
	t.Helper()
	if tier, _ := shownTier(t, h, id); tier != want {
		t.Errorf("the conversation is in %s, want %s", tier, want)
	}
}

// A sentence that was moved comes with what was said before it elsewhere.
func wantTurn(t *testing.T, cmd protocol.DispatchCommandParams, words string, tier domain.PermissionMode) {
	t.Helper()
	if said, _, _ := strings.Cut(cmd.UserPrompt, "\n\n这句话是从另一条对话挪过来的"); said != words || cmd.PermissionMode != tier {
		t.Fatalf("%q runs in %s, want %q in %s", cmd.UserPrompt, cmd.PermissionMode, words, tier)
	}
}

// The owner picks another tier while a turn runs and says one more thing before
// it is over. That goes by what he picked, and so does the conversation.
func TestWhatIsSaidRightAfterAnotherTierWasPicked(t *testing.T) {
	for _, tc := range []struct{ was, picked string }{{"auto", "default"}, {"default", "auto"}, {"auto", "bypass"}} {
		t.Run(tc.was+" to "+tc.picked, func(t *testing.T) {
			h, mac := ownerDesk(t)
			inSettings(t, h, tc.was)
			res, first := firstTurn(t, h, mac)
			tell(t, h, res.ThreadID, "换一档接着做", map[string]any{"permission_mode": tc.picked})
			wantTier(t, h, res.ThreadID, tc.picked) // from this moment, not only once it runs
			tell(t, h, res.ThreadID, "把旧的都删了", nil)
			if narrower(domain.PermissionMode(tc.picked), domain.PermissionMode(tc.was)) {
				mac.stopped(1)
				mac.killed(first)
			} else {
				mac.done(first)
			}
			second := mac.dispatched(2)
			wantTurn(t, second, "换一档接着做", domain.PermissionMode(tc.picked))
			mac.done(second)
			third := mac.dispatched(3)
			wantTurn(t, third, "把旧的都删了", domain.PermissionMode(tc.picked))
			mac.done(third)
			wantTier(t, h, res.ThreadID, tc.picked)
		})
	}
}

// What waits since before goes by the tier there is when it runs. A sentence that
// brought its own keeps to that one, and does not turn the conversation back.
func TestWhatWaitsRunsInTheTierOfItsMoment(t *testing.T) {
	h, mac := ownerDesk(t)
	inSettings(t, h, "default")
	res, first := firstTurn(t, h, mac)
	tell(t, h, res.ThreadID, "顺便把标题改短", nil)
	tell(t, h, res.ThreadID, "再加一节交接", map[string]any{"permission_mode": "auto"})
	tell(t, h, res.ThreadID, "把旧的都删了", map[string]any{"permission_mode": "bypass"})
	wantTier(t, h, res.ThreadID, "bypass")
	mac.done(first)
	for n, want := range []struct {
		words string
		tier  domain.PermissionMode
	}{{"顺便把标题改短", domain.PermBypass}, {"再加一节交接", domain.PermAuto}, {"把旧的都删了", domain.PermBypass}} {
		cmd := mac.dispatched(n + 2)
		wantTurn(t, cmd, want.words, want.tier)
		wantTier(t, h, res.ThreadID, "bypass")
		mac.done(cmd)
	}
}

// A turn that somebody else takes over goes on in the tier it began with. The
// conversation stays in the one picked since.
func TestAChangeOfHandsLeavesThePickedTier(t *testing.T) {
	h, mac := ownerDesk(t)
	inSettings(t, h, "default")
	onlyThese(t, h, domain.HarnessCC, domain.HarnessFake)
	res := chat(t, h, "整理值班手册", map[string]string{"tier": "workhorse"})
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": first.CommandID, "cli_session_ref": "native"})
	tell(t, h, res.ThreadID, "换一档接着做", map[string]any{"permission_mode": "auto"})
	mac.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
	took := mac.dispatched(2)
	if took.Harness == first.Harness || took.PermissionMode != domain.PermDefault {
		t.Fatalf("%s goes on with %q in %s", took.Harness, took.UserPrompt, took.PermissionMode)
	}
	wantTier(t, h, res.ThreadID, "auto")
	mac.done(took)
	wantTurn(t, mac.dispatched(3), "换一档接着做", domain.PermAuto)
	wantTier(t, h, res.ThreadID, "auto")
}

// Words the owner got back, or that a busy device turned away, go out later. By
// then he may allow less than when he said them. That holds for a tier he chose
// with them as well.
func TestWhatGoesOutLaterGoesByWhatIsAllowedThen(t *testing.T) {
	again := func(t *testing.T, h *Hub, id domain.ThreadID, words string) {
		t.Helper()
		for _, w := range waitingIn(t, h, id) {
			if w.Text == words && w.Status == "unsent" {
				if got := webCall(t, h, "POST", "/api/v1/followups/"+w.ID+"/resend", nil, nil); got.Code != 200 {
					t.Fatalf("%d %s", got.Code, got.Body)
				}
				return
			}
		}
		t.Fatalf("%q was not given back: %+v", words, waitingIn(t, h, id))
	}
	for name, brought := range map[string]map[string]any{"said without a tier": nil, "said with a wider one": {"permission_mode": "bypass"}} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			res, first := firstTurn(t, h, mac)
			tell(t, h, res.ThreadID, "把旧的都删了", brought)
			tell(t, h, res.ThreadID, "先别自己动手", map[string]any{"permission_mode": "default"})
			mac.stopped(1)
			mac.killed(first)
			second := mac.dispatched(2)
			wantTurn(t, second, "先别自己动手", domain.PermDefault)
			mac.done(second)
			again(t, h, res.ThreadID, "把旧的都删了")
			wantTurn(t, mac.dispatched(3), "把旧的都删了", domain.PermDefault)
			wantTier(t, h, res.ThreadID, "default")
		})
	}
	for was, now := range map[string]string{"auto": "default", "default": "auto"} {
		t.Run("turned away by a busy device, then "+now, func(t *testing.T) {
			h, mac := ownerDesk(t)
			inSettings(t, h, was)
			res, first := firstTurn(t, h, mac)
			turnedAway(t.Context(), h, first.CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "session busy or node stopping"})
			wantWaiting(t, h, res.ThreadID, "held", "", "整理值班手册")
			if err := h.store.SetSystemState(t.Context(), tierKey(res.ThreadID), now); err != nil { // as when he picks it on the page
				t.Fatal(err)
			}
			flushAll(t, h)
			wantTurn(t, mac.dispatched(2), "整理值班手册", domain.PermissionMode(now))
			wantTier(t, h, res.ThreadID, now)
		})
	}
}

// What he asked for in a conversation is done with what he allows there by then. It
// had less when he asked, and gets more only if he picks that in this conversation.
func TestASpokenScheduleGoesByWhatIsAllowedThen(t *testing.T) {
	const ask, auto, full = domain.PermDefault, domain.PermAuto, domain.PermBypass
	for name, tc := range map[string]struct {
		settings, asked domain.PermissionMode
		picks           []domain.PermissionMode
		want            domain.PermissionMode
	}{
		"nothing changed":               {full, auto, nil, auto},
		"he allows less since":          {full, auto, []domain.PermissionMode{ask}, ask},
		"he allows more since":          {full, ask, []domain.PermissionMode{auto}, auto},
		"less, and then as before":      {full, auto, []domain.PermissionMode{ask, auto}, auto},
		"more, but not in general":      {auto, ask, []domain.PermissionMode{full}, auto},
		"the settings allow more now":   {full, ask, nil, ask},
		"the settings allow less now":   {ask, auto, nil, ask},
		"more, and then less than ever": {full, auto, []domain.PermissionMode{full, ask}, ask},
	} {
		t.Run(name, func(t *testing.T) {
			w := newTierDesk(t)
			inSettings(t, w.h, "auto")
			id, _ := w.conversation(tc.asked)
			task := w.scheduled(id, "把旧的都删了", noChoice)
			for _, tier := range tc.picks {
				tell(t, w.h, id, "只看一眼", picks(tier))
				w.mac.done(w.next())
			}
			inSettings(t, w.h, string(tc.settings))
			comesDue(t, w.h, task)
			if cmd := w.next(); !strings.HasPrefix(cmd.UserPrompt, "把旧的都删了") || cmd.PermissionMode != tc.want {
				t.Errorf("%q runs in %s, want %s", cmd.UserPrompt, cmd.PermissionMode, tc.want)
			}
		})
	}
}

// A sentence that comes without a tier takes the one there is. Nor does a
// program turn a conversation with what it asks for, at once or after waiting.
func TestOnlyWhatTheOwnerPicksTurnsAConversation(t *testing.T) {
	h, mac := ownerDesk(t)
	inSettings(t, h, "auto")
	res, first := firstTurn(t, h, mac)
	if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"thread_id": res.ThreadID, "prompt": "只看一眼", "permission_mode": "plan"}, notThePage); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	tell(t, h, res.ThreadID, "再加一节交接", nil)
	wantTier(t, h, res.ThreadID, "auto")
	mac.done(first)
	second := mac.dispatched(2)
	wantTurn(t, second, "只看一眼", domain.PermPlan)
	mac.done(second)
	wantTurn(t, mac.dispatched(3), "再加一节交接", domain.PermAuto)
	wantTier(t, h, res.ThreadID, "auto")
}

// If the tier of a conversation cannot be read, Alex asks first.
func TestATierThatCannotBeReadAsksFirst(t *testing.T) {
	h, mac := ownerDesk(t)
	inSettings(t, h, "bypass")
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.done(mac.dispatched(1))
	wantTier(t, h, res.ThreadID, "bypass")
	change := func(sql string) {
		t.Helper()
		if _, err := h.store.Writer().ExecContext(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	reads := func(when string) {
		t.Helper()
		if tier := tierOf(t.Context(), h, SendRequest{ThreadID: res.ThreadID}); tier != domain.PermDefault {
			t.Errorf("%s it runs in %s", when, tier)
		}
	}
	change("ALTER TABLE system_state RENAME TO lost")
	reads("while what the conversation has cannot be read")
	change("ALTER TABLE lost RENAME TO system_state")
	change("DELETE FROM system_state WHERE key='" + tierKey(res.ThreadID) + "'")
	change("ALTER TABLE sessions RENAME TO lost")
	reads("while its sessions cannot be read")
	change("ALTER TABLE lost RENAME TO sessions")
	// A sentence that ran like that does not turn the conversation.
	change("INSERT INTO system_state(key,value) VALUES('" + tierKey(res.ThreadID) + "','bypass')")
	if err := keepTier(t.Context(), h, SendRequest{ThreadID: res.ThreadID, ownerBinding: webOwner, PermissionMode: domain.PermDefault}, "", res.ThreadID); err != nil {
		t.Fatal(err)
	}
	wantTier(t, h, res.ThreadID, "bypass")
	if tier := tierOf(t.Context(), h, SendRequest{ThreadID: res.ThreadID}); tier != domain.PermBypass {
		t.Errorf("readable again it runs in %s", tier)
	}
}

// Alex sorts a sentence into a conversation only after it has come in. What a
// program may ask for depends on where the sentence ends up.
func TestAProgramGetsNoMoreRoomByNamingAConversation(t *testing.T) {
	for name, via := range map[string]func(*http.Request){"command line": notThePage, "says it is the page": func(r *http.Request) { r.Header.Del("Origin") }} {
		t.Run(name, func(t *testing.T) {
			for _, tier := range []string{"auto", "bypass"} {
				h, mac := ownerDesk(t)
				inSettings(t, h, "default")
				res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
				mac.done(mac.dispatched(1))
				inSettings(t, h, tier) // what a new conversation gets, so that nothing looks too wide before it is sorted
				send := func(path string, body map[string]any) *httptest.ResponseRecorder {
					body["permission_mode"] = tier
					return webCall(t, h, "POST", path, body, via)
				}
				for path, body := range map[string]map[string]any{
					"/api/v1/chat/send":   {"prompt": "把旧的都删了", "thread_id": res.ThreadID},
					"/api/v1/intake/send": {"prompt": string(res.ThreadID) + " 把旧的都删了"},
				} {
					if w := send(path, body); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "只能在网页上选") {
						t.Errorf("%s with %s: %d %s", path, tier, w.Code, w.Body)
					}
				}
				mac.noMore(1)
				wantTier(t, h, res.ThreadID, "default")
				if list := waitingIn(t, h, res.ThreadID); len(list) != 0 {
					t.Errorf("and yet it waits: %+v", list)
				}
				if n := threadCount(t, h); n != 1 {
					t.Errorf("%d conversations", n)
				}
			}
		})
	}
}

// The same for a sentence that waits its turn there.
func TestAProgramGetsNoMoreRoomByWaiting(t *testing.T) {
	h, mac := ownerDesk(t)
	inSettings(t, h, "default")
	res, _ := firstTurn(t, h, mac)
	inSettings(t, h, "bypass")
	if w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]any{"prompt": string(res.ThreadID) + " 把旧的都删了", "permission_mode": "bypass"}, notThePage); w.Code != http.StatusForbidden {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if list := waitingIn(t, h, res.ThreadID); len(list) != 0 {
		t.Errorf("%+v", list)
	}
}

// A sentence that Alex put in the wrong place, moved to a new conversation,
// begins it as any other would.
func TestAMovedSentenceBeginsByTheSettings(t *testing.T) {
	for _, tier := range []string{"default", "bypass"} {
		t.Run(tier, func(t *testing.T) {
			h, mac := ownerDesk(t)
			inSettings(t, h, "auto")
			d := sorted(t, h)
			a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			mac.rest(1)
			inSettings(t, h, tier)
			d.says(decide.Say, "整理值班手册", 0.9)
			sayOnWeb(viaLocal)(t, h, "", "把旧的都删了")
			wrong := mac.dispatched(2)
			wantTurn(t, wrong, "把旧的都删了", lesser(domain.PermissionMode(tier), domain.PermAuto))
			mac.done(wrong)
			code, res, body := move(t, h, routeOf(t, h, a.ThreadID, "把旧的都删了"), "")
			if code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			wantTurn(t, mac.dispatched(3), "把旧的都删了", domain.PermissionMode(tier))
			wantTier(t, h, res.ThreadID, tier)
			wantTier(t, h, a.ThreadID, "auto")
		})
	}
}
