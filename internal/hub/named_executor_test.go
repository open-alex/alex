package hub

import (
	"cmp"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// names has the classifier find Pi named in one sentence, that sure.
func (d *decider) names(sentence string, sure float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.where, d.sure, d.runs = map[string]string{sentence: "by Pi"}, sure, nil
}

func (d *decider) heardOfExecutors() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.runs)
}

// inPage says something in an open conversation, where the page sends along what
// the conversation runs on.
func inPage(t *testing.T, h *Hub, tid domain.ThreadID, text string, more map[string]any) SendResult {
	t.Helper()
	body := map[string]any{"harness": "cc", "node": "mac", "model": "opus", "effort": "high"}
	for k, v := range more {
		body[k] = v
	}
	return tell(t, h, tid, text, body)
}

func TestTheExecutorASentenceNamesTakesOver(t *testing.T) {
	h, mac := ownerDesk(t)
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
	if _, err := h.store.CreateAsset(t.Context(), domain.Asset{ID: "ast_1", Name: "预算.png", ContentType: "image/png", SizeBytes: 3, SHA256: "x", StoragePath: "x"}); err != nil {
		t.Fatal(err)
	}
	d := sorted(t, h)
	d.names("只是第一句", 1)
	a := inPage(t, h, "", "按这张图列预算", map[string]any{"asset_ids": []string{"ast_1"}})
	mac.rest(1)

	d.names("Pi 上次说的不对", 0) // only talked about
	d.where = nil
	if res := inPage(t, h, a.ThreadID, "Pi 上次说的不对", nil); res.Harness != domain.HarnessCC || res.OfferHarness != "" || d.heardOfExecutors() != 1 {
		t.Fatalf("%+v, asked %d times", res, d.heardOfExecutors())
	}
	mac.rest(2)
	for _, want := range []string{`"working_here": "Claude Code"`, "按这张图列预算"} {
		if !strings.Contains(d.runs[0], want) {
			t.Errorf("asked without %s: %s", want, d.runs[0])
		}
	}

	d.names("Pi 说不定行", 0.94) // it stays, and the owner is offered the other one
	if res := inPage(t, h, a.ThreadID, "Pi 说不定行", nil); res.Harness != domain.HarnessCC || res.OfferHarness != domain.HarnessPi {
		t.Fatalf("%+v", res)
	}
	mac.rest(3)

	if _, err := h.UpdateModelTier(t.Context(), "workhorse", domain.ModelTier{IsDefault: true, Candidates: []domain.ModelCandidate{{Harness: domain.HarnessCC, Effort: "high"}, {Harness: domain.HarnessPi, Model: "pi-own", Effort: "low"}}}); err != nil {
		t.Fatal(err)
	}
	d.names("继续让 Pi 看看", 0.95)
	res := inPage(t, h, a.ThreadID, "继续让 Pi 看看", nil)
	next := mac.dispatched(4)
	if next.Harness != domain.HarnessPi || next.Model != "pi-own" || next.Effort != "low" || len(next.Attachments) != 1 || !strings.Contains(next.LedgerBlock, "按这张图列预算") || res.OfferHarness != "" || !strings.Contains(res.Notice, "Claude Code 换成了 Pi") {
		t.Fatalf("%+v\n%+v", next, res)
	}
	mac.rest(4)

	// What the owner picked on the page needs no guessing.
	d.names("继续让 Pi 看看吧", 1)
	if res := inPage(t, h, a.ThreadID, "继续让 Pi 看看吧", map[string]any{"harness": "agy"}); res.Harness != domain.HarnessAgy || d.heardOfExecutors() != 0 {
		t.Fatalf("%+v, asked %d times", res, d.heardOfExecutors())
	}
}

func TestTheNamedExecutorWaitsForTheTurnThatRuns(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := inPage(t, h, "", "查一下登录为什么慢", nil)
	first := mac.dispatched(1)
	d.says("none", "", 1)
	d.names("让 Pi 去改", 1)
	if res := inPage(t, h, a.ThreadID, "让 Pi 去改", nil); !res.Held || mac.count(protocol.MethodSteerTurn) != 0 {
		t.Fatalf("%+v", res)
	}
	mac.done(first)
	if next := mac.dispatched(2); next.Harness != domain.HarnessPi || next.UserPrompt != "让 Pi 去改" {
		t.Fatalf("%+v", next)
	}
}

// "Stop, let Pi do it" is one sentence. The turn ends and Pi goes on.
func TestStoppingInFavourOfAnotherGoesOnWithIt(t *testing.T) {
	const said = "停，换 Pi 来做"
	for name, tc := range map[string]struct {
		say  func(t *testing.T, h *Hub, tid domain.ThreadID, text string) SendResult
		text string
		body map[string]any
		sure float64
		stop float64 // how sure it is of the stop, 1 if not set
		goes bool
		ends bool // the turn that ran is not stopped, Pi waits for its end
	}{
		"in its conversation":   {text: said, sure: 1, goes: true},
		"less sure of the stop": {text: said, sure: 1, stop: .70, goes: true},
		"not sure of the stop":  {text: said, sure: 1, stop: .69, goes: true, ends: true},
		"in the private chat": {text: said, sure: 1, goes: true, say: func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
			return tellFeishu(t, h, "om_1", text)
		}},
		"at home":                        {text: said, sure: 1, goes: true, say: func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult { return atHome(t, h, text, nil) }},
		"nobody named":                   {text: "停", sure: 1},
		"perhaps":                        {text: said, sure: 0.8},
		"another one picked on the page": {text: "停", sure: 1, body: map[string]any{"harness": "pi", "model": "", "effort": ""}},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			a := inPage(t, h, "", "迁移用户表", nil)
			first := mac.dispatched(1)
			mac.works(first, "cli-1")
			d.says(decide.Stop, "迁移用户表", cmp.Or(tc.stop, 1))
			d.names(said, tc.sure)
			var res SendResult
			if tc.say != nil {
				res = tc.say(t, h, a.ThreadID, tc.text)
			} else {
				res = inPage(t, h, a.ThreadID, tc.text, tc.body)
			}
			if tc.ends {
				if n := mac.count(protocol.MethodInterruptTurn); n != 0 {
					t.Errorf("the turn was stopped %d times", n)
				}
				mac.done(first)
			} else {
				mac.stopped(1)
				mac.killed(first)
			}
			if res.ThreadID != a.ThreadID || res.Held != tc.goes || (res.OfferHarness == domain.HarnessPi) != (tc.sure < 1) {
				t.Errorf("%+v", res)
			}
			if tc.goes {
				if next := mac.dispatched(2); next.ThreadID != a.ThreadID || next.Harness != domain.HarnessPi || !strings.HasPrefix(next.UserPrompt, said) || !strings.Contains(next.LedgerBlock, "迁移用户表") || !tc.ends && !strings.Contains(next.LedgerBlock, "接着做完") {
					t.Errorf("%+v", next)
				}
				return
			}
			waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), a.ThreadID) }, "the turn to be over")
			if n := mac.count(protocol.MethodDispatchCommand); n != 1 || res.RouteAction != "stopped" {
				t.Errorf("%d turns were begun, %+v", n, res)
			}
		})
	}
}

// The device is away and only it has Pi. It stops the turn when it is back, and
// Pi goes on there.
func TestStoppingInFavourOfAnotherWhileTheDeviceIsAway(t *testing.T) {
	const said = "停，换 Pi 来做"
	for name, tc := range map[string]struct {
		stop float64
		home bool
	}{"stops": {stop: 1}, "at home": {stop: 1, home: true}, "goes on after the turn": {}} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			a := inPage(t, h, "", "迁移用户表", nil)
			first := mac.dispatched(1)
			mac.works(first, "cli-1")
			d.says(decide.Stop, "迁移用户表", tc.stop)
			d.names(said, 1)
			mac.drop()
			waitForCondition(t, 5*time.Second, func() bool { return !h.nodes.IsOnline(mac.id) }, "the device to be away")
			var res SendResult
			if tc.home {
				res = atHome(t, h, said, nil)
			} else {
				res = inPage(t, h, a.ThreadID, said, nil)
			}
			if !res.Held || res.ThreadID != a.ThreadID {
				t.Fatalf("%+v", res)
			}
			mac.connect(first.SessionID)
			if tc.stop == 1 {
				mac.stopped(1)
				mac.killed(first)
			} else {
				mac.done(first)
			}
			if next := mac.dispatched(2); next.ThreadID != a.ThreadID || next.Harness != domain.HarnessPi || !strings.HasPrefix(next.UserPrompt, said) {
				t.Errorf("%+v", next)
			}
		})
	}
}

// New work for an executor that only an absent device has is not given to
// another one without a word.
func TestTheNamedExecutorIsAway(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	inPage(t, h, "", "迁移用户表", nil)
	mac.works(mac.dispatched(1), "cli-1")
	mac.drop()
	waitForCondition(t, 5*time.Second, func() bool { return !h.nodes.IsOnline(mac.id) }, "the device to be away")
	air := newStopDevice(t, h, "air", func(d *stopDevice, _ *domain.Node) {
		d.runs = []domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex}
	})
	const said = "用 Pi 查一下天气"
	d.says(decide.New, "", 1)
	d.names(said, 1)
	w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]any{"prompt": said, "tier": "workhorse", "permission_mode": "default"}, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "mac 不在线") || air.count(protocol.MethodDispatchCommand) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestNobodyWaitsForTheNameOfAnExecutor(t *testing.T) {
	h, mac := ownerDesk(t)
	d := newDecider(t)
	setClassifier(t, h, true, nil, d.candidate()) // never tried
	a := inPage(t, h, "", "查一下登录为什么慢", nil)
	mac.rest(1)
	d.names("让 Pi 去改", 1)
	if res := inPage(t, h, a.ThreadID, "让 Pi 去改", nil); res.Harness != domain.HarnessCC || d.heardOfExecutors() != 0 {
		t.Fatalf("%+v, asked %d times", res, d.heardOfExecutors())
	}
	mac.rest(2)

	d = sorted(t, h)
	d.hang = make(chan struct{})
	defer close(d.hang)
	began := time.Now()
	res := inPage(t, h, a.ThreadID, "让 Pi 去改", nil) // at rest
	mac.dispatched(3)
	if took := time.Since(began); res.Harness != domain.HarnessCC || took > placePatience+time.Second {
		t.Fatalf("%+v after %s", res, took)
	}
	began = time.Now()
	if res = inPage(t, h, a.ThreadID, "让 Pi 去改", nil); !res.Held && !res.Steered || time.Since(began) > placePatience+time.Second {
		t.Fatalf("%+v after %s", res, time.Since(began))
	}
}

// Whoever answers first may be one that was never tried, with a proven one behind
// it. What that one takes a name for moves nothing.
func TestOnlyAProvenJudgeHandsASentenceOver(t *testing.T) {
	h, mac := ownerDesk(t)
	untried, proven := newDecider(t), newDecider(t)
	v := setClassifier(t, h, true, nil, untried.candidate(), proven.candidate())
	tried(t, h, v.Candidates[1].ID)
	a := inPage(t, h, "", "查一下登录为什么慢", nil)
	mac.rest(1)
	untried.names("让 Pi 去改", 1)
	if res := inPage(t, h, a.ThreadID, "让 Pi 去改", nil); res.Harness != domain.HarnessCC || untried.heardOfExecutors() != 1 {
		t.Fatalf("%+v, asked %d times", res, untried.heardOfExecutors())
	}
}

// It takes over where the work is, if that device has it.
func TestTheNamedExecutorMayBeOnAnotherDevice(t *testing.T) {
	h, mac := ownerDesk(t)
	mac.drop()
	with := func(runs ...domain.HarnessKind) func(*stopDevice, *domain.Node) {
		return func(d *stopDevice, _ *domain.Node) { d.runs = runs }
	}
	other := newStopDevice(t, h, "a", with(domain.HarnessPi))
	both, single := newStopDevice(t, h, "both", with(domain.HarnessCC, domain.HarnessPi)), newStopDevice(t, h, "single", with(domain.HarnessCC))
	d := sorted(t, h)
	for _, tc := range []struct{ from, to *stopDevice }{{both, both}, {single, other}} {
		name := deviceName(tc.from.id)
		d.where = nil
		a := inPage(t, h, "", "查一下登录为什么慢", map[string]any{"node": name})
		tc.from.rest(1)
		d.names("让 Pi 去改", 1)
		if tc.from != tc.to {
			refused := refusedAt(t, h, map[string]any{"thread_id": a.ThreadID, "node": name, "prompt": "让 Pi 去改"})
			if !strings.Contains(refused, "\"node\":\"a\"") {
				t.Fatal(refused)
			}
			other.none(t)
			tc.from.noMore(1)
			name = deviceName(tc.to.id)
		}
		if res := inPage(t, h, a.ThreadID, "让 Pi 去改", map[string]any{"node": name}); res.NodeID != tc.to.id || res.Harness != domain.HarnessPi {
			t.Fatalf("from %s: %+v", name, res)
		}
	}
}

// The home page and Feishu send their default tier along. That is no choice.
func TestTheExecutorIsNamedOutsideAConversation(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	d.says(decide.New, "", 1)
	d.names("让 Pi 起草发布说明", 1)
	if res := atHome(t, h, "让 Pi 起草发布说明", nil); res.Harness != domain.HarnessPi {
		t.Fatalf("%+v", res)
	}
	mac.rest(1)

	d.names("用 Pi 算一遍账", 1)
	a := tellFeishu(t, h, "om_1", "用 Pi 算一遍账")
	mac.rest(2)
	if a.Harness != domain.HarnessPi {
		t.Fatalf("%+v", a)
	}
	d.says(decide.Say, "用 Pi 算一遍账", 1)
	d.names("", 0)
	d.where = nil
	if res := tellFeishu(t, h, "om_2", "再加一列合计"); res.ThreadID != a.ThreadID || res.Harness != domain.HarnessPi || res.SessionID != a.SessionID {
		t.Fatalf("it went back to the default: %+v", res)
	}
	mac.rest(3)
	d.says(decide.New, "", 1)
	d.names("也许该问 Pi", 0.8)
	if res := tellFeishu(t, h, "om_3", "也许该问 Pi"); res.Harness != domain.HarnessCC || !strings.Contains(res.Notice, "用 Pi 来做") {
		t.Fatalf("%+v", res)
	}
}

// The owner picked a tier for this sentence, and names an executor in it.
func TestTheNamedExecutorKeepsThePickedTier(t *testing.T) {
	h, mac := ownerDesk(t)
	tierHas(t, h, "workhorse", domain.ModelCandidate{Harness: domain.HarnessCC}, domain.ModelCandidate{Harness: domain.HarnessPi, Model: "pi-everyday", Effort: "low"}, domain.ModelCandidate{Harness: domain.HarnessAgy, Model: "agy-everyday"})
	tierHas(t, h, "frontier", domain.ModelCandidate{Harness: domain.HarnessCC, Model: "opus", Effort: "high"}, domain.ModelCandidate{Harness: domain.HarnessPi, Model: "pi-strongest", Effort: "high"})
	tierHas(t, h, "fast", domain.ModelCandidate{Harness: domain.HarnessCC, Model: "haiku"})
	d := sorted(t, h)
	for i, tc := range []struct{ tier, model, effort, told string }{
		{"workhorse", "pi-everyday", "low", ""},
		{"frontier", "pi-strongest", "high", ""},
		{"fast", "pi-everyday", "low", "没有 Pi"},
	} {
		text := "让 Pi 起草第几份说明 " + tc.tier
		d.says(decide.New, "", 1)
		d.names(text, 1)
		res := atHome(t, h, text, map[string]string{"tier": tc.tier})
		cmd := mac.dispatched(i + 1)
		if cmd.Harness != domain.HarnessPi || cmd.Model != tc.model || cmd.Effort != tc.effort || strings.Contains(res.Notice, "没有 Pi") != (tc.told != "") {
			t.Errorf("%s: %s %q %q, told %q", tc.tier, cmd.Harness, cmd.Model, cmd.Effort, res.Notice)
		}
		if said := openThread(t, h, res.ThreadID).said(); strings.Contains(said, "没有 Pi") != (tc.told != "") {
			t.Errorf("%s: the page shows %s", tc.tier, said)
		}
		mac.done(cmd)
	}
}

// An explicit tier and the daily primary can share a tier record while
// referring to different models. Switching executors must respect that choice.
func TestNamedExecutorRespectsDailyAndExplicitTier(t *testing.T) {
	h, mac := ownerDesk(t)
	tiers := savedModels(t.Context(), h)
	for i := range tiers {
		tier := &tiers[i]
		tier.IsDefault = tier.ID == "frontier"
		if tier.IsDefault {
			tier.Candidates = []domain.ModelCandidate{{Harness: "pi", Model: "explicit"}, {Harness: "cc", Model: "start"}}
			tier.Daily = &domain.ModelCandidate{Harness: "pi", Model: "daily"}
		}
	}
	if _, err := persistModels(t.Context(), h, tiers, "frontier"); err != nil {
		t.Fatal(err)
	}
	d := sorted(t, h)
	for i, tc := range []struct{ tier, model string }{{"frontier", "explicit"}, {"default", "daily"}} {
		first := tell(t, h, "", "在当前档位开始", map[string]any{"node": "mac", "tier": tc.tier, "harness": "cc"})
		mac.rest(i*2 + 1)
		d.names("让 Pi 接手", 1)
		tell(t, h, first.ThreadID, "让 Pi 接手", nil)
		if got := mac.rest(i*2 + 2); got.Harness != "pi" || got.Model != tc.model {
			t.Fatalf("tier %s: got %s %s", tc.tier, got.Harness, got.Model)
		}
	}
}
