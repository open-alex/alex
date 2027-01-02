package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// decider is a decision service that answers what a test tells it to. Until
// then it knows the right answers to the built-in sentences.
type decider struct {
	url string

	mu    sync.Mutex
	pick  func(means map[string]string, said string) (string, float64)
	down  bool
	hang  chan struct{}
	asked []map[string]string // the options of each question
	state []string
	keys  []string
	where map[string]string   // a sentence and what the device or project it names is called
	wards []map[string]string // the devices and projects it was asked about
	runs  []string            // the states in which it was asked for an executor
	sure  float64             // of what a sentence names, 0.9 if not set
	order string              // whether a sentence is an order to stop, asked beside the choice
	seen  []string            // what it was shown for that
	look  string              // whether a sentence wants to see the progress or the product changed, asked before a progress card
	act   string              // whether a sentence only asks how the tasks stand or wants something done about them, asked after look
	joins []string            // sentences that belong to what was said right before them
	along []string            // what it was shown for that
	goals []string            // sentences that want something seen through
	back  []map[string]string // the conversations from further back it was asked about
}

// Only the fixed answer key is shared. Every mock still has its own
// endpoint, calls, fault injection, and runs the actual classifier trial.
var builtInAnswers = sync.OnceValue(func() map[string]string {
	right := map[string]string{}
	for _, c := range decide.Cases() {
		state, err := json.MarshalIndent(c.State, "", " ")
		if err != nil {
			panic(err)
		}
		right[string(state)] = c.Want[0]
	}
	return right
})

func newDecider(t *testing.T) *decider {
	t.Helper()
	d := &decider{}
	right := builtInAnswers()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			State     string `json:"state"`
			Questions map[string]struct {
				Criteria map[string]string `json:"criteria"`
			} `json:"questions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
		}
		if _, ok := q.Questions[decide.Privacy]; ok { // about an answer for a group, in which it finds nothing
			answers := map[string]any{}
			for name := range q.Questions {
				answers[name] = map[string]any{"choice": "no", "probabilities": map[string]float64{"no": 0.96}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"answers": answers})
			return
		}
		if _, ok := q.Questions["act"]; !ok {
			answers := map[string]any{}
			d.mu.Lock()
			defer d.mu.Unlock()
			if _, commit := q.Questions[decide.Kept]; commit && d.down {
				http.Error(w, q.State, http.StatusBadGateway)
				return
			}
			for name, one := range q.Questions {
				switch name {
				case decide.Device, decide.Project, decide.Repository:
					d.wards = append(d.wards, one.Criteria)
				case decide.Executor:
					d.runs = append(d.runs, q.State)
				case "goes_with":
					d.along = append(d.along, q.State)
				case "earlier":
					d.back = append(d.back, one.Criteria)
				case "where", "look_or_change", "look_or_act", "through", decide.Split: // comes at the same time as the one below, with nothing but the sentence
				default:
					d.seen = append(d.seen, q.State)
				}
			}
			if hang := d.hang; hang != nil {
				d.mu.Unlock()
				select {
				case <-hang:
				case <-r.Context().Done():
				}
				d.mu.Lock()
			}
			for name, one := range q.Questions {
				choice := "unsaid"
				for id, means := range one.Criteria {
					for said, called := range d.where {
						if strings.Contains(q.State, said) && strings.Contains(means, called) {
							choice = id
						}
					}
				}
				sure := cmp.Or(d.sure, 0.9)
				if name == "goes_with" {
					var said struct {
						Message string `json:"new_message"`
					}
					_ = json.Unmarshal([]byte(q.State), &said)
					if choice = "separate"; slices.Contains(d.joins, said.Message) {
						choice = "together"
					}
				}
				if name == "through" {
					if choice = "once"; slices.ContainsFunc(d.goals, func(said string) bool { return strings.Contains(q.State, said) }) {
						choice = "until_done"
					}
				}
				if d.order != "" && name == "order" {
					choice, sure = d.order, 0.99
				}
				if d.look != "" && name == "look_or_change" {
					choice, sure = d.look, 0.99
				}
				if d.act != "" && name == "look_or_act" {
					choice, sure = d.act, 0.99
				}
				answers[name] = map[string]any{"choice": choice, "confidence": sure, "probabilities": map[string]float64{choice: sure}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"answers": answers})
			return
		}
		means := q.Questions["act"].Criteria
		d.mu.Lock()
		d.asked, d.state, d.keys = append(d.asked, means), append(d.state, q.State), append(d.keys, r.Header.Get("Authorization"))
		pick, down, hang := d.pick, d.down, d.hang
		d.mu.Unlock()
		if hang != nil {
			select {
			case <-hang:
			case <-r.Context().Done():
			}
		}
		if down {
			http.Error(w, q.State, http.StatusBadGateway)
			return
		}
		choice, sure := right[q.State], 0.99
		if pick != nil {
			var world struct {
				Said string `json:"new_message"`
			}
			_ = json.Unmarshal([]byte(q.State), &world)
			choice, sure = pick(means, world.Said)
			if _, only := means["none"]; only && means[choice] == "" {
				choice = "none"
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{"act": map[string]any{
			"choice": choice, "confidence": sure, "probabilities": map[string]float64{choice: sure}}}, "usage": map[string]int{"input_tokens": 700}})
	}))
	t.Cleanup(srv.Close)
	d.url = srv.URL + "/v1/systemone"
	return d
}

// says makes every following question come out the same. about narrows the
// option to the conversation with that title.
func (d *decider) says(verb, about string, sure float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pick = func(means map[string]string, _ string) (string, float64) { return option(means, verb, about), sure }
}

func option(means map[string]string, verb, about string) string {
	for id, m := range means {
		if about != "" && strings.HasPrefix(id, verb+"_T") && strings.Contains(m, about) {
			return id
		}
	}
	return verb
}

// knows gives each sentence its own meaning, a verb and perhaps the title of a
// conversation. Any other sentence is something new.
func (d *decider) knows(meant map[string][2]string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pick = func(means map[string]string, said string) (string, float64) {
		m, ok := meant[said]
		if !ok {
			return decide.New, 1
		}
		return option(means, m[0], m[1]), 1
	}
}

// progressAsked turns on a classifier that takes these sentences for a
// question about all of the work.
func progressAsked(t *testing.T, h *Hub, sentences ...string) {
	t.Helper()
	meant := map[string][2]string{}
	for _, s := range sentences {
		meant[s] = [2]string{decide.Overall}
	}
	sorted(t, h).knows(meant)
}

func (d *decider) questions() []map[string]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.asked)
}

func (d *decider) candidate() map[string]any {
	return map[string]any{"endpoint": d.url, "model": "test-model"}
}

// rest lets the nth turn come to its end.
func (d *stopDevice) rest(n int) protocol.DispatchCommandParams {
	d.t.Helper()
	cmd := d.dispatched(n)
	d.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	return cmd
}

func setClassifier(t *testing.T, h *Hub, on bool, keys map[string]string, candidates ...map[string]any) classifierView {
	t.Helper()
	w := webCall(t, h, "PUT", "/api/v1/classifier", map[string]any{"on": on, "candidates": candidates, "keys": keys}, nil)
	var v classifierView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return v
}

func tried(t *testing.T, h *Hub, id string) classifierView {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/classifier/"+id+"/try", nil, nil)
	var v classifierView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return v
}

// sorted turns the classifier on with a candidate that passed its trial.
func sorted(t *testing.T, h *Hub) *decider {
	t.Helper()
	d := newDecider(t)
	v := setClassifier(t, h, true, nil, d.candidate())
	v = tried(t, h, v.Candidates[0].ID)
	if got := v.Candidates[0].Trial; got == nil || got.Right != 20 || got.Of != 20 || got.WrongStops != 0 || got.Problem != "" {
		t.Fatalf("trial: %+v", got)
	}
	d.mu.Lock()
	d.asked, d.state, d.keys = nil, nil, nil
	d.mu.Unlock()
	return d
}

func recentRoute(t *testing.T, h *Hub) routeView {
	t.Helper()
	v := viewClassifier(t.Context(), h, readClassifier(t.Context(), h))
	if len(v.Recent) == 0 {
		t.Fatal("no record of the choice")
	}
	return v.Recent[0]
}

func TestClassifierStartsOff(t *testing.T) {
	h, mac := ownerDesk(t)
	w := webCall(t, h, "GET", "/api/v1/classifier", nil, nil)
	if got := strings.TrimSpace(w.Body.String()); got != `{"on":false,"candidates":[],"recent":[]}` {
		t.Fatal(got)
	}
	d := newDecider(t)
	setClassifier(t, h, false, nil, d.candidate())
	work := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.dispatched(1)
	if res := sayOnWeb(viaLocal)(t, h, "", "再加一节交接"); res.ThreadID != work.ThreadID || res.RouteBackend != byRule {
		t.Fatalf("%+v", res)
	}
	if n := len(d.questions()); n != 0 {
		t.Fatalf("asked %d times while off", n)
	}
	if v := setClassifierErr(t, h, map[string]any{"on": true}); !strings.Contains(v, "先加一个候选") {
		t.Fatal(v)
	}
}

func setClassifierErr(t *testing.T, h *Hub, body map[string]any) string {
	t.Helper()
	w := webCall(t, h, "PUT", "/api/v1/classifier", body, nil)
	if w.Code != 400 {
		t.Fatalf("accepted: %d %s", w.Code, w.Body)
	}
	return w.Body.String()
}

// No tier takes the classifier and the classifier takes no work, so nothing the
// owner asks for can end up on a model that only picks options.
func TestClassifierDoesNoWork(t *testing.T) {
	h, _ := ownerDesk(t)
	sorted(t, h)
	if tiers := h.GetModelTiers(t.Context()); slices.ContainsFunc(tiers, func(m domain.ModelTier) bool { return m.ID == classifierKey }) {
		t.Fatalf("%+v", tiers)
	}
	for name, one := range map[string]map[string]any{
		"没有模型名":       {"endpoint": "http://127.0.0.1:1/v1/systemone"},
		"不能只答一次的执行器":  {"harness": "pi", "model": "x"},
		"没有加密的外部地址":   {"endpoint": "http://example.org/v1/systemone", "model": "x"},
		"地址没有写到接口":    {"endpoint": "https://example.org", "model": "x"},
		"地址里带着用户名和密码": {"endpoint": "https://a:b@example.org/v1/systemone", "model": "x"},
	} {
		if got := setClassifierErr(t, h, map[string]any{"on": true, "candidates": []any{one}}); !strings.Contains(got, "第 1 个候选") {
			t.Errorf("%s: %s", name, got)
		}
	}
	if c := readClassifier(t.Context(), h); !c.On || len(c.Candidates) != 1 {
		t.Fatalf("a refused change was kept: %+v", c)
	}
}

func TestClassifierDecidesWhereASentenceGoes(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			mac.rest(1)
			b := chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
			running := mac.dispatched(2)

			// Not to the one used last.
			d.says(decide.Say, "整理值班手册", 0.9)
			if res := tell(t, h, "", "再加一节交接"); res.ThreadID != a.ThreadID || res.RouteBackend != "test-model" || res.RouteConfidence != 0.9 {
				t.Fatalf("%+v", res)
			}
			mac.rest(3)
			if got := recentRoute(t, h); got.Choice != decide.Say || got.Title != "整理值班手册" || got.By != "test-model" || got.Asked {
				t.Fatalf("%+v", got)
			}
			if raw, _ := json.Marshal(recentRoute(t, h)); strings.Contains(string(raw), "再加一节交接") {
				t.Fatal("the record repeats what was said")
			}
			d.says(decide.New, "", 0.9)
			c := tell(t, h, "", "翻译一段话")
			if c.ThreadID == a.ThreadID || c.ThreadID == b.ThreadID || c.RouteAction != "new_session" {
				t.Fatalf("%+v", c)
			}
			if n := mac.count(protocol.MethodInterruptTurn); n != 0 {
				t.Fatalf("%d were stopped", n)
			}
			d.says(decide.Stop, "核对发布清单", 0.97)
			if res := tell(t, h, "", "清单那个别弄了"); res.ThreadID != b.ThreadID || res.RouteAction != "stopped" || !strings.Contains(res.StatusText, "核对发布清单") {
				t.Fatalf("%+v", res)
			}
			if p := mac.stopped(1); p.SessionID != running.SessionID {
				t.Fatalf("stopped %s, want %s", p.SessionID, running.SessionID)
			}
		})
	}
}

func TestSmallTalkSharesOneConversation(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			work := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			mac.rest(1)
			d.says(decide.Chat, "", 0.9)
			first := tell(t, h, "", "珠峰有多高")
			if first.ThreadID == work.ThreadID || first.RouteAction != "new_session" {
				t.Fatalf("%+v", first)
			}
			if th, err := h.store.GetThread(t.Context(), first.ThreadID); err != nil || th.Title != "闲聊" {
				t.Fatalf("%q %v", th.Title, err)
			}
			mac.rest(2)
			// Work in between makes no difference.
			d.says(decide.Say, "整理值班手册", 0.9)
			tell(t, h, "", "再加一节交接")
			mac.rest(3)
			d.says(decide.Chat, "", 0.9)
			if next := tell(t, h, "", "晚饭吃什么好"); next.ThreadID != first.ThreadID || next.RouteAction != "append_warm" {
				t.Fatalf("%+v", next)
			}
			// It is busy, so the next one does not wait for it.
			other := tell(t, h, "", "讲个笑话")
			if other.ThreadID == first.ThreadID || other.ThreadID == work.ThreadID {
				t.Fatalf("%+v", other)
			}
			mac.rest(4)
			mac.rest(5)
			setTestNow(h, h.now().Add(25*time.Hour))
			if later := tell(t, h, "", "你是谁做的"); later.ThreadID != first.ThreadID && later.ThreadID != other.ThreadID {
				t.Fatalf("small talk has begun anew the day after: %+v", later)
			}
		})
	}
}

// A question about one matter is answered only once it is clear which.
func TestAsksWhichMatterIsMeant(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			for i, what := range []string{"整理值班手册", "核对发布清单", "迁移旧图片"} {
				chat(t, h, what, map[string]string{"harness": "cc"})
				mac.rest(i + 1)
			}
			d.says(decide.Which, "", 0.99)
			res := tell(t, h, "", "这件事弄完了吗")
			if res.RouteAction != "ask" || !strings.Contains(res.StatusText, "哪件事") {
				t.Fatalf("%+v", res)
			}
			var labels []string
			for _, o := range res.Asking.Options {
				labels = append(labels, o.Label)
			}
			if want := []string{"接着说「迁移旧图片」", "接着说「核对发布清单」", "接着说「整理值班手册」", "当成一件新的事"}; !slices.Equal(labels, want) {
				t.Fatalf("%q", labels)
			}
			if n := mac.count(protocol.MethodDispatchCommand); n != 3 {
				t.Fatalf("answered before it was clear: %d", n)
			}
		})
	}
}

// A question back that lacks the one thing meant is worse than none. What the
// owner was just in and what runs are always there, a hair's breadth in the odds
// does not decide the order, and what the model liked best has a button.
func TestAskingBackOffersWhatIsLikelyMeant(t *testing.T) {
	near := []place{}
	for i, title := range []string{"订报纸", "排查慢日志", "写周报", "修首页", "备份脚本", "闲话"} {
		near = append(near, place{Thread: domain.Thread{ID: domain.ThreadID(fmt.Sprintf("thr_%d", i+1)), Title: title}, running: i == 4})
	}
	near[5].aside = true
	real := func(choice string) string {
		verb, talk := decide.Target(choice)
		if n, err := strconv.Atoi(strings.TrimPrefix(talk, "T")); err == nil {
			return verb + "_" + string(near[n-1].ID)
		}
		return choice
	}
	for name, tc := range map[string]struct {
		answer decide.Answer
		last   int
		want   string
	}{
		"刚聊的和在跑的都没被看好": {decide.Answer{Choice: decide.Overall, Odds: map[string]float64{decide.Overall: .48, decide.Chat: .4}}, 0,
			"overall chat say_thr_1 say_thr_5 say_new"},
		"没准是闲聊":        {decide.Answer{Choice: decide.Chat, Odds: map[string]float64{decide.Chat: .45, "say_T3": .3, decide.Overall: .2}}, 2, "chat say_thr_3 overall say_thr_5 say_new"},
		"没说是哪件，差之毫厘":   {decide.Answer{Choice: decide.Which, Odds: map[string]float64{decide.Which: .9, "say_T3": .012, "say_T1": .011, "say_T2": .01}}, 0, "say_thr_1 say_thr_2 say_thr_3 say_thr_5 say_new"},
		"没说是哪件，有一件更像":  {decide.Answer{Choice: decide.Which, Odds: map[string]float64{decide.Which: .6, "say_T4": .3}}, -1, "say_thr_4 say_thr_1 say_thr_2 say_thr_5 say_new"},
		"别人做的事不能接着说":   {decide.Answer{Choice: "say_T6", Odds: map[string]float64{"say_T6": .4, "say_T2": .3}}, -1, "say_thr_2 say_thr_5 say_new"},
		"要停，没说准":       {decide.Answer{Choice: "stop_T5", Odds: map[string]float64{"stop_T5": .8, "say_T5": .15}}, 0, "stop_thr_5 say_thr_5 say_thr_1 say_new"},
		"要停，可不知道停哪件":   {decide.Answer{Choice: decide.Unclear}, 0, "stop_thr_5 say_thr_1 say_new"},
		"要停，刚聊的就是在跑的":  {decide.Answer{Choice: decide.Unclear}, 4, "stop_thr_5 say_new"},
		"一条对话都没聊过也没在跑": {decide.Answer{Choice: decide.New, Odds: map[string]float64{decide.New: .4}}, -1, "say_new say_thr_5"},
	} {
		t.Run(name, func(t *testing.T) {
			q := asking(tc.answer, real, near, near, tc.last)
			var got []string
			for _, o := range q.Options {
				if o.Label == "" {
					t.Errorf("%s has no words on it", o.Choice)
				}
				got = append(got, o.Choice)
			}
			if strings.Join(got, " ") != tc.want {
				t.Fatalf("got  %s\nwant %s", strings.Join(got, " "), tc.want)
			}
		})
	}
	// Only the latest are shown to the classifier. That it may be about none of
	// them has a button as soon as there is more.
	which := decide.Answer{Choice: decide.Which, Odds: map[string]float64{decide.Which: .9}}
	older := append(slices.Clone(near), place{Thread: domain.Thread{ID: "thr_7", Title: "上个月的账"}})
	if q := asking(which, real, older, near, 0); len(q.Options) != 6 || q.Options[4].Choice != decide.Recap || q.Options[5].Choice != decide.New {
		t.Fatalf("%+v", q.Options)
	}
	older[6].shared = true // what others read too is not looked through for him
	if q := asking(which, real, older, near, 0); len(q.Options) != 5 {
		t.Fatalf("%+v", q.Options)
	}
}

// The sentences are measured with conversations made up for them. Those must read
// like real ones, or the measurement says nothing about real use.
func TestInventedConversationsReadLikeRealOnes(t *testing.T) {
	now := time.Now()
	real := map[string]bool{}
	for _, status := range []string{"running", "waiting_approval", "failed", "interrupted", "outcome_unknown", "paused_quota", "completed"} {
		for ago := time.Duration(0); ago < 72*time.Hour; ago += time.Minute {
			real[standing(now, place{Thread: domain.Thread{Status: status, UpdatedAt: now.Add(-ago)}, running: status == "running"})] = true
		}
	}
	for _, c := range decide.Cases() {
		raw, _ := json.Marshal(c.State)
		var state struct {
			Talks []decide.Talk `json:"conversations"`
		}
		if err := json.Unmarshal(raw, &state); err != nil {
			t.Fatal(err)
		}
		for _, talk := range state.Talks {
			if !real[talk.Status] {
				t.Errorf("%s: Alex never says %q", c.World, talk.Status)
			}
		}
	}
}

// "No, the other one" means nothing without what came before it, whether that
// was a conversation or a look at the progress.
func TestClassifierHearsWhatWasJustSaid(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			first := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			mac.rest(1)
			chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
			mac.rest(2)
			heard := func(want string) {
				t.Helper()
				d.says(decide.Which, "", 0.99)
				res := tell(t, h, "", "不对，我说的是另一个")
				d.mu.Lock()
				defer d.mu.Unlock()
				var state struct {
					Talks []decide.Talk `json:"conversations"`
					Just  any           `json:"just_before"`
				}
				if err := json.Unmarshal([]byte(d.state[len(d.state)-1]), &state); err != nil {
					t.Fatal(err)
				}
				got := fmt.Sprint(state.Just)
				if just, ok := state.Just.(map[string]any); ok {
					got = fmt.Sprint(just["user"], " in ", just["conversation"])
				}
				marked := 0
				for i, talk := range state.Talks {
					means := d.asked[len(d.asked)-1][decide.Say+"_"+talk.ID]
					got = strings.ReplaceAll(got, talk.ID, talk.Title)
					if in := strings.Contains(means, "here just now"); in != strings.HasSuffix(got, " in "+talk.Title) {
						t.Errorf("%s: %s", got, means)
					}
					if strings.Contains(means, "before looking at the overall progress") {
						if marked++; i > 0 {
							t.Errorf("not the latest: %s", means)
						}
					}
				}
				if got != want || (marked == 1) != strings.HasSuffix(want, " in none") {
					t.Fatalf("got %q, want %q", got, want)
				}
				if !strings.Contains(fmt.Sprint(res.Asking.Options), "核对发布清单") || !strings.Contains(fmt.Sprint(res.Asking.Options), "整理值班手册") {
					t.Fatalf("%+v", res.Asking)
				}
			}
			heard("核对发布清单 in 核对发布清单")
			d.says(decide.Overall, "", 0.99)
			if res := tell(t, h, "", "现在在做什么"); res.RouteAction != "status_reply" {
				t.Fatalf("%+v", res)
			}
			heard("现在在做什么 in none")
			chat(t, h, "值班电话换了", map[string]string{"thread_id": string(first.ThreadID)})
			mac.rest(3)
			heard("值班电话换了 in 整理值班手册")
			h.nowFn = func() time.Time { return time.Now().Add(61 * time.Minute) }
			heard("nothing in the last hour")
		})
	}
}

// The local model reads about a thousand characters a second. Long messages must
// not cost the owner that wait, and what the last answer asked must get through.
func TestClassifierGetsAShortReadOfLongConversations(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	long := strings.Repeat("慢日志里前三名都是订单列表那条联表查询，周三之后变慢了。", 60)
	for i := range 8 {
		chat(t, h, fmt.Sprintf("第 %d 件。%s", i, long), map[string]string{"harness": "cc"})
		cmd := mac.dispatched(i + 1)
		mac.event(cmd.SessionID, protocol.EventAssistantMessage, map[string]any{"text": long + "要我直接改吗？"})
		mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	}
	d.says(decide.Chat, "", 1)
	sayOnWeb(viaLocal)(t, h, "", "改吧")
	d.mu.Lock()
	defer d.mu.Unlock()
	read := utf8.RuneCountInString(d.state[0])
	for _, means := range d.asked[0] {
		read += utf8.RuneCountInString(means)
	}
	if len(d.asked[0]) != 13 || read > 4500 || strings.Count(d.state[0], "要我直接改吗？") != 1 {
		t.Fatalf("%d options, %d characters: %s", len(d.asked[0]), read, d.state[0])
	}
}

func TestClassifierStopsEverythingWhenTold(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	b := chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
	mac.dispatched(2)
	d.says(decide.StopAll, "", 0.99)
	res := sayInFeishu(t, h, "", "都先停了吧")
	if res.RouteAction != "stopped" || !strings.Contains(res.StatusText, "整理值班手册") || !strings.Contains(res.StatusText, "核对发布清单") {
		t.Fatalf("%+v", res)
	}
	mac.stopped(2)
	for _, id := range []domain.ThreadID{a.ThreadID, b.ThreadID} {
		if v := openThread(t, h, id); !strings.Contains(v.said(), "都先停了吧") {
			t.Errorf("%s does not say why it stopped", v.Thread.Title)
		}
	}
}

// In the conversation that is at work "stop" is an order as well, not one more
// thing for it to do. Everything else goes on to that work.
func TestStopSaidWhereItRuns(t *testing.T) {
	quoting := func(t *testing.T, h *Hub, id domain.ThreadID, text string) SendResult {
		t.Helper()
		res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{
			MessageID: domain.NewID("om"), ParentID: "om_work", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text,
			ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context())),
		})
		if err != nil {
			t.Fatal(text, err)
		}
		return res
	}
	for name, say := range map[string]sayFunc{"本机": sayOnWeb(viaLocal), "域名": sayOnWeb(viaDomain), "飞书引用": quoting} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := newDecider(t)
			v := setClassifier(t, h, true, nil, d.candidate())
			d.says(decide.New, "", 1)
			var work domain.ThreadID
			if name == "飞书引用" {
				work = tellFeishu(t, h, "om_work", "整理值班手册").ThreadID
			} else {
				work = say(t, h, "", "整理值班手册").ThreadID
			}
			mac.dispatched(1)
			other := sayOnWeb(viaLocal)(t, h, "", "核对发布清单").ThreadID
			mac.dispatched(2)
			busy := func(id domain.ThreadID) bool {
				live, err := h.store.LiveTurns(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				return len(live) > 0
			}
			// A model nobody tried is not asked: the owner would not learn why it stopped.
			d.says(decide.Stop, "", 1)
			if res := say(t, h, work, "停一下"); res.RouteAction == "stopped" || !busy(work) {
				t.Fatalf("stopped by a model nobody tried: %+v", res)
			}
			d.mu.Lock()
			d.pick = nil
			d.mu.Unlock()
			tried(t, h, v.Candidates[0].ID)
			d.says(decide.Stop, "", 0.9)
			if res := say(t, h, work, "先别写结论"); res.RouteAction == "stopped" || !busy(work) {
				t.Fatalf("stopped without being sure: %+v", res)
			}
			d.says(decide.Stop, "", 0.99)
			if res := say(t, h, work, "停一下"); res.RouteAction != "stopped" || res.ThreadID != work {
				t.Fatalf("%+v", res)
			}
			mac.stopped(1)
			if !busy(other) {
				t.Fatal("stopped the other one, too")
			}
			if v := openThread(t, h, work); !strings.Contains(v.said(), "停一下") {
				t.Fatalf("it does not say why it stopped: %s", v.said())
			}
		})
	}
}

// Ending work by mistake costs more than a tap, so a model has to show first
// that it does not take other sentences for a stop. Until then the owner taps.
func TestClassifierMayStopOnlyAfterItsTrial(t *testing.T) {
	h, mac := ownerDesk(t)
	d := newDecider(t)
	v := setClassifier(t, h, true, nil, d.candidate())
	work := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"}).ThreadID
	mac.dispatched(1)
	stop := func() SendResult {
		d.says(decide.Stop, "整理值班手册", 1)
		return sayOnWeb(viaLocal)(t, h, "", "停一下")
	}
	asks := func(why string) {
		t.Helper()
		res := stop()
		if res.Asking == nil || res.Asking.Options[0].Choice != decide.Stop+"_"+string(work) || !strings.Contains(res.StatusText, "存下并试一下") {
			t.Fatalf("%s: %+v", why, res)
		}
		if live, _ := h.store.LiveTurns(t.Context(), work); len(live) != 1 {
			t.Fatalf("%s: stopped it without asking", why)
		}
	}
	asks("a model nobody tried")
	// It takes everything for a stop.
	d.mu.Lock()
	d.pick = func(means map[string]string, _ string) (string, float64) {
		for id := range means {
			if strings.HasPrefix(id, decide.Stop+"_T") {
				return id, 1
			}
		}
		return decide.New, 1
	}
	d.mu.Unlock()
	if got := tried(t, h, v.Candidates[0].ID).Candidates[0].Trial; got.WrongStops == 0 {
		t.Fatalf("%+v", got)
	}
	asks("a model that stops wrongly")
	d.mu.Lock()
	d.pick = nil
	d.mu.Unlock()
	tried(t, h, v.Candidates[0].ID)
	if res := stop(); res.Asking != nil || res.RouteAction != "stopped" || res.ThreadID != work {
		t.Fatalf("still asks after its trial: %+v", res)
	}
	// The result is that model's own.
	other := d.candidate()
	other["model"] = "another"
	if v = setClassifier(t, h, true, nil, other); v.Candidates[0].Trial != nil {
		t.Fatal("another model inherited the trial")
	}
}

// Whatever is wrong with the classifier, a sentence still arrives.
func TestClassifierDownMeansTheFixedRule(t *testing.T) {
	h, mac := ownerDesk(t)
	bad, good := newDecider(t), newDecider(t)
	second := good.candidate()
	second["model"] = "second"
	setClassifier(t, h, true, nil, bad.candidate(), second)
	a := sayInFeishu(t, h, "", "整理值班手册")
	mac.rest(1)
	b := chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
	mac.rest(2)
	turns := 2
	tell := func(want domain.ThreadID, by string) routeView {
		t.Helper()
		if res := sayInFeishu(t, h, "", "再加一节交接"); res.ThreadID != want || res.RouteBackend != by {
			t.Fatalf("%+v", res)
		}
		turns++
		mac.rest(turns)
		return recentRoute(t, h)
	}
	good.says(decide.Say, "整理值班手册", 0.9)
	bad.says("say_T99", "", 1)
	if got := tell(a.ThreadID, "second"); !strings.Contains(got.Skipped, "选了没给的选项") {
		t.Fatalf("%+v", got)
	}
	bad.mu.Lock()
	bad.down = true
	bad.mu.Unlock()
	got := tell(a.ThreadID, "second")
	if !strings.Contains(got.Skipped, "502") || strings.Contains(got.Skipped, "交接") {
		t.Fatalf("%+v", got)
	}
	good.mu.Lock()
	good.down = true
	good.mu.Unlock()
	// Then the chat goes on where he spoke last, which was on the page, and so does the page.
	chat(t, h, "再看一眼清单", map[string]string{"harness": "cc", "thread_id": string(b.ThreadID)})
	turns++
	mac.rest(turns)
	if got = tell(b.ThreadID, byRule); !strings.Contains(got.Skipped, "second") {
		t.Fatalf("%+v", got)
	}
	if res := sayOnWeb(viaLocal)(t, h, "", "再加一节交接"); res.ThreadID != b.ThreadID || res.RouteBackend != byRule {
		t.Fatalf("%+v", res)
	}
}

// A service that hangs holds up one sentence and not every one after it.
func TestClassifierThatHangsIsLeftAloneForAWhile(t *testing.T) {
	h, mac := ownerDesk(t)
	now := time.Now()
	h.SetClock(func() time.Time { return now })
	d := newDecider(t)
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	d.hang = stuck
	setClassifier(t, h, true, nil, d.candidate())
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.dispatched(1)
	tell := func(want int) {
		t.Helper()
		if res := sayOnWeb(viaLocal)(t, h, "", "翻译一段话"); res.RouteBackend != byRule {
			t.Fatalf("%+v", res)
		}
		if n := len(d.questions()); n != want {
			t.Fatalf("asked %d times, want %d", n, want)
		}
	}
	tell(1)
	if got := recentRoute(t, h); !strings.Contains(got.Skipped, "没有在时限内回答") {
		t.Fatalf("%+v", got)
	}
	tell(1)
	now = now.Add(2 * time.Minute)
	d.mu.Lock()
	d.down, d.hang = true, nil
	d.mu.Unlock()
	tell(2)
}

// The second candidate is there for when the first one hangs. The time that they have
// together is gone by then, so it is the next sentence that gets to it.
func TestACandidateThatTookAllTheTimeMakesWay(t *testing.T) {
	q := decide.Halt("停一下", decide.Talk{ID: "T1", Title: "整理值班手册", Running: true})
	anyone := func(ClassifierCandidate) bool { return true }
	for name, one := range map[string]struct {
		patience time.Duration // zero: the owner closes the page instead
		broken   bool          // the first one answers that it cannot, which leaves the second the rest
		rests    []bool
	}{
		"out of time":     {patience: 1200 * time.Millisecond, rests: []bool{true, false, false}},
		"page closed":     {rests: []bool{false, false, false}},
		"what was left":   {patience: 600 * time.Millisecond, broken: true, rests: []bool{false, false, false}},
		"not a long time": {patience: 600 * time.Millisecond, rests: []bool{false, false, false}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _ := ownerDesk(t)
			stuck := make(chan struct{})
			t.Cleanup(func() { close(stuck) })
			all := []*decider{newDecider(t), newDecider(t), newDecider(t)}
			if all[0].hang = stuck; one.broken {
				broken := httptest.NewServer(http.NotFoundHandler())
				t.Cleanup(broken.Close)
				all[0].url, all[1].hang = broken.URL+"/v1/systemone", stuck
			}
			all[1].says(decide.Stop, "", 0.99)
			setClassifier(t, h, true, nil, all[0].candidate(), all[1].candidate(), all[2].candidate())
			ctx, patience := t.Context(), one.patience
			if patience == 0 {
				var leave context.CancelFunc
				ctx, leave = context.WithCancel(ctx)
				time.AfterFunc(1200*time.Millisecond, leave)
				patience = time.Minute
			}
			if v, ok := inPassing(ctx, h, q, anyone, patience); ok {
				t.Fatalf("the first one answered: %+v", v)
			}
			for i, c := range readClassifier(t.Context(), h).Candidates {
				if got := h.classifier.rests(c.id(), h.now()); got != one.rests[i] {
					t.Errorf("candidate %d is left alone: %v", i+1, got)
				}
			}
			if !one.rests[0] {
				return
			}
			began := time.Now()
			v, ok := inPassing(t.Context(), h, q, anyone, placePatience)
			if !ok || v.by.Endpoint != all[1].url || time.Since(began) > time.Second {
				t.Fatalf("the next sentence, after %v: %v %+v", time.Since(began), ok, v)
			}
		})
	}
}

func waitingOnPage(t *testing.T, h *Hub, via func(*http.Request)) []RouteQuestion {
	t.Helper()
	var list []RouteQuestion
	w := webCall(t, h, "GET", "/api/v1/routes/waiting", nil, via)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return list
}

func labelled(t *testing.T, q *RouteQuestion, label string) string {
	t.Helper()
	for _, o := range q.Options {
		if o.Label == label {
			return o.Choice
		}
	}
	t.Fatalf("no %q in %+v", label, q.Options)
	return ""
}

func pick(t *testing.T, h *Hub, id, choice string, via func(*http.Request)) (int, string) {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/routes/"+id+"/pick", map[string]string{"choice": choice}, via)
	return w.Code, w.Body.String()
}

// Unsure, Alex does nothing and asks. The sentence is not lost meanwhile.
func TestUnsureClassifierAsksTheOwner(t *testing.T) {
	for name, via := range map[string]func(*http.Request){"本机": viaLocal, "域名": viaDomain} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
			mac.dispatched(2)
			// Sure enough for anything but a stop.
			d.says(decide.Stop, "整理值班手册", 0.9)
			res := sayOnWeb(via)(t, h, "", "别弄了")
			if res.RouteAction != "ask" || res.Asking == nil || res.ThreadID != "" || !strings.Contains(res.StatusText, "都没有停") {
				t.Fatalf("%+v", res)
			}
			stop := labelled(t, res.Asking, "停掉「整理值班手册」")
			labelled(t, res.Asking, "停掉「核对发布清单」")
			labelled(t, res.Asking, "2 件全部停下")
			labelled(t, res.Asking, "接着说「整理值班手册」")
			labelled(t, res.Asking, "当成一件新的事")
			if list := waitingOnPage(t, h, via); len(list) != 1 || list[0].ID != res.Asking.ID || list[0].Said != "别弄了" {
				t.Fatalf("after a reload: %+v", list)
			}
			if n := mac.count(protocol.MethodInterruptTurn) + mac.count(protocol.MethodDispatchCommand); n != 2 {
				t.Fatalf("did something before the owner chose: %d", n)
			}
			if code, body := pick(t, h, res.Asking.ID, decide.StopAll+"x", via); code != 409 || !strings.Contains(body, "没有这个选项") {
				t.Fatalf("%d %s", code, body)
			}
			// Two taps, one stop.
			var all sync.WaitGroup
			codes := make([]int, 2)
			for i := range codes {
				all.Go(func() { codes[i], _ = pick(t, h, res.Asking.ID, stop, via) })
			}
			all.Wait()
			slices.Sort(codes)
			if !slices.Equal(codes, []int{200, 409}) {
				t.Fatal(codes)
			}
			mac.stopped(1)
			if list := waitingOnPage(t, h, via); len(list) != 0 {
				t.Fatalf("still asks: %+v", list)
			}
			if got := recentRoute(t, h); got.Choice != decide.Stop || got.Picked != decide.Stop || got.Asked {
				t.Fatalf("%+v", got)
			}
			time.Sleep(50 * time.Millisecond)
			if n := mac.count(protocol.MethodInterruptTurn); n != 1 {
				t.Fatalf("stopped %d", n)
			}
		})
	}
}

// A question can wait for hours. It does not go on offering to stop what has
// ended meanwhile, nor what began since.
func TestAQuestionOffersOnlyStopsThatAreLeft(t *testing.T) {
	for name, via := range map[string]func(*http.Request){"本机": viaLocal, "域名": viaDomain} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			var again domain.ThreadID
			for _, title := range []string{"写周报", "核对发布清单", "整理值班手册"} {
				again = chat(t, h, title, map[string]string{"harness": "cc"}).ThreadID
			}
			d.says(decide.Stop, "整理值班手册", 0.9)
			if res := sayOnWeb(via)(t, h, "", "算了 都别弄了"); res.Asking == nil || strings.Contains(res.StatusText, "存下并试一下") {
				t.Fatalf("%+v", res)
			}
			for i, want := range []string{
				"停掉「整理值班手册」 停掉「核对发布清单」 停掉「写周报」 3 件全部停下 当成一件新的事",
				"停掉「整理值班手册」 停掉「核对发布清单」 2 件全部停下 当成一件新的事",
				"停掉「整理值班手册」 当成一件新的事",
				"当成一件新的事",
			} {
				var labels []string
				q := waitingOnPage(t, h, via)[0]
				for _, o := range q.Options {
					labels = append(labels, o.Label)
				}
				if got := strings.Join(labels, " "); got != want || strings.Contains(q.Text, "不用停了") != (i == 3) {
					t.Fatalf("%d ended: %s\n%s", i, got, q.Text)
				}
				if i < 3 {
					mac.answers(mac.dispatched(i+1), "好了")
				}
			}
			tell(t, h, again, "再加一节交接", nil)
			mac.dispatched(4)
			if q := waitingOnPage(t, h, via)[0]; len(q.Options) != 1 || !strings.Contains(q.Text, "「整理值班手册」后来又在做别的") {
				t.Fatalf("%+v", q)
			}
		})
	}
}

// What was running can be more than what is listed, and can go on under another
// number: with words said before the question, or after its device restarted.
func TestAnOldQuestionStillStopsWhatItWasAbout(t *testing.T) {
	ask := func(t *testing.T, titles ...string) (*Hub, *stopDevice, []domain.ThreadID, func() RouteQuestion) {
		h, mac := ownerDesk(t)
		inSettings(t, h, "auto")
		d := sorted(t, h)
		var ids []domain.ThreadID
		for i, title := range titles {
			ids = append(ids, chat(t, h, title, map[string]string{"harness": "cc"}).ThreadID)
			first := mac.dispatched(i + 1)
			mac.event(first.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": first.CommandID, "cli_session_ref": "cli-1", "checkpoint_ready": true})
		}
		tell(t, h, ids[0], "再加一节数据", nil)
		d.says(decide.Stop, titles[len(titles)-1], 0.9)
		if res := sayOnWeb(viaDomain)(t, h, "", "算了 都别弄了"); res.Asking == nil {
			t.Fatalf("%+v", res)
		}
		return h, mac, ids, func() RouteQuestion { return waitingOnPage(t, h, viaDomain)[0] }
	}
	reads := func(t *testing.T, q RouteQuestion, text, options string) {
		t.Helper()
		var labels []string
		for _, o := range q.Options {
			labels = append(labels, o.Label)
		}
		if got := strings.Join(labels, " "); got != options || !strings.Contains(q.Text, text) {
			t.Fatalf("%s\n%s", q.Text, got)
		}
	}
	stops := func(t *testing.T, h *Hub, q RouteQuestion, choice string, tid domain.ThreadID) {
		t.Helper()
		if code, body := pick(t, h, q.ID, choice, viaDomain); code != 200 || !strings.Contains(body, "写周报") {
			t.Fatalf("%d %s", code, body)
		}
		live, err := h.store.LiveTurns(t.Context(), tid)
		if err != nil || len(live) != 1 || live[0].Item.StopAt == nil {
			t.Fatalf("%v %+v", err, live)
		}
	}
	t.Run("not listed", func(t *testing.T) {
		h, mac, ids, now := ask(t, "写周报", "核对发布清单", "整理值班手册", "跑全量备份")
		reads(t, now(), "有 4 件在跑，这里只列了 3 件", "停掉「跑全量备份」 停掉「整理值班手册」 停掉「核对发布清单」 4 件全部停下 当成一件新的事")
		mac.answers(mac.dispatched(4), "好了")
		reads(t, now(), "有 3 件在跑，这里只列了 2 件", "停掉「整理值班手册」 停掉「核对发布清单」 3 件全部停下 当成一件新的事")
		mac.answers(mac.dispatched(3), "好了")
		mac.answers(mac.dispatched(2), "好了")
		reads(t, now(), "现在都没有停，点一下", "停掉「写周报」 当成一件新的事")
		stops(t, h, now(), decide.StopAll, ids[0])
	})
	t.Run("with words said before", func(t *testing.T) {
		h, mac, ids, now := ask(t, "写周报")
		mac.answers(mac.dispatched(1), "好了")
		mac.dispatched(2)
		reads(t, now(), "现在都没有停", "停掉「写周报」 接着说「写周报」 当成一件新的事")
		stops(t, h, now(), decide.Stop+"_"+string(ids[0]), ids[0])
	})
	t.Run("after a restart", func(t *testing.T) {
		h, mac, ids, now := ask(t, "写周报")
		mac.drop()
		mac.connect()
		if mac.dispatched(2).PriorCommandID == "" {
			t.Fatal("not taken up again")
		}
		reads(t, now(), "现在都没有停", "停掉「写周报」 接着说「写周报」 当成一件新的事")
		stops(t, h, now(), decide.Stop+"_"+string(ids[0]), ids[0])
	})
}

func TestOnlyTheOwnerPicks(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.dispatched(1)
	d.says(decide.Say, "整理值班手册", 0.4)
	q := sayOnWeb(viaLocal)(t, h, "", "再加一节交接").Asking
	other := func(r *http.Request) {
		r.RemoteAddr = remotePeer
		r.Header.Set("Authorization", "Bearer ops-token")
	}
	if _, err := h.UpsertPrincipal(t.Context(), Principal{ID: "owner", Role: RoleOwner}, Principal{ID: "ops", Role: RoleCollaborator, TokenHash: HashPrincipalToken("ops-token")}); err != nil {
		t.Fatal(err)
	}
	if code, _ := pick(t, h, q.ID, decide.New, other); code == 200 {
		t.Fatal("somebody else chose")
	}
	if w := webCall(t, h, "GET", "/api/v1/routes/waiting", nil, other); strings.Contains(w.Body.String(), "交接") {
		t.Fatal("somebody else reads what waits")
	}
	// The owner drops it.
	if code, body := pick(t, h, q.ID, "", viaLocal); code != 200 || !strings.Contains(body, "dropped") {
		t.Fatalf("%d %s", code, body)
	}
	if len(waitingOnPage(t, h, viaLocal)) != 0 || mac.count(protocol.MethodDispatchCommand) != 1 {
		t.Fatal("dropped words went on")
	}
}

// The page sends a sentence again when the answer to it got lost. The question
// is the same one, and what the owner chose meanwhile stands.
func TestASentenceSentAgainIsNotAskedAboutTwice(t *testing.T) {
	for _, choice := range []string{"接着说「整理值班手册」", "当成一件新的事"} {
		t.Run(choice, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
			first := mac.dispatched(1)
			d.says(decide.Say, "整理值班手册", 0.4)
			send := func() SendResult {
				return speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "再加一节交接", "external_msg_id": "web_1"}, viaDomain)
			}
			q := send().Asking
			if again := send().Asking; again == nil || again.ID != q.ID || len(waitingOnPage(t, h, viaDomain)) != 1 {
				t.Fatalf("%+v, asked %d times", again, len(waitingOnPage(t, h, viaDomain)))
			}
			if code, body := pick(t, h, q.ID, labelled(t, q, choice), viaDomain); code != 200 || strings.Contains(body, `"asking"`) {
				t.Fatalf("%d %s", code, body)
			}
			again := send()
			if again.ThreadID == "" || again.Asking != nil || (again.ThreadID == first.ThreadID) != again.Held {
				t.Fatalf("%+v", again)
			}
			if again.Held {
				wantWaiting(t, h, first.ThreadID, "held", "", "再加一节交接")
			} else if next := mac.dispatched(2); next.ThreadID != again.ThreadID || next.UserPrompt != "再加一节交接" {
				t.Fatalf("%+v", next)
			}
			mac.noMore(mac.count(protocol.MethodDispatchCommand))
			if n := len(d.questions()); n != 1 {
				t.Fatalf("the classifier was asked %d times", n)
			}
		})
	}
}

// A choice that cannot be carried out leaves the question where it was.
func TestPickThatFailsCanBeRepeated(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	res := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.4)
	q := sayOnWeb(viaLocal)(t, h, "", "再加一节交接").Asking
	mac.drop()
	h.SetClock(func() time.Time { return time.Now().Add(2 * time.Minute) }) // it is not only just away
	say := labelled(t, q, "接着说「整理值班手册」")
	if code, body := pick(t, h, q.ID, say, viaLocal); code != 409 {
		t.Fatalf("%d %s", code, body)
	}
	if list := waitingOnPage(t, h, viaLocal); len(list) != 1 {
		t.Fatalf("%+v", list)
	}
	mac.connect()
	if code, body := pick(t, h, q.ID, say, viaLocal); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if next := mac.dispatched(2); next.ThreadID != res.ThreadID || next.UserPrompt != "再加一节交接" {
		t.Fatalf("%+v", next)
	}
}

func tapRoute(t *testing.T, h *Hub, who, id, choice string) *callback.CardActionTriggerResponse {
	t.Helper()
	resp, err := h.handleFeishuCardAction(t.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: who},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": "route", "route": id, "choice": choice}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestUnsureClassifierAsksInFeishu(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	d := sorted(t, h)
	work := tellFeishu(t, h, "om_work", "整理值班手册")
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1"})
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	d.says(decide.Say, "整理值班手册", 0.5)
	res := tellFeishu(t, h, "om_vague", "再加一节交接")
	say := labelled(t, res.Asking, "接着说「整理值班手册」")
	cards, _ := mock.repliesTo("om_vague")
	if len(cards) != 1 || !strings.Contains(cards[0], "接着说「整理值班手册」") || !strings.Contains(cards[0], res.Asking.ID) {
		t.Fatalf("%q", cards)
	}
	if again := tellFeishu(t, h, "om_vague", "再加一节交接"); again.Asking != nil {
		t.Fatalf("asked twice about one message: %+v", again)
	}
	if resp := tapRoute(t, h, "ou_intruder", res.Asking.ID, say); resp.Toast == nil || resp.Toast.Type != "error" {
		t.Fatalf("somebody else chose: %+v", resp)
	}
	if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
		t.Fatalf("began before the owner chose: %d", n)
	}
	resp := tapRoute(t, h, "ou_owner", res.Asking.ID, say)
	if raw, _ := json.Marshal(resp.Card); !strings.Contains(string(raw), "你选了：接着说「整理值班手册」") {
		t.Fatalf("%s %+v", raw, resp.Toast)
	}
	next := mac.dispatched(2)
	if next.ThreadID != work.ThreadID || next.ResumeRef != "cli-1" || next.UserPrompt != "再加一节交接" {
		t.Fatalf("%+v", next)
	}
	if resp = tapRoute(t, h, "ou_owner", res.Asking.ID, say); resp.Toast == nil || !strings.Contains(resp.Toast.Content, "已经处理过") {
		t.Fatalf("%+v", resp)
	}
	// Its answer appears under the message, next to the question.
	mac.event(next.SessionID, protocol.EventAssistantMessage, map[string]any{"text": "交接一节写好了"})
	mac.event(next.SessionID, protocol.EventSessionCompleted, ending(next, map[string]any{}))
	waitForCondition(t, 5*time.Second, func() bool {
		for _, c := range mock.snapshotCalls() {
			if strings.Contains(c.Body, "交接一节写好了") {
				return true
			}
		}
		return false
	}, "the answer in Feishu")
	if n := mac.count(protocol.MethodDispatchCommand); n != 2 {
		t.Fatalf("%d turns", n)
	}
}

// Others in a group neither get their words sorted nor can they stop anything.
func TestClassifierHearsOnlyTheOwner(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	openFeishuGroup(t, h, "oc_ops")
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.dispatched(1)
	d.says(decide.StopAll, "", 1)
	for i, ev := range []FeishuInboundEvent{
		{ChatID: "oc_ops", ChatType: "group", SenderID: "ou_colleague", Text: "都停了吧", IsMention: true},
		{ChatID: "oc_ops", ChatType: "group", SenderID: "ou_owner", Text: "都停了吧", IsMention: true, ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))},
		{ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", Text: "都停了吧"}, // not proven to be the owner
	} {
		ev.MessageID, ev.MsgType = string(rune('a'+i)), "text"
		if _, err := h.HandleFeishuInbound(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.IntakeSend(t.Context(), SendRequest{Channel: "trigger", ExternalChatID: "trigger:x", Prompt: "都停了吧", Tier: "workhorse"}); err != nil {
		t.Fatal(err)
	}
	if n := len(d.questions()); n != 0 || mac.count(protocol.MethodInterruptTurn) != 0 {
		t.Fatalf("asked %d times", n)
	}
}

// What the owner points at needs no guess, so no model hears it.
func TestPointingBeatsTheClassifier(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	d := sorted(t, h)
	d.says(decide.New, "", 1)
	a := tellFeishu(t, h, "om_a", "/new 整理值班手册")
	mac.rest(1)
	b := tellFeishu(t, h, "om_b", "/new 核对发布清单")
	mac.rest(2)
	if a.ThreadID == b.ThreadID {
		t.Fatal("/new went on in the old conversation")
	}
	if v := openThread(t, h, b.ThreadID); strings.Contains(v.said(), "/new") {
		t.Fatalf("the command reached the model: %s", v.said())
	}
	// A reply to Alex's card about the older one. Feishu names the card, and the
	// card names the message it answers.
	mock.mu.Lock()
	mock.byID = map[string]map[string]any{"om_card": {"message_id": "om_card", "parent_id": "om_a", "chat_id": "oc_dm", "msg_type": "interactive", "body": map[string]any{"content": `{"text":"写好了"}`}}}
	mock.mu.Unlock()
	res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_q", ParentID: "om_card", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "再加一节交接",
		ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))})
	if err != nil || res.ThreadID != a.ThreadID || res.RouteBackend != byOwner {
		t.Fatalf("%+v %v", res, err)
	}
	mac.rest(3)
	if res = sayOnWeb(viaLocal)(t, h, "", "看下 "+string(b.ThreadID)+" 写完没有"); res.ThreadID != b.ThreadID {
		t.Fatalf("%+v", res)
	}
	mac.rest(4)
	if n := len(d.questions()); n != 0 {
		t.Fatalf("asked %d times", n)
	}
	// Alone, it counts for one message.
	if res = tellFeishu(t, h, "om_new", "/new"); res.SessionID != "" || !strings.Contains(res.StatusText, "下一句话会新开") {
		t.Fatalf("%+v", res)
	}
	setClassifier(t, h, false, nil)
	c := tellFeishu(t, h, "om_c", "翻译一段话")
	mac.rest(5)
	if c.ThreadID == a.ThreadID || c.ThreadID == b.ThreadID {
		t.Fatal("/new was forgotten")
	}
	if res = tellFeishu(t, h, "om_d", "再短一点"); res.ThreadID != c.ThreadID {
		t.Fatalf("%+v", res)
	}
}

// It makes no difference where a sentence was said that Alex had to ask about,
// nor where the owner chose or moved it afterwards.
func TestSortedSentenceStartsTheSameWork(t *testing.T) {
	h, mac := hostedDesk(t)
	d := sorted(t, h)
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
	n := 1
	same := func(tid domain.ThreadID, what string) {
		t.Helper()
		n++
		if cmd := mac.dispatched(n); tid != "" && cmd.ThreadID != tid || cmd.ObserveRepo != hostedRepo || cmd.CWD != hostedRepo {
			t.Fatalf("%s: observe=%q cwd=%q", what, cmd.ObserveRepo, cmd.CWD)
		}
		mac.rest(n)
	}
	for said, tell := range ownerEntries {
		for picked, via := range map[string]func(*http.Request){"本机": viaLocal, "域名": viaDomain} {
			d.says(decide.New, "", 0.4)
			q := tell(t, h, "", "起草发布说明").Asking
			code, body := pick(t, h, q.ID, decide.New, via)
			var res SendResult
			if code != 200 || json.Unmarshal([]byte(body), &res) != nil {
				t.Fatalf("%d %s", code, body)
			}
			same(res.ThreadID, said+"说，"+picked+"选")
			_, moved, body := move(t, h, routeOf(t, h, res.ThreadID, "起草发布说明"), "")
			if moved.ThreadID == "" {
				t.Fatal(body)
			}
			same(moved.ThreadID, said+"说，"+picked+"选，再挪走")
		}
	}
}

func move(t *testing.T, h *Hub, id string, to domain.ThreadID) (int, SendResult, string) {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/routes/"+id+"/move", map[string]any{"thread_id": to}, viaLocal)
	var res SendResult
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	return w.Code, res, w.Body.String()
}

type routedView struct {
	Routes map[domain.MessageID]struct {
		ID      string          `json:"id"`
		By      string          `json:"by"`
		MovedTo domain.ThreadID `json:"moved_to"`
	} `json:"routes"`
}

func routeOf(t *testing.T, h *Hub, tid domain.ThreadID, text string) string {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(tid), nil, nil)
	var v routedView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	for _, m := range messagesIn(t, h, tid) {
		if m.Content == text {
			return v.Routes[m.ID].ID
		}
	}
	t.Fatalf("%q is not in the conversation", text)
	return ""
}

func TestWronglySortedSentenceIsMoved(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
	b := chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
	mac.rest(2)
	d.says(decide.Say, "整理值班手册", 0.9)
	sayOnWeb(viaLocal)(t, h, "", "把日期补全")
	wrong := mac.dispatched(3)
	id := routeOf(t, h, a.ThreadID, "把日期补全")
	if code, _, body := move(t, h, id, a.ThreadID); code != 409 || !strings.Contains(body, "就在这条对话里") {
		t.Fatalf("%d %s", code, body)
	}
	code, res, body := move(t, h, id, b.ThreadID)
	if code != 200 || res.ThreadID != b.ThreadID {
		t.Fatalf("%d %s", code, body)
	}
	if cmd := mac.dispatched(4); cmd.ThreadID != b.ThreadID || cmd.UserPrompt != "把日期补全" {
		t.Fatalf("%+v", cmd)
	}
	// The turn it began in the wrong place ends, and that place says why.
	if p := mac.stopped(1); p.SessionID != wrong.SessionID {
		t.Fatalf("stopped %s", p.SessionID)
	}
	if v := openThread(t, h, a.ThreadID); !strings.Contains(v.said(), "「把日期补全」这句改到了「核对发布清单」") {
		t.Fatal(v.said())
	}
	if code, _, body = move(t, h, id, ""); code != 409 || !strings.Contains(body, "已经改过一次") {
		t.Fatalf("%d %s", code, body)
	}
	if code, res, body = move(t, h, routeOf(t, h, b.ThreadID, "把日期补全"), ""); code != 200 || res.ThreadID == a.ThreadID || res.ThreadID == b.ThreadID {
		t.Fatalf("%d %s", code, body)
	}
}

// Moving a word out of work that began before it must not end that work.
func TestMovingASentenceLeavesEarlierWorkAlone(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", nil)
	mac.dispatched(1)
	d.says(decide.Say, "整理值班手册", 0.9)
	// It waits for its turn, unless he has the running one hear it at once.
	mustSteer(t, h, sayOnWeb(viaLocal)(t, h, "", "把日期补全"))
	if code, _, body := move(t, h, routeOf(t, h, a.ThreadID, "把日期补全"), ""); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	time.Sleep(50 * time.Millisecond)
	if n := mac.count(protocol.MethodInterruptTurn); n != 0 {
		t.Fatalf("stopped %d", n)
	}
	if v := openThread(t, h, a.ThreadID); !strings.Contains(v.said(), "仍在继续") {
		t.Fatal(v.said())
	}
}

// A key goes to the address it was typed in for, and never back to the page.
func TestClassifierKeyStaysWithItsAddress(t *testing.T) {
	h, mac := ownerDesk(t)
	d, other := newDecider(t), newDecider(t)
	const key = "sk-secret-value"
	v := setClassifier(t, h, true, map[string]string{d.url: key}, d.candidate())
	if !v.Candidates[0].HasKey {
		t.Fatal("key not kept")
	}
	page := webCall(t, h, "GET", "/api/v1/classifier", nil, nil).Body.String()
	raw, _ := h.store.GetSystemState(t.Context(), classifierKey)
	if strings.Contains(page+raw, key) {
		t.Fatal("the key left the vault")
	}
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.dispatched(1)
	used := func(d *decider) string {
		d.says(decide.New, "", 0.9)
		sayOnWeb(viaLocal)(t, h, "", "翻译一段话")
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.keys[len(d.keys)-1]
	}
	if got := used(d); got != "Bearer "+key {
		t.Fatalf("%q", got)
	}
	if v = setClassifier(t, h, true, nil, d.candidate(), other.candidate()); !v.Candidates[0].HasKey || v.Candidates[1].HasKey {
		t.Fatalf("%+v", v.Candidates)
	}
	setClassifier(t, h, true, nil, other.candidate())
	if got := used(other); got != "" {
		t.Fatalf("the key went to another address: %q", got)
	}
	if v = setClassifier(t, h, true, nil, d.candidate()); v.Candidates[0].HasKey {
		t.Fatal("a removed address kept its key")
	}
	if got := setClassifierErr(t, h, map[string]any{"on": true, "candidates": []any{d.candidate()}, "keys": map[string]string{other.url: key}}); strings.Contains(got, key) || !strings.Contains(got, "对不上") {
		t.Fatal(got)
	}
}
