package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func pickSplitPart(t *testing.T, h *Hub, id string, revision, part int, to string, via func(*http.Request)) (int, string) {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/routes/"+id+"/pick", map[string]any{"choice": "change_part", "part": part, "to": to, "revision": revision}, via)
	return w.Code, w.Body.String()
}
func sendSplitAt(t *testing.T, h *Hub, id string, revision int) (int, string) {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/routes/"+id+"/pick", map[string]any{"choice": decide.Split, "revision": revision}, viaDomain)
	return w.Code, w.Body.String()
}

func TestSplitSelectBeforeSending(t *testing.T) {
	h, mac := ownerDesk(t)
	existing := func(n int, title string, mode domain.PermissionMode) domain.ThreadID {
		id := chat(t, h, title, withCC(map[string]string{"permission_mode": string(mode)})).ThreadID
		mac.done(mac.dispatched(n))
		settled(t, h, id)
		return id
	}
	first := existing(1, "骑行路线", domain.PermDefault)
	second := existing(2, "展馆参观", domain.PermAuto)
	splitClassifier(t, h, nil)
	const a, b = "核对骑行路线，", "整理参观时间。两份都用中文"
	asked := atHome(t, h, a+b, withCC(nil)).Asking
	if asked == nil {
		t.Fatal("missing preview")
	}
	choose := func(rev, index int, to string, status int) {
		t.Helper()
		if code, body := pickSplitPart(t, h, asked.ID, rev, index, to, viaDomain); code != status {
			t.Fatalf("changing part %d: %d %s", index, code, body)
		}
	}
	if code, _ := pickSplitPart(t, h, asked.ID, 0, 1, "say_"+string(first), noOwner); code == 200 {
		t.Fatal("a program edited the owner's route")
	}
	choose(0, 1, "say_"+string(first), 200)
	choose(0, 2, "say_"+string(second), 409)
	choose(1, 2, "say_"+string(first), 409)
	choose(1, 2, "stop_"+string(second), 409)
	choose(1, 2, decide.StopAll, 409)
	choose(1, 2, "say_thr_unknown", 409)
	choose(1, 2, "say_"+string(second), 200)
	choices := waitingOnPage(t, h, viaDomain)
	if len(choices) != 1 || choices[0].Parts[0].Choice != "say_"+string(first) || choices[0].Parts[1].Choice != "say_"+string(second) {
		t.Fatal(choices)
	}
	if code, _ := sendSplitAt(t, h, asked.ID, 0); code == 200 {
		t.Fatal("a stale tab sent the changed route")
	}
	if _, _, err := pickRoute(t.Context(), h, asked.ID, routePick{Choice: decide.Split}, SendRequest{ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}); err == nil {
		t.Fatal("a card sent the web-only split")
	}
	mac.noMore(2)
	h = rebootHub(t, h, mac)
	if code, body := sendSplitAt(t, h, asked.ID, 2); code != 200 {
		t.Fatal(code, body)
	}
	for i, dest := range []domain.ThreadID{first, second} {
		cmd := mac.dispatched(i + 3)
		if cmd.ThreadID != dest || cmd.PermissionMode != []domain.PermissionMode{domain.PermDefault, domain.PermAuto}[i] {
			t.Fatalf("part %d went to %s in %s", i+1, cmd.ThreadID, cmd.PermissionMode)
		}
		has(t, cmd.UserPrompt, "本段原话：\n"+[]string{a, b}[i]+"\n", a+b)
		mac.done(cmd)
	}
	if code, _ := sendSplitAt(t, h, asked.ID, 2); code == 200 {
		t.Fatal("a second tap sent both parts again")
	}
	mac.noMore(4)
}

func TestSplitRejectsClosedDestination(t *testing.T) {
	h, mac := ownerDesk(t)
	first := chat(t, h, "展览资料", withCC(nil)).ThreadID
	mac.done(mac.dispatched(1))
	settled(t, h, first)
	splitClassifier(t, h, nil)
	ask := atHome(t, h, "查场地，另整理展览资料", withCC(nil)).Asking
	if ask == nil {
		t.Fatal("missing preview")
	}
	if code, body := pickSplitPart(t, h, ask.ID, 0, 2, "say_"+string(first), viaDomain); code != 200 {
		t.Fatal(code, body)
	}
	away := true
	if err := h.store.ChangeThread(t.Context(), first, "", &away); err != nil {
		t.Fatal(err)
	}
	if code, _ := sendSplitAt(t, h, ask.ID, 1); code == 200 {
		t.Fatal("sent into an archived conversation")
	}
	mac.noMore(1)
	if code, body := pickSplitPart(t, h, ask.ID, 1, 2, decide.New, viaDomain); code != 200 {
		t.Fatal(code, body)
	}
	if code, body := sendSplitAt(t, h, ask.ID, 2); code != 200 {
		t.Fatal(code, body)
	}
	if a, b := mac.dispatched(2), mac.dispatched(3); a.ThreadID == first || b.ThreadID == first || a.ThreadID == b.ThreadID {
		t.Fatal("a new conversation was not new")
	}
}

func TestSplitUnsentChoicesBoundToPreview(t *testing.T) {
	h, mac := ownerDesk(t)
	splitClassifier(t, h, nil)
	ask := atHome(t, h, "看看天气，另查船票", withCC(nil)).Asking
	if ask == nil {
		t.Fatal("missing preview")
	}
	later := chat(t, h, "后开的对话", withCC(nil))
	mac.done(mac.dispatched(1))
	if code, _ := pickSplitPart(t, h, ask.ID, 0, 1, "say_"+string(later.ThreadID), viaDomain); code == 200 {
		t.Fatal("injected destination")
	}
	_, w, err := waitingFor(t.Context(), h, ask.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(w.Question)
	if strings.Contains(string(raw), string(later.ThreadID)) {
		t.Fatal("preview grew a destination it never offered")
	}
	mac.noMore(1)
}

// A route correction cannot lift the limit attached to the original piece,
// take the destination's bypass tier, or change the destination's usual tier.
func TestSplitPreservesPermissionAcrossChanges(t *testing.T) {
	d := newTierDesk(t)
	askID, _ := d.conversation(domain.PermDefault)
	fullID, _ := d.conversation(domain.PermBypass)
	splitClassifier(t, d.h, nil)
	q := atHome(t, d.h, "整理出行清单，另查开馆时间", withCC(nil)).Asking
	if q == nil {
		t.Fatal("missing preview")
	}
	for i, id := range []domain.ThreadID{askID, fullID} {
		if code, body := pickSplitPart(t, d.h, q.ID, i, 1, "say_"+string(id), viaDomain); code != 200 {
			t.Fatal(code, body)
		}
	}
	if code, body := sendSplitAt(t, d.h, q.ID, 2); code != 200 {
		t.Fatal(code, body)
	}
	// A hosted project serializes writers even though the destinations differ.
	first := d.next()
	d.mac.done(first)
	second := d.next()
	d.mac.done(second)
	if first.ThreadID != fullID || first.PermissionMode != domain.PermDefault || second.PermissionMode != domain.PermAuto {
		t.Fatalf("the switch changed the scope: %s, %s", first.PermissionMode, second.PermissionMode)
	}
	wantTier(t, d.h, fullID, string(domain.PermBypass))
	wantTier(t, d.h, askID, string(domain.PermDefault))
	// The narrower limit also follows a post-send correction.
	w := webCall(t, d.h, "POST", "/api/v1/routes/"+partID(q.ID, 0)+"/move", map[string]string{"thread_id": ""}, viaDomain)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	changed := d.next()
	if changed.PermissionMode != domain.PermDefault || changed.ThreadID == fullID || changed.ThreadID == askID {
		t.Fatalf("correction escaped its limit: %s %s", changed.PermissionMode, changed.ThreadID)
	}
}

func TestSplitMergeChecksOriginalDestination(t *testing.T) {
	h, mac := ownerDesk(t)
	first := chat(t, h, "骑行攻略", withCC(nil))
	mac.done(mac.dispatched(1))
	settled(t, h, first.ThreadID)
	a, b := "整理骑行路线，", "另查展览"
	here := partAnswer{decide.Say + "_T1", .999}
	splitClassifier(t, h, map[string]partAnswer{a + b: here, a: here})
	q := atHome(t, h, a+b, withCC(nil)).Asking
	if q == nil {
		t.Fatal("missing preview")
	}
	merged := labelled(t, q, "合成一件")
	if merged != "say_"+string(first.ThreadID) {
		t.Fatalf("merge destination %s", merged)
	}
	away := true
	if err := h.store.ChangeThread(t.Context(), first.ThreadID, "", &away); err != nil {
		t.Fatal(err)
	}
	if code, _ := pick(t, h, q.ID, merged, viaDomain); code == 200 {
		t.Fatal("a merge reopened a closed destination")
	}
	mac.noMore(1)
}

func TestSplitMovedPartCannotLoseSiblingOrUseClosedDestination(t *testing.T) {
	h, mac := ownerDesk(t)
	old := chat(t, h, "旧计划", withCC(nil))
	mac.done(mac.dispatched(1))
	settled(t, h, old.ThreadID)
	splitClassifier(t, h, nil)
	ask := atHome(t, h, "整理骑行清单，另查展期。都用中文", withCC(nil)).Asking
	if ask == nil {
		t.Fatal("missing preview")
	}
	if code, body := pick(t, h, ask.ID, decide.Split, viaDomain); code != 200 {
		t.Fatal(code, body)
	}
	mac.done(mac.dispatched(2))
	mac.done(mac.dispatched(3))
	away := true
	if err := h.store.ChangeThread(t.Context(), old.ThreadID, "", &away); err != nil {
		t.Fatal(err)
	}
	move := func(to domain.ThreadID) int {
		return webCall(t, h, "POST", "/api/v1/routes/"+partID(ask.ID, 0)+"/move", map[string]any{"thread_id": to}, viaDomain).Code
	}
	if move(old.ThreadID) == 200 {
		t.Fatal("moved a part to an archived conversation")
	}
	if _, err := h.store.RecallMessageByExternalID(t.Context(), partID(ask.ID, 1)); err != nil {
		t.Fatal(err)
	}
	if move("") == 200 {
		t.Fatal("moved a part without its complete context")
	}
	mac.noMore(3)
}

func TestSplitTimelineKeepsQuestionBeforeAnswers(t *testing.T) {
	first := &timelineRow{Kind: "said", ID: "moved-first", Text: "先看清单，", Thread: timelineThread{ID: "new"}, Route: &timelineRoute{Route: store.Route{ID: "rte_new.from.rte_parent.part1", Choice: decide.New}, Movable: true}}
	second := &timelineRow{Kind: "said", ID: "second", Text: "另查展览", Thread: timelineThread{ID: "old"}, Route: &timelineRoute{Route: store.Route{ID: "rte_parent.part2", Choice: decide.New}, Movable: true}}
	answer := &timelineRow{Kind: "answer", ID: "second-answer"}
	for _, missing := range []*timelineRow{nil, {Kind: "said", ID: "recalled", Route: second.Route, line: store.TalkLine{Gone: true}}, {Kind: "said", ID: "from another page", Route: &timelineRoute{Route: store.Route{ID: "rte_other.part2"}, Movable: true}}} {
		rows := []*timelineRow{first}
		if missing != nil {
			rows = append(rows, missing)
		}
		if len(togetherOnTimeline(rows)) != len(rows) || first.Also != nil || first.Text != "先看清单，" {
			t.Fatal("joined a part not available on this page")
		}
	}
	got := togetherOnTimeline([]*timelineRow{second, answer, first})
	if len(got) != 2 || got[1] != answer || got[0].Text != "先看清单，另查展览" || got[0].ID != first.ID || got[0].Route.ID != "rte_new.from.rte_parent.part1" || got[0].Also == nil || got[0].Also.ID != second.ID || got[0].Also.Thread.ID != second.Thread.ID {
		t.Fatal("moving the first part put a reply before the question or swapped destinations")
	}
}

func TestSplitDoesNotAcceptAnOldSessionOrAChangedAudience(t *testing.T) {
	h, mac := ownerDesk(t)
	one := chat(t, h, "私人工作", withCC(nil))
	mac.done(mac.dispatched(1))
	settled(t, h, one.ThreadID)
	splitClassifier(t, h, nil)
	q := atHome(t, h, "整理骑行手册，另查展期", withCC(nil)).Asking
	if q == nil {
		t.Fatal("missing preview")
	}
	target := "say_" + string(one.ThreadID)
	expired := func(r *http.Request) {
		viaDomain(r)
		r.Header.Del("Cookie")
		r.AddCookie(&http.Cookie{Name: ownerCookieName, Value: "expired-signin"})
	}
	if code, _ := pickSplitPart(t, h, q.ID, 0, 1, target, expired); code == 200 {
		t.Fatal("expired owner browser changed the destination")
	}
	if code, body := pickSplitPart(t, h, q.ID, 0, 1, target, viaDomain); code != 200 {
		t.Fatal(code, body)
	}
	if _, err := h.store.Writer().ExecContext(t.Context(), "UPDATE chats SET trust_domain='ext:room:test' WHERE id=(SELECT chat_id FROM threads WHERE id=?)", one.ThreadID); err != nil {
		t.Fatal(err)
	}
	if code, _ := sendSplitAt(t, h, q.ID, 1); code == 200 {
		t.Fatal("the selected conversation is now shared")
	}
	for _, w := range waitingOnPage(t, h, viaDomain) {
		raw, _ := json.Marshal(w)
		if strings.Contains(string(raw), "私人工作") {
			t.Fatal("displayed a stale private title on a shared route")
		}
	}
	mac.noMore(1)
}

func TestSplitMovedCopyCannotReviveRecalledWords(t *testing.T) {
	h, mac := ownerDesk(t)
	splitClassifier(t, h, nil)
	whole := "查展览时间，另整理日志。只给我看"
	ask := atHome(t, h, whole, withCC(nil)).Asking
	if ask == nil {
		t.Fatal("missing preview")
	}
	if code, body := pick(t, h, ask.ID, decide.Split, viaDomain); code != 200 {
		t.Fatal(code, body)
	}
	mac.done(mac.dispatched(1))
	mac.done(mac.dispatched(2))
	move := func(id string) int {
		return webCall(t, h, "POST", "/api/v1/routes/"+id+"/move", map[string]string{"thread_id": ""}, viaDomain).Code
	}
	if move(partID(ask.ID, 0)) != 200 {
		t.Fatal("first correction failed")
	}
	first := mac.dispatched(3)
	mac.done(first)
	if move(partID(ask.ID, 1)) != 200 {
		t.Fatal("second correction failed")
	}
	second := mac.dispatched(4)
	has(t, second.UserPrompt, whole)
	mac.done(second)
	latest := func(id domain.ThreadID) string {
		for _, m := range messagesIn(t, h, id) {
			if m.SenderType == "user" {
				return m.ExternalMsgID
			}
		}
		t.Fatal("no moved message")
		return ""
	}
	if _, err := h.store.RecallMessageByExternalID(t.Context(), latest(first.ThreadID)); err != nil {
		t.Fatal(err)
	}
	if move(latest(second.ThreadID)) == 200 {
		t.Fatal("the withdrawn copy was reconstructed from a superseded route")
	}
	mac.noMore(4)
}
