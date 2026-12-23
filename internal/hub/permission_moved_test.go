package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// misplaced is a conversation in auto that Alex took a sentence from the home
// page for, together with the tier the owner had picked there.
func misplaced(t *testing.T, tier string) (*Hub, *stopDevice, *decider, domain.ThreadID, protocol.DispatchCommandParams) {
	t.Helper()
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.9)
	atHome(t, h, "把旧的都删了", map[string]string{"permission_mode": tier})
	cmd := mac.dispatched(2)
	if cmd.ThreadID != a.ThreadID {
		t.Fatalf("wrong fixture: %+v", cmd)
	}
	wantTurn(t, cmd, "把旧的都删了", domain.PermissionMode(tier))
	wantTier(t, h, a.ThreadID, tier)
	return h, mac, d, a.ThreadID, cmd
}

func moveAway(t *testing.T, h *Hub, from domain.ThreadID, words string) domain.ThreadID {
	t.Helper()
	code, res, body := move(t, h, routeOf(t, h, from, words), "")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	return res.ThreadID
}

// The owner picked a tier for a sentence on the home page. If Alex put that in
// the wrong conversation, the tier leaves it together with the sentence.
func TestAMovedSentenceTakesItsTierAlong(t *testing.T) {
	for _, tier := range []string{"bypass", "default"} {
		t.Run(tier, func(t *testing.T) {
			h, mac, _, id, wrong := misplaced(t, tier)
			to := moveAway(t, h, id, "把旧的都删了")
			wantTier(t, h, id, "auto")
			mac.stopped(1)
			mac.killed(wrong)
			wantTurn(t, mac.dispatched(3), "把旧的都删了", domain.PermAuto)
			wantTier(t, h, to, "auto") // by the settings
			tell(t, h, id, "再加一节交接", nil)
			wantTurn(t, mac.dispatched(4), "再加一节交接", domain.PermAuto)
		})
		t.Run(tier+", the Hub restarted since", func(t *testing.T) {
			h, mac, _, id, wrong := misplaced(t, tier)
			mac.done(wrong)
			h = rebootHub(t, h, mac)
			wantTier(t, h, id, tier)
			moveAway(t, h, id, "把旧的都删了")
			wantTier(t, h, id, "auto")
		})
		for _, picked := range []string{"auto", "default", "bypass"} {
			t.Run(tier+", then picked there: "+picked, func(t *testing.T) {
				h, mac, _, id, wrong := misplaced(t, tier)
				mac.done(wrong)
				tell(t, h, id, "再加一节交接", map[string]any{"permission_mode": picked})
				mac.done(mac.dispatched(3))
				moveAway(t, h, id, "把旧的都删了")
				wantTier(t, h, id, picked)
			})
		}
		t.Run(tier+", then something said there without a tier", func(t *testing.T) {
			h, mac, _, id, wrong := misplaced(t, tier)
			mac.done(wrong)
			tell(t, h, id, "再加一节交接", nil)
			next := mac.dispatched(3)
			wantTurn(t, next, "再加一节交接", domain.PermissionMode(tier))
			mac.done(next)
			moveAway(t, h, id, "把旧的都删了")
			wantTier(t, h, id, "auto")
		})
	}
}

// Two sentences each brought a tier. Whichever goes first, the conversation has
// that of the one still there, and in the end its own.
func TestMovedSentencesTakeTheirTiersInAnyOrder(t *testing.T) {
	for first, left := range map[string]string{"把旧的都删了": "default", "先列个清单": "bypass"} {
		t.Run(first, func(t *testing.T) {
			h, mac, _, id, wrong := misplaced(t, "bypass")
			mac.done(wrong)
			atHome(t, h, "先列个清单", map[string]string{"permission_mode": "default"})
			mac.done(mac.dispatched(3))
			wantTier(t, h, id, "default")
			moveAway(t, h, id, first)
			wantTier(t, h, id, left)
			moveAway(t, h, id, map[string]string{"把旧的都删了": "先列个清单", "先列个清单": "把旧的都删了"}[first])
			wantTier(t, h, id, "auto")
		})
	}
}

func TestTheTierOfASentenceThatIsNotThere(t *testing.T) {
	home := func(t *testing.T) (*Hub, *stopDevice, *decider, domain.ThreadID) {
		h, mac := ownerDesk(t)
		d := sorted(t, h)
		a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
		d.says(decide.Say, "整理值班手册", 0.9)
		return h, mac, d, a.ThreadID
	}
	t.Run("taken back while it waited", func(t *testing.T) {
		h, mac, _, id := home(t)
		first := mac.dispatched(1)
		mac.event(first.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": first.CommandID, "cli_session_ref": "native"})
		atHome(t, h, "把旧的都删了", map[string]string{"permission_mode": "bypass"})
		list := waitingIn(t, h, id)
		if len(list) != 1 {
			t.Fatalf("waiting: %+v", list)
		}
		wantTier(t, h, id, "bypass")
		if w := webCall(t, h, "DELETE", "/api/v1/followups/"+list[0].ID, nil, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		wantTier(t, h, id, "auto")
	})
	t.Run("could not be sent", func(t *testing.T) {
		h, mac, _, id := home(t)
		mac.rest(1)
		h.assets = NewAssetStore(h.store, t.TempDir(), 0)
		if w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]any{"prompt": "把旧的都删了", "permission_mode": "bypass", "asset_ids": []string{"ast_gone"}}, viaLocal); w.Code == 200 {
			t.Fatalf("wrong fixture: %s", w.Body)
		}
		wantTier(t, h, id, "auto")
	})
	t.Run("placed by the owner when asked", func(t *testing.T) {
		h, mac, d, id := home(t)
		mac.rest(1)
		d.says(decide.Say, "整理值班手册", 0.4)
		q := atHome(t, h, "把旧的都删了", map[string]string{"permission_mode": "bypass"}).Asking
		if code, body := pick(t, h, q.ID, decide.Say+"_"+string(id), viaLocal); code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		mac.done(mac.dispatched(2))
		wantTier(t, h, id, "bypass")
		moveAway(t, h, id, "把旧的都删了")
		wantTier(t, h, id, "auto")
	})
	t.Run("sent once more after a restart", func(t *testing.T) {
		h, mac, _, id := home(t)
		mac.rest(1)
		req := SendRequest{ThreadID: id, ExternalMsgID: "rte_1", placed: true, ownerBinding: webOwner, PermissionMode: domain.PermBypass}
		for range 2 {
			if err := keepTier(t.Context(), h, req, req.PermissionMode, id); err != nil {
				t.Fatal(err)
			}
		}
		wantTier(t, h, id, "bypass")
		if err := takeBackTier(t.Context(), h, id, "rte_1"); err != nil {
			t.Fatal(err)
		}
		wantTier(t, h, id, "auto")
	})
	t.Run("begun before tiers were kept", func(t *testing.T) {
		h, mac, _, id := home(t)
		mac.rest(1)
		if err := h.store.SetSystemState(t.Context(), tierKey(id), ""); err != nil {
			t.Fatal(err)
		}
		settle(t, h, "default")
		atHome(t, h, "把旧的都删了", map[string]string{"permission_mode": "bypass"})
		mac.done(mac.dispatched(2))
		moveAway(t, h, id, "把旧的都删了")
		wantTier(t, h, id, "auto")
	})
	// He had it open when he picked the tier.
	t.Run("said in the conversation itself", func(t *testing.T) {
		h, mac, _, id := home(t)
		mac.rest(1)
		atHome(t, h, "把旧的都删了", map[string]string{"permission_mode": "bypass", "thread_id": string(id)})
		mac.done(mac.dispatched(2))
		moveAway(t, h, id, "把旧的都删了")
		wantTier(t, h, id, "bypass")
	})
}
