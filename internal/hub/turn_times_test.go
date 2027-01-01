package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func timesOnPage(t *testing.T, h *Hub) (parts map[string]turnPart, turns []store.TurnTaking) {
	t.Helper()
	var got struct {
		Parts []turnPart
		Turns []store.TurnTaking
	}
	if w := webCall(t, h, "GET", "/api/v1/health/turns", nil, viaLocal); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	parts = map[string]turnPart{}
	for _, p := range got.Parts {
		parts[p.Part] = p
	}
	return parts, got.Turns
}

// From the click to the end, on a real device program: every part that there was has its
// time.
func TestWhereTheTimeOfATurnGoes(t *testing.T) {
	h, repo := newTestHub(t), t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "start"}} {
		if out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	slowDevice(t, h, t.TempDir())
	d := newDecider(t)
	d.pick = func(map[string]string, string) (string, float64) {
		time.Sleep(300 * time.Millisecond)
		return decide.New, 0.99
	}
	setClassifier(t, h, true, nil, d.candidate())
	began := time.Now()
	res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "整理值班手册", "harness": "fake", "cwd": repo}, viaLocal)
	clicked := time.Since(began).Milliseconds()
	waitForCondition(t, 20*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to be done")

	parts, turns := timesOnPage(t, h)
	if len(turns) != 1 || turns[0].ThreadID != res.ThreadID || turns[0].NodeID != "nod_mac" || turns[0].Harness != "fake" || turns[0].Status != "done" || len(turns[0].Attempts) != 1 {
		t.Fatalf("%+v", turns)
	}
	took := turns[0].Attempts[0]
	for _, part := range turnParts {
		_, known := took[part]
		if want := part != tookHandOn && part != tookDevice; known != want {
			t.Errorf("%s is there: %v, in %v", part, known, took)
		}
		if p := parts[part]; took[part] < 0 || p.Unknown != 0 || p.Count != 0 && *p.P50 != took[part] {
			t.Errorf("%s: %+v of %d", part, p, took[part])
		}
	}
	if took[tookJudge] < 300 {
		t.Errorf("the classifier took 300 ms, not %d", took[tookJudge])
	}
	if sum := took[tookJudge] + took[tookDirectory] + took[tookMemory] + took[tookOther] + took[tookSave]; sum > clicked {
		t.Errorf("%d ms are accounted for, and the click took %d", sum, clicked)
	}
	if w := webCall(t, h, "GET", "/api/v1/health/turns", nil, func(r *http.Request) { r.RemoteAddr = "203.0.113.7:1" }); w.Code == 200 {
		t.Error("anybody can read it")
	}
}

// Inside of a conversation the classifier is asked before the sentence gets to Send.
func TestTheTimeBeforeASentenceIsSentCounts(t *testing.T) {
	h, mac := ownerDesk(t)
	newStopDevice(t, h, "other")
	sorted(t, h)
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.done(mac.dispatched(1))
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to be done")
	sayOnWeb(viaLocal)(t, h, res.ThreadID, "再加一节交接")
	mac.dispatched(2)
	took := must(h.store.LatestTimes(t.Context(), 1))[0].Attempts[0]
	if _, counted := took[tookJudge]; !counted {
		t.Fatalf("%v", took)
	}
}

// What an older device does not tell is unknown and not zero, and each turn has its own.
func TestTimesOfAnOlderDeviceAreUnknown(t *testing.T) {
	h, mac := ownerDesk(t)
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	if next := sayOnWeb(viaLocal)(t, h, res.ThreadID, "再加一节交接"); !next.Held {
		t.Fatalf("%+v", next)
	}
	mac.done(first)
	second := mac.dispatched(2)
	mac.event(second.SessionID, protocol.EventSessionCompleted, ending(second, map[string]any{"took": map[string]int64{protocol.TurnGit: 700, protocol.TurnFirst: 2500, "something new": 1}}))
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "both turns to be done")

	parts, turns := timesOnPage(t, h)
	if len(turns) != 2 || len(turns[0].Attempts) != 1 || len(turns[1].Attempts) != 1 {
		t.Fatalf("%+v", turns)
	}
	told, silent := turns[0].Attempts[0], turns[1].Attempts[0]
	if _, strange := told["something new"]; strange || told[protocol.TurnGit] != 700 || told[protocol.TurnFirst] != 2500 {
		t.Errorf("the second: %v", told)
	}
	if _, waited := told[tookHandOn]; !waited {
		t.Errorf("the second followed the first: %v", told)
	}
	for _, part := range append([]string{tookHandOn}, protocol.TurnParts...) {
		if ms, known := silent[part]; known {
			t.Errorf("the first has %s: %d", part, ms)
		}
	}
	if p := parts[protocol.TurnGit]; p.Count != 1 || p.Unknown != 1 || *p.P50 != 700 {
		t.Errorf("%+v", p)
	}
	if p := parts[protocol.TurnWork]; p.Count != 0 || p.Unknown != 2 || p.P50 != nil {
		t.Errorf("%+v", p)
	}
}

// A step of a goal stays one instruction, whoever takes it over.
func TestEachAttemptAtAStepHasItsOwnTimes(t *testing.T) {
	d := newQuotaDesk(t, map[string]any{"harness": "cc"})
	mid := missionIn(t, d.h, project(t, d.h, "对账工具"))
	item := instruct(t, d.h, mid, "核对四月流水")
	d.runsOut(d.mac.dispatched(1), time.Hour)
	second := d.mac.dispatched(2)
	d.mac.answers(second, "四月流水相符")
	turns := must(d.h.store.LatestTimes(t.Context(), 1))
	if len(turns) != 1 || turns[0].ID != item.ID || len(turns[0].Attempts) != 2 {
		t.Fatalf("%+v", turns)
	}
	one, two := turns[0].Attempts[0], turns[0].Attempts[1]
	if one[store.TurnReady] == 0 || two[store.TurnReady] < one[store.TurnReady] {
		t.Errorf("one wrote over the other: %v %v", one, two)
	}
	if _, followed := two[tookHandOn]; !followed {
		t.Errorf("the second was handed on: %v", two)
	}
}

func TestATurnClockIsInOnePartAtATime(t *testing.T) {
	ctx := timed(t.Context())
	if timed(ctx) != ctx {
		t.Error("whoever comes next starts another clock")
	}
	pause := func() { time.Sleep(20 * time.Millisecond) }
	began := time.Now()
	func() {
		defer during(ctx, tookMemory)()
		pause()
		func() {
			defer during(ctx, tookJudge)()
			pause()
		}()
		pause()
	}()
	turnTo(ctx, tookSave)
	pause()
	got, all := readyToGo(ctx), time.Since(began).Milliseconds()
	if got[tookMemory] < 40 || got[tookJudge] < 20 || got[tookSave] < 20 || got[tookMemory]+got[tookJudge]+got[tookSave]+got[tookOther] > all {
		t.Errorf("%v of %d", got, all)
	}
	if again := readyToGo(ctx); again[tookMemory] != 0 || again[tookSave] != 0 {
		t.Errorf("another attempt begins with %v", again)
	}
	turnTo(context.Background(), tookSave) // nobody asks
	if got := readyToGo(timed(turnEnded(ctx))); got[tookOther] > 5 {
		t.Errorf("what follows has the time of the one before: %v", got)
	}
}
