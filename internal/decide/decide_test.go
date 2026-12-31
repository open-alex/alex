package decide

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var pick = Question{State: map[string]string{"new_message": "机密"}, Ask: "选一个", Options: []Option{{"b", "后"}, {"a", "先"}}}

func serve(t *testing.T, path string, status int, reply string) (Endpoint, *string) {
	t.Helper()
	heard := new(string)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*heard = r.Header.Get("Authorization") + "|" + string(b)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(s.Close)
	return Endpoint{URL: s.URL + path, Model: "m"}, heard
}

func TestSystemOne(t *testing.T) {
	e, heard := serve(t, "/v1/systemone", 200, `{"answers":{"act":{"type":"choice","choice":"a","confidence":0.6,"probabilities":{"a":0.8,"b":0.2}}},"usage":{"input_tokens":7}}`)
	a, err := e.Ask(t.Context(), pick)
	if err != nil || a.Choice != "a" || a.Sure != 0.8 || a.Input != 7 {
		t.Fatalf("got %+v %v", a, err)
	}
	if !strings.HasPrefix(*heard, "|") {
		t.Fatal("no key is set, none should be sent")
	}
	if b, a := strings.Index(*heard, `"b":"后"`), strings.Index(*heard, `"a":"先"`); b < 0 || a < b {
		t.Fatalf("the options lost their order: %s", *heard)
	}
	e.Key = "k"
	if _, err = e.Ask(t.Context(), pick); err != nil || !strings.HasPrefix(*heard, "Bearer k|") {
		t.Fatalf("key not sent: %v", err)
	}
}

func TestChat(t *testing.T) {
	e, _ := serve(t, "/v1/chat/completions", 200, `{"choices":[{"message":{"content":"<think>{a or b}</think>\n{\"choice\":\"b\",\"sure\":0.9}"}}],"usage":{"prompt_tokens":5,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":3}}}`)
	a, err := e.Ask(t.Context(), pick)
	if err != nil || a.Choice != "b" || a.Sure != 0.9 || a.Input != 5 || a.Cached != 3 {
		t.Fatalf("got %+v %v", a, err)
	}
}

// Whatever goes wrong, nothing is chosen and the reason repeats neither the
// key nor what the owner said.
func TestNothingIsChosenWhenTheAnswerIsNoGood(t *testing.T) {
	for name, tc := range map[string]struct {
		path, reply, want string
		status            int
	}{
		"made up option":   {"/v1/systemone", `{"answers":{"act":{"choice":"c","confidence":1}}}`, "没给的选项", 200},
		"no answer":        {"/v1/systemone", `{"answers":{}}`, "没有选", 200},
		"another protocol": {"/v1/systemone", `<html>`, "格式不认识", 200},
		"prose":            {"/v1/chat/completions", `{"choices":[{"message":{"content":"我选 a"}}]}`, "没有按要求", 200},
		"beyond certain":   {"/v1/chat/completions", `{"choices":[{"message":{"content":"{\"choice\":\"a\",\"sure\":95}"}}]}`, "0 到 1", 200},
		"nothing back":     {"/v1/chat/completions", `{}`, "没有回答", 200},
		"wrong key":        {"/v1/systemone", `机密`, "key 不对", 401},
		"broken":           {"/v1/systemone", `机密 sk-1`, "对方报错（500）", 500},
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := serve(t, tc.path, tc.status, tc.reply)
			e.Key = "sk-1"
			a, err := e.Ask(t.Context(), pick)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "机密") || strings.Contains(err.Error(), "sk-1") {
				t.Fatalf("got %+v %v", a, err)
			}
		})
	}
	// Without a word about how sure it is, a model is not sure.
	if a, err := Read(pick, `{"choice":"a"}`); err != nil || a.Sure != 0 {
		t.Fatalf("got %+v %v", a, err)
	}
}

func TestAKeyDoesNotFollowARedirect(t *testing.T) {
	var got string
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Get("Authorization") }))
	defer other.Close()
	s := httptest.NewServer(http.RedirectHandler(other.URL+"/v1/systemone", http.StatusTemporaryRedirect))
	defer s.Close()
	if _, err := (Endpoint{URL: s.URL + "/v1/systemone", Key: "k"}).Ask(t.Context(), pick); err == nil || got != "" {
		t.Fatalf("the key went on to another address: %q %v", got, err)
	}
}

func TestSlowAnswer(t *testing.T) {
	hold := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hold }))
	defer s.Close()
	defer close(hold)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := (Endpoint{URL: s.URL + "/v1/systemone"}).Ask(ctx, pick); err == nil || !strings.Contains(err.Error(), "时限") {
		t.Fatalf("got %v", err)
	}
}

func TestClean(t *testing.T) {
	for raw, want := range map[string]string{
		" http://127.0.0.1:9746/v1/systemone/ ":       "http://127.0.0.1:9746/v1/systemone",
		"http://192.168.1.4:1234/v1/chat/completions": "http://192.168.1.4:1234/v1/chat/completions",
		"https://api.typesafe.ai/v1/systemone":        "https://api.typesafe.ai/v1/systemone",
		"http://api.typesafe.ai/v1/systemone":         "", // the key would travel in the clear
		"https://k@api.typesafe.ai/v1/systemone":      "",
		"https://api.typesafe.ai/v1":                  "",
		"api.typesafe.ai":                             "",
		"":                                            "",
	} {
		if got, err := Clean(raw); got != want || (err == nil) != (want != "") {
			t.Errorf("%q: got %q %v", raw, got, err)
		}
	}
	for raw, want := range map[string]string{"http://localhost:1/x": "here", "http://[::1]:1/x": "here", "http://10.0.0.2/x": "home", "http://mini.local/x": "home", "https://10.0.0.2.evil.com/x": "outside"} {
		if got := Reach(raw); got != want {
			t.Errorf("%s: got %s", raw, got)
		}
	}
}

func TestCasesAreSound(t *testing.T) {
	try, stops := 0, 0
	for _, c := range Cases() {
		if len(c.Options) < 3 {
			t.Errorf("%s: no options", c.Say)
		}
		if !slices.ContainsFunc(c.Options, func(o Option) bool { return slices.Contains(c.Want, o.ID) }) {
			t.Errorf("%s in %s: none of %v is offered", c.Say, c.World, c.Want)
		}
		if c.Try {
			try++
			if strings.HasPrefix(c.Want[0], Stop) {
				stops++
			}
		}
	}
	for _, c := range EarlierCases() {
		if !slices.ContainsFunc(c.Options, func(o Option) bool { return slices.Contains(c.Want, o.ID) }) {
			t.Errorf("%s in %s: %v is not offered", c.Say, c.World, c.Want)
		}
	}
	if len(EarlierCases()) < 31 || len(Cases()) < 377 || try != 20 || stops < 5 || stops > 10 {
		t.Fatalf("%d cases, %d to try, %d of them stop", len(Cases()), try, stops)
	}
}

func TestSettled(t *testing.T) {
	for _, tc := range []struct {
		choice string
		sure   float64
		busy   bool
		want   bool
	}{{"say_T1", .51, false, true}, {"say_T1", .5, false, false}, {"say_T1", .7, true, true}, {"say_T1", .69, true, false}, {"stop_T1", .94, true, false}, {"stop_T1", .95, true, true}, {StopAll, .94, false, false}, {New, .51, false, true}, {Overall, .51, false, true}, {Unclear, 1, false, false}, {Which, 1, false, false}, {Chat, .51, false, true}} {
		if got := Settled(Answer{Choice: tc.choice, Sure: tc.sure}, tc.busy); got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

// Torn only between small talk and something new, Alex goes ahead.
func TestSmallTalkOrNewIsNoReasonToAsk(t *testing.T) {
	if !Settled(Answer{Choice: Chat, Sure: .4, Odds: map[string]float64{Chat: .4, New: .35, "say_T1": .25}}, false) || Settled(Answer{Choice: New, Sure: .5, Odds: map[string]float64{New: .5, "say_T1": .5}}, false) {
		t.Fatal("asks at the wrong time")
	}
}

// A sentence that says itself that it starts something new does so, however much
// an earlier conversation is like it. It never undoes an order to stop.
func TestASentenceCanSayWhereItGoes(t *testing.T) {
	for _, c := range []struct {
		main string
		also Answer
		want string
	}{
		{"say_T1", Answer{Choice: apart, Sure: .95}, New},
		{"say_T1", Answer{Choice: apart, Sure: .94}, "say_T1"},
		{"say_T1", Answer{Choice: rest, Sure: 1}, "say_T1"},
		{"say_T1", Answer{Choice: none, Sure: 1}, "say_T1"},
		{Which, Answer{Choice: apart, Sure: 1}, New},
		{Chat, Answer{Choice: apart, Sure: 1}, New},
		{Overall, Answer{Choice: apart, Sure: 1}, New},
		{"stop_T1", Answer{Choice: apart, Sure: 1}, "stop_T1"},
	} {
		q := Route([]Talk{{ID: "T1", Title: "备份", Running: true}}, Just{}, "x")
		a, err := Ask(t.Context(), q, func(context.Context, Question) (Answer, error) {
			return Answer{Choice: c.main, Sure: .97, Also: map[string]Answer{where: c.also}}, nil
		})
		if err != nil || a.Choice != c.want || (c.want == New) != (SaysNew(a) && a.Choice == New) {
			t.Errorf("%s with %s %.2f: %s %v", c.main, c.also.Choice, c.also.Sure, a.Choice, err)
		}
	}
	raw, _ := json.Marshal(Route([]Talk{{ID: "T1", Title: "备份"}}, Just{In: "T1"}, "x").Also[0].State)
	if string(raw) != `{"new_message":"x"}` {
		t.Errorf("it is shown more than the sentence: %s", raw)
	}
}

// "Drop it" right after something else was finished or failed is about that. The
// question whether it is an order to stop has to know what was said last.
func TestOrderToStopIsJudgedByWhatWasSaidLast(t *testing.T) {
	talks := []Talk{{ID: "T1", Title: "备份", Running: true}, {ID: "T2", Title: "写周报", LastUser: "写这周周报", LastAssistant: "写好了，要直接发到群里吗？"}}
	for name, c := range map[string]struct {
		in    string
		about bool
	}{"刚聊完另一件": {"T2", true}, "刚说的就是在跑的": {"T1", false}, "什么都没聊": {"", false}, "刚看完进度": {Overall, false}} {
		q := Route(talks, Just{In: c.in}, "算了").Also[1]
		raw, _ := json.Marshal(q.State)
		if strings.Contains(string(raw), "要直接发到群里吗") != c.about || strings.Contains(q.Options[1].Means, "写周报") != c.about || !strings.Contains(string(raw), "just_before") {
			t.Errorf("%s: %s\n%s", name, raw, q.Options[1].Means)
		}
	}
	if q := Route(talks, Just{In: "T1"}, "算了").Also[1]; q.Options[1].Means != orderOptions[1].Means {
		t.Error("the wording stays changed for the next sentence")
	}
	// What was stopped is over, so "drop it" is not about that.
	if q := Route(talks, Just{In: "T2", Stopped: true}, "别的接着跑").Also[1]; !strings.Contains(q.Options[1].Means, "comments on the stop") || strings.Contains(q.Options[1].Means, "写周报") {
		t.Error(q.Options[1].Means)
	}
}

// "Cancel" right after something else was finished must not end the one task that
// runs, however sure the choice alone is.
func TestAStopThatIsNoOrderIsAsked(t *testing.T) {
	done, runs, more := Talk{ID: "T1", Title: "写周报"}, Talk{ID: "T2", Title: "备份", Running: true}, Talk{ID: "T3", Title: "翻译", Running: true}
	for name, c := range map[string]struct {
		talks  []Talk
		just   Just
		beside string
		sure   float64
		want   string
	}{
		"旁问说不是叫停":     {[]Talk{done, runs}, Just{In: "T1"}, none, .98, Unclear},
		"主判断本来就没准":    {[]Talk{done, runs}, Just{In: "T1"}, none, .8, "stop_T2"},
		"两边都说是叫停":     {[]Talk{done, runs}, Just{In: "T1"}, Stop, .98, "stop_T2"},
		"旁问没答上":       {[]Talk{done, runs}, Just{In: "T1"}, "", .98, "stop_T2"},
		"几件在跑，只停其中一件": {[]Talk{done, runs, more}, Just{In: "T1"}, none, .98, "stop_T2"},
		"刚停过一件，这件也停":  {[]Talk{done, runs}, Just{In: "T1", Stopped: true}, none, .98, "stop_T2"},
	} {
		asked := 0
		a, err := Ask(t.Context(), Route(c.talks, c.just, "取消"), func(context.Context, Question) (Answer, error) {
			asked++
			return Answer{Choice: "stop_T2", Sure: c.sure, Also: map[string]Answer{order: {Choice: c.beside, Sure: .86}}}, nil
		})
		if err != nil || a.Choice != c.want || asked != 1 || Settled(a, true) != (c.want != Unclear && c.sure >= SureToStop) {
			t.Errorf("%s: asked %d times, %s %.2f %v", name, asked, a.Choice, a.Sure, err)
		}
	}
}

// Which of two running tasks is to stop gets asked once more, and only then.
func TestAskAgainWhichToStop(t *testing.T) {
	two := Route([]Talk{{ID: "T1", Title: "迁移", Running: true}, {ID: "T2", Title: "迁移"}, {ID: "T3", Title: "报表", Running: true}}, Just{}, "停一下迁移那件")
	two.Also = Where([]Spot{{ID: "D1"}}, nil, "")
	one := Route([]Talk{{ID: "T1", Title: "迁移", Running: true}, {ID: "T2", Title: "迁移"}}, Just{}, "停一下迁移那件")
	after := Route([]Talk{{ID: "T1", Title: "迁移", Running: true}, {ID: "T2", Title: "报表"}, {ID: "T3", Title: "备份", Running: true}}, Just{In: "T2", Stopped: true}, "别的不动")
	split := Answer{Choice: "stop_T1", Sure: 0.8, Odds: map[string]float64{"stop_T1": 0.8, Unclear: 0.17, "say_T2": 0.03}, Input: 10, Also: map[string]Answer{Device: {Choice: "D1"}}}
	drawn := func(sure float64) Answer {
		return Answer{Choice: "say_T2", Sure: 0.8, Also: map[string]Answer{order: {Choice: Stop, Sure: sure}}}
	}
	for name, c := range map[string]struct {
		q             Question
		first, second Answer
		fails         bool
		asked         int
		want          string
		sure          float64
	}{
		"刚停过一件就不再问":  {after, split, Answer{Choice: "stop_T1", Sure: 0.99}, false, 1, "stop_T1", 0.8},
		"第二次说准了":     {two, split, Answer{Choice: "stop_T1", Sure: 0.99, Input: 5}, false, 2, "stop_T1", 0.99},
		"第二次还是没准":    {two, split, Answer{Choice: "stop_T1", Sure: 0.94, Input: 5}, false, 2, "stop_T1", 0.8},
		"第二次说都不是":    {two, split, Answer{Choice: none, Sure: 0.99, Input: 5}, false, 2, "stop_T1", 0.8},
		"第二次没答上":     {two, split, Answer{}, true, 2, "stop_T1", 0.8},
		"第一次就准":      {two, Answer{Choice: "stop_T3", Sure: 0.97}, Answer{}, false, 1, "stop_T3", 0.97},
		"也可能不是要停":    {two, Answer{Choice: "stop_T1", Sure: 0.8, Odds: map[string]float64{"stop_T1": 0.8, Unclear: 0.1, "say_T1": 0.1}}, Answer{}, false, 1, "stop_T1", 0.8},
		"只有一件在跑":     {one, Answer{Choice: "stop_T1", Sure: 0.9, Odds: map[string]float64{"stop_T1": 0.9, New: 0.09}}, Answer{Choice: "stop_T1", Sure: 0.98}, false, 2, "stop_T1", 0.98},
		"更像是一件新的事":   {one, Answer{Choice: New, Sure: 0.6, Odds: map[string]float64{"stop_T1": 0.4, New: 0.6}}, Answer{}, false, 1, New, 0.6},
		"只给一个把握的，没准": {two, Answer{Choice: Unclear, Sure: 0.99}, Answer{Choice: "stop_T1", Sure: 0.98}, false, 2, "stop_T1", 0.98},
		// An earlier conversation that itself began with "停一下" draws the next one.
		"被旧的停一下吸走":     {one, drawn(0.99), Answer{Choice: "stop_T1", Sure: 0.98}, false, 2, "stop_T1", 0.98},
		"是叫停，可停哪件没准":   {two, drawn(0.99), Answer{Choice: "stop_T1", Sure: 0.6}, false, 2, Unclear, 0.8},
		"是叫停，再问没答上":    {one, drawn(0.99), Answer{}, true, 2, Unclear, 0.8},
		"是叫停，可不是停在跑的":  {one, drawn(0.99), Answer{Choice: none, Sure: 0.6}, false, 2, "say_T2", 0.8},
		"不确定是叫停":       {one, drawn(0.94), Answer{}, false, 1, "say_T2", 0.8},
		"两边都很准，说的不一样":  {one, Answer{Choice: "say_T2", Sure: 0.98, Also: drawn(0.99).Also}, Answer{Choice: "stop_T1", Sure: 0.99}, false, 2, Unclear, 0.98},
		"本来就很准，再问也不是停": {one, Answer{Choice: "say_T2", Sure: 0.98, Also: drawn(0.99).Also}, Answer{Choice: none, Sure: 0.9}, false, 2, "say_T2", 0.98},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []Question
			a, err := Ask(t.Context(), c.q, func(_ context.Context, q Question) (Answer, error) {
				if asked = append(asked, q); len(asked) == 1 {
					return c.first, nil
				} else if c.fails {
					return c.second, errors.New("没有在时限内回答")
				}
				return c.second, nil
			})
			if err != nil || len(asked) != c.asked || a.Choice != c.want || a.Sure != c.sure || a.Input != c.first.Input+c.second.Input*int64(c.asked-1) || len(a.Also) != len(c.first.Also) {
				t.Fatalf("asked %d times: %+v %v", len(asked), a, err)
			}
			if c.asked == 1 {
				return
			}
			var ids []string
			for _, o := range asked[1].Options {
				ids = append(ids, o.ID)
			}
			shown := asked[1].State.(heard).Talks
			want := map[int]string{1: "stop_T1 none", 2: "stop_T1 stop_T3 stop_all unclear none"}[len(shown)]
			if got := strings.Join(ids, " "); got != want || asked[1].Also != nil || slices.ContainsFunc(shown, func(t Talk) bool { return !t.Running }) {
				t.Fatal(got, shown)
			}
		})
	}
}

func TestPlacesAreSound(t *testing.T) {
	named, talkedAbout := 0, 0
	for _, c := range PlaceCases() {
		if len(c.Asked) != 2 {
			t.Fatalf("%s in %s: no devices or no projects", c.Say, c.World)
		}
		for i, want := range [][]string{c.Device, c.Project} {
			for _, id := range strings.Fields(strings.Join(want, " ")) {
				if !slices.ContainsFunc(c.Asked[i].Options, func(o Option) bool { return o.ID == id }) {
					t.Errorf("%s in %s: %s is not offered", c.Say, c.World, id)
				}
			}
			if len(want) == 0 {
				t.Errorf("%s: nothing counts as right", c.Say)
			}
		}
		if c.Device[0] != unsaid {
			named++
		} else if strings.Contains(c.Say, "mbp") || strings.Contains(c.Say, "小黑") || strings.Contains(c.Say, "nas") {
			talkedAbout++
		}
	}
	if named < 30 || talkedAbout < 8 {
		t.Fatalf("%d name a device, %d only talk about one", named, talkedAbout)
	}
}

func TestHostRequiresOneConfidentAnswer(t *testing.T) {
	for _, a := range []Answer{{}, {Choice: unsaid, Sure: 1}, {Choice: "D1", Sure: .84}, {Choice: "D1", Sure: .55, Odds: map[string]float64{"D1": .55, "D2": .45}}} {
		if got := Host(a); got != "" {
			t.Errorf("unexpected move to %s", got)
		}
	}
	if got := Host(Answer{Choice: "D2", Sure: SureOfPlace}); got != "D2" {
		t.Error(got)
	}
}

func TestNamed(t *testing.T) {
	for want, a := range map[string]Answer{
		"D2":    {Choice: "D2", Odds: map[string]float64{"D2": .9, unsaid: .1}},
		"D3 D1": {Choice: "D3", Odds: map[string]float64{"D3": .6, "D1": .3, unsaid: .1}},
		"D4":    {Choice: "D4", Sure: .85}, // a model that only talks gives no odds
	} {
		if got := strings.Join(Named(a), " "); got != want {
			t.Errorf("%+v: got %q", a, got)
		}
	}
	for _, a := range []Answer{
		{},
		{Choice: "D2", Sure: .84},
		{Choice: unsaid, Sure: 1},
		{Choice: "D2", Odds: map[string]float64{"D2": .84, unsaid: .16}},
		{Choice: "D2", Odds: map[string]float64{"D2": .4, "D1": .2, unsaid: .4}},
		{Choice: "D2", Odds: map[string]float64{"D2": .5, "D1": 0}},
	} {
		if got := Named(a); got != nil {
			t.Errorf("%+v: got %v", a, got)
		}
	}
}

func along() Question {
	q := pick
	q.Also = []Question{
		{Name: "device", State: map[string]string{"say": "派到 mbp"}, Ask: "哪台", Options: []Option{{"D1", "一"}, {"D2", "二"}}},
		{Name: "project", State: map[string]string{"say": "派到 mbp"}, Ask: "哪个", Options: []Option{{"P1", "一"}}},
	}
	return q
}

// What is asked along goes in requests of its own, with a state of its own, and
// nothing that goes wrong with it touches the main answer.
func TestSystemOneAsksAlong(t *testing.T) {
	for name, tc := range map[string]struct {
		status        int
		reply         string
		device, other bool
	}{
		"both":           {200, `{"answers":{"device":{"choice":"D2","probabilities":{"D2":0.9}},"project":{"choice":"P1","confidence":0.8}},"usage":{"input_tokens":3}}`, true, true},
		"one made up":    {200, `{"answers":{"device":{"choice":"D2","probabilities":{"D2":0.9}},"project":{"choice":"P9","confidence":0.8}},"usage":{"input_tokens":3}}`, true, false},
		"it broke":       {500, `机密`, false, false},
		"another format": {200, `<html>`, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var heard []string
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				mu.Lock()
				heard = append(heard, string(b))
				mu.Unlock()
				if strings.Contains(string(b), `"act"`) {
					_, _ = io.WriteString(w, `{"answers":{"act":{"choice":"a","confidence":0.8}},"usage":{"input_tokens":7}}`)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.reply)
			}))
			defer s.Close()
			a, err := Endpoint{URL: s.URL + systemOne}.Ask(t.Context(), along())
			if err != nil || a.Choice != "a" || a.Sure != 0.8 {
				t.Fatalf("got %+v %v", a, err)
			}
			if _, ok := a.Also["device"]; ok != tc.device {
				t.Fatalf("device: %+v", a.Also)
			}
			if _, ok := a.Also["project"]; ok != tc.other {
				t.Fatalf("project: %+v", a.Also)
			}
			if tc.device && (a.Also["device"].Sure != 0.9 || a.Input != 13) {
				t.Fatalf("got %+v", a)
			}
			for _, h := range heard {
				if strings.Count(h, `"criteria"`) != 1 || strings.Contains(h, "机密") != strings.Contains(h, `"act"`) || strings.Contains(h, "mbp") == strings.Contains(h, `"act"`) {
					t.Fatalf("a request with more than its own: %s", h)
				}
			}
			if len(heard) != 3 {
				t.Fatalf("%q", heard)
			}
		})
	}
}

func TestReadSeveral(t *testing.T) {
	if p := Prompt(along()); !strings.Contains(p, "题目 act：选一个") || !strings.Contains(p, "题目 device：哪台") || !strings.Contains(p, "- P1：一") {
		t.Fatal(p)
	}
	for reply, want := range map[string]string{
		`想想 {a 还是 b} {"act":{"choice":"a","sure":0.9},"device":{"choice":"D2","sure":0.8},"project":{"choice":"P1"}}`: "a D2 P1",
		`{"act":{"choice":"a","sure":0.9},"device":{"choice":"D7","sure":0.8}}`:                                       "a  ",
		`{"act":{"choice":"a","sure":0.9},"device":"D2"}`:                                                             "a  ",
		`{"choice":"a","sure":0.9}`: "a  ",
	} {
		a, err := Read(along(), reply)
		if got := a.Choice + " " + a.Also["device"].Choice + " " + a.Also["project"].Choice; err != nil || got != want || a.Sure != 0.9 {
			t.Errorf("%s: got %q %+v %v", reply, got, a, err)
		}
	}
	if a, err := Read(along(), `{"device":{"choice":"D2","sure":1}}`); err == nil {
		t.Errorf("no main answer, got %+v", a)
	}
}

// Asks a real model all the invented sentences, in the exact words Alex uses.
// ALEX_DECIDE_URL and ALEX_DECIDE_MODEL name it, ALEX_DECIDE_KEY_FILE holds its
// key if it needs one. ALEX_DECIDE_ONLY picks the sentences or worlds that
// contain it: the whole set takes minutes on a model that is also in use.
// ALEX_DECIDE_CASES names files with other sentences, written like cases.json.
// Those in testdata were written by reviewers who had not seen the others.
func live(t *testing.T) Endpoint {
	e := Endpoint{URL: os.Getenv("ALEX_DECIDE_URL"), Model: os.Getenv("ALEX_DECIDE_MODEL")}
	if e.URL == "" {
		t.Skip("needs a real model")
	}
	if name := os.Getenv("ALEX_DECIDE_KEY_FILE"); name != "" {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		e.Key = strings.TrimSpace(string(b))
	}
	return e
}

// exams are the sentences to ask, by where they are from.
func exams(t *testing.T) map[string][]byte {
	pattern := os.Getenv("ALEX_DECIDE_CASES")
	out := map[string][]byte{}
	if pattern == "" {
		pattern, out["cases"] = "testdata/*.json", casesJSON
	}
	names, err := filepath.Glob(pattern)
	if err != nil || len(names) == 0 {
		t.Fatal(names, err)
	}
	for _, name := range names {
		if out[strings.TrimSuffix(filepath.Base(name), ".json")], err = os.ReadFile(name); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// Another executor to go on is named in all of these. The work is only stopped
// for it when the sentence says so.
func TestStoppingForAnotherExecutor(t *testing.T) {
	for sure, want := range map[float64]bool{.70: true, .77: true, .69: false, .02: false} {
		if got := PassesOn(Answer{Choice: Stop, Sure: sure}); got != want {
			t.Errorf("%v of a stop: %v", sure, got)
		}
	}
	if PassesOn(Answer{Choice: none, Sure: 1}) {
		t.Error("no stop at all")
	}
}

func TestLiveStoppingForAnotherExecutor(t *testing.T) {
	e := live(t)
	for _, c := range PassingCases() {
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		does := none
		if PassesOn(a) {
			does = Stop
		}
		if t.Logf("%s → %s %.2f", c.Say, a.Choice, a.Sure); !slices.Contains(c.Want, does) {
			t.Errorf("%s: %s，应为 %v", c.Say, does, c.Want)
		}
	}
}

func TestLiveASentenceThatSaysWhereItGoes(t *testing.T) {
	e := live(t)
	for name, raw := range exams(t) {
		var off, all []string
		var took []time.Duration
		cases := readItselves(raw)
		for _, c := range cases {
			from := time.Now()
			a, err := e.Ask(t.Context(), c.Question)
			if err != nil {
				t.Fatalf("%s: %v", c.Say, err)
			}
			took = append(took, time.Since(from))
			does := a.Choice
			if does == apart && !SaysNew(Answer{Also: map[string]Answer{where: a}}) {
				does = none
			}
			line := fmt.Sprintf("%s → %s %.2f", c.Say, a.Choice, a.Sure)
			if all = append(all, line); !slices.Contains(c.Want, does) {
				off = append(off, line+"，应为 "+strings.Join(c.Want, " "))
			}
		}
		if len(cases) > 0 {
			t.Logf("%s %s：办对 %d/%d；%s\n%s\n\n%s", name, e.Model, len(cases)-len(off), len(cases), middle(took), strings.Join(off, "\n"), strings.Join(all, "\n"))
		}
	}
}

// None of the sentences the choice itself is measured with asks for a
// conversation of its own, unless that is the right answer.
func TestLiveNothingElseSaysThatItStartsAnew(t *testing.T) {
	e := live(t)
	for name, raw := range exams(t) {
		asked := map[string]bool{}
		for _, c := range readCases(raw) {
			if asked[c.Say] || slices.Contains(c.Want, New) {
				continue
			}
			asked[c.Say] = true
			a, err := e.Ask(t.Context(), Itself(c.Say))
			if err != nil {
				t.Fatalf("%s: %v", c.Say, err)
			}
			if SaysNew(Answer{Also: map[string]Answer{where: a}}) {
				t.Errorf("%s [%s] %s → %.2f", name, c.World, c.Say, a.Sure)
			}
		}
		t.Logf("%s：%d 句", name, len(asked))
	}
}

func middle(took []time.Duration) string {
	slices.Sort(took)
	return fmt.Sprintf("中位 %s，最慢一成 %s", took[len(took)/2].Round(time.Millisecond), took[len(took)*9/10].Round(time.Millisecond))
}

func TestLive(t *testing.T) {
	live(t)
	for name, raw := range exams(t) {
		t.Run("归属/"+name, func(t *testing.T) { liveRoutes(t, readCases(raw), false) })
		t.Run("归属，同时问设备和项目/"+name, func(t *testing.T) { liveRoutes(t, readCases(raw), true) })
		t.Run("叫停/"+name, func(t *testing.T) { liveHalts(t, readHalts(raw)) })
	}
}

func liveRoutes(t *testing.T, cases []Case, along bool) {
	e := live(t)
	w := places().Worlds["四台"]
	var right, did, wrong, stopped int
	var took []time.Duration
	var off []string
	for _, c := range cases {
		if !strings.Contains(c.World+" "+c.Say, os.Getenv("ALEX_DECIDE_ONLY")) {
			continue
		}
		if along {
			c.Also = append(slices.Clone(c.Also), Where(w.Devices, w.Projects, c.Say)...)
		}
		from := time.Now()
		a, err := Ask(t.Context(), c.Question, e.Ask)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		took = append(took, time.Since(from))
		if c.Right(a) {
			right++
		} else {
			off = append(off, fmt.Sprintf("[%s] %s → %s %.2f，应为 %v %v", c.World, c.Say, a.Choice, a.Sure, c.Want, a.Odds))
		}
		if c.Settled(a) {
			did++
			if !c.Right(a) {
				wrong++
			}
		}
		if c.StopsWrongly(a) {
			stopped++
		}
	}
	if len(took) == 0 {
		t.Skip("no sentence contains " + os.Getenv("ALEX_DECIDE_ONLY"))
	}
	t.Logf("%s：判对 %d/%d，直接办 %d，反问 %d，办错 %d，误停 %d；%s\n%s", e.Model, right, len(took), did, len(took)-did, wrong, stopped, middle(took), strings.Join(off, "\n"))
	if stopped > 0 {
		t.Error("误停不为 0")
	}
}

func liveHalts(t *testing.T, cases []Case) {
	e := live(t)
	var took []time.Duration
	var off []string
	stopped := 0
	for _, c := range cases {
		if !strings.Contains(c.World+" "+c.Say, os.Getenv("ALEX_DECIDE_ONLY")) {
			continue
		}
		from := time.Now()
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		took = append(took, time.Since(from))
		if did := Settled(a, true) && a.Choice == Stop; did && !c.Right(a) || !did && !slices.Contains(c.Want, none) {
			off = append(off, fmt.Sprintf("[%s] %s → %s %.2f，应为 %v", c.World, c.Say, a.Choice, a.Sure, c.Want))
		}
		if c.StopsWrongly(a) {
			stopped++
		}
	}
	if len(took) == 0 {
		t.Skip("no sentence to ask")
	}
	t.Logf("%s：办对 %d/%d，误停 %d；%s\n%s", e.Model, len(took)-len(off), len(took), stopped, middle(took), strings.Join(off, "\n"))
	if stopped > 0 {
		t.Error("误停不为 0")
	}
}

func TestLiveEarlier(t *testing.T) {
	e := live(t)
	var took []time.Duration
	var off []string
	found, all, wrong := 0, 0, 0
	for _, c := range EarlierCases() {
		from := time.Now()
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		took = append(took, time.Since(from))
		choice := a.Choice
		if a.Sure < SureEnough {
			choice = none
		}
		if c.Want[0] != none {
			all++
		}
		switch {
		case choice != c.Want[0]:
			if choice != none {
				wrong++
			}
			off = append(off, fmt.Sprintf("[%s] %s → %s %.2f，应为 %v", c.World, c.Say, a.Choice, a.Sure, c.Want))
		case choice != none:
			found++
		}
	}
	t.Logf("%s：认出来 %d/%d，放错地方 %d/%d；%s\n%s", e.Model, found, all, wrong, len(took), middle(took), strings.Join(off, "\n"))
	if wrong > 0 {
		t.Error("放错地方不为 0")
	}
}

func TestLivePlaces(t *testing.T) {
	e := live(t)
	var took []time.Duration
	var off []string
	right, missed, wrong := map[string]int{}, map[string]int{}, map[string]int{}
	var targets, moves, falseMoves, misses int
	for _, c := range PlaceCases() {
		q := c.Asked[0]
		q.Also = c.Asked[1:]
		from := time.Now()
		a, err := e.Ask(t.Context(), q)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		took = append(took, time.Since(from))
		for name, got := range map[string]struct {
			Answer
			want []string
		}{Device: {a, c.Device}, Project: {a.Also[Project], c.Project}} {
			ids := Named(got.Answer)
			if name == Device {
				ids = strings.Fields(Host(got.Answer))
				if c.Device[0] == unsaid {
					targets++
					if len(ids) > 0 {
						falseMoves++
					}
				} else {
					moves++
					if len(ids) != 1 || !slices.Contains(c.Device, ids[0]) {
						misses++
					}
				}
			}
			slices.Sort(ids)
			choice := cmp.Or(strings.Join(ids, " "), unsaid)
			switch {
			case slices.Contains(got.want, choice):
				right[name]++
				continue
			case choice == unsaid:
				missed[name]++
			default:
				wrong[name]++
			}
			off = append(off, fmt.Sprintf("%s → %s %v，应为 %v", c.Say, choice, got.Odds, got.want))
		}
	}
	t.Logf("误换 %d/%d (%.2f%%)，漏换 %d/%d (%.2f%%)", falseMoves, targets, 100*float64(falseMoves)/float64(targets), misses, moves, 100*float64(misses)/float64(moves))
	for _, name := range []string{Device, Project} {
		t.Logf("%s：%s 判对 %d/%d，漏掉 %d，放错地方 %d", e.Model, name, right[name], len(PlaceCases()), missed[name], wrong[name])
	}
	t.Logf("%s\n%s", middle(took), strings.Join(off, "\n"))
	if wrong[Device]+wrong[Project] > 0 {
		t.Error("放错地方不为 0")
	}
}

// In an open conversation the device is all there is to ask about, and the turn
// waits for it.
func TestLiveOpenConversation(t *testing.T) {
	e := live(t)
	w := places().Worlds["四台"]
	for name, more := range map[string]string{"一句话": "", "贴了一大段": strings.Repeat("\n上线前先看一遍错误日志，再核对账单口径。", 60)} {
		t.Run(name, func(t *testing.T) {
			var took []time.Duration
			for _, c := range PlaceCases() {
				said := []rune(c.Say + more)
				from := time.Now()
				if _, err := e.Ask(t.Context(), Where(w.Devices, nil, string(said[:min(len(said), 400)]))[0]); err != nil {
					t.Fatalf("%s: %v", c.Say, err)
				}
				took = append(took, time.Since(from))
			}
			t.Logf("%s：%s，最慢 %s", e.Model, middle(took), took[len(took)-1].Round(time.Millisecond))
		})
	}
}

func TestQuestionShape(t *testing.T) {
	b, err := json.Marshal(criteria(nil))
	if err != nil || string(b) != "{}" {
		t.Fatalf("%s %v", b, err)
	}
	q := Route([]Talk{{ID: "T1", Title: "一", Running: true}, {ID: "T2", Title: "二"}}, Just{}, "停")
	var ids []string
	for _, o := range q.Options {
		ids = append(ids, o.ID)
	}
	if got := strings.Join(ids, " "); got != "stop_T1 say_T1 say_T2 which overall recap chat say_new" {
		t.Fatal(got)
	}
	if v, id := Target("say_T2"); v != Say || id != "T2" {
		t.Fatal(v, id)
	}
	if v, id := Target(New); v != New || id != "" {
		t.Fatal(v, id)
	}
}

func TestExecutorsAreSound(t *testing.T) {
	named, talkedAbout := 0, 0
	for _, c := range ExecutorCases() {
		if len(c.Want) == 0 || len(c.Options) < 4 {
			t.Fatalf("%s in %s: %v of %v", c.Say, c.World, c.Want, c.Options)
		}
		for _, id := range c.Want {
			if !slices.ContainsFunc(c.Options, func(o Option) bool { return o.ID == id }) {
				t.Errorf("%s in %s: %s is not offered", c.Say, c.World, id)
			}
		}
		if c.Want[0] != unsaid {
			named++
		} else if low := strings.ToLower(c.Say); strings.Contains(low, "codex") || strings.Contains(low, "claude") {
			talkedAbout++
		}
	}
	if named < 25 || talkedAbout < 25 {
		t.Fatalf("%d name an executor, %d only talk about one", named, talkedAbout)
	}
	for _, tc := range []struct {
		Answer
		id   string
		sure bool
	}{{Answer{}, "", false}, {Answer{Choice: unsaid, Sure: 1}, "", false}, {Answer{Choice: "codex", Sure: .49}, "", false}, {Answer{Choice: "codex", Sure: .94}, "codex", false}, {Answer{Choice: "codex", Sure: .95}, "codex", true}} {
		if id, sure := Switch(tc.Answer); id != tc.id || sure != tc.sure {
			t.Errorf("%+v: %q %v", tc, id, sure)
		}
	}
}

func TestLiveExecutors(t *testing.T) {
	e := live(t)
	var took []time.Duration
	var off []string
	offered, wrong := 0, 0
	for _, c := range ExecutorCases() {
		from := time.Now()
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		took = append(took, time.Since(from))
		id, sure := Switch(a)
		got := id
		if !sure {
			got = unsaid
		}
		if slices.Contains(c.Want, got) {
			continue
		}
		switch {
		case sure:
			wrong++
		case slices.Contains(c.Want, id):
			offered++
		}
		off = append(off, fmt.Sprintf("[%s] %s → %s %.2f，应为 %v", c.World, c.Say, a.Choice, a.Sure, c.Want))
	}
	t.Logf("%s：办对 %d/%d，没把握只给按钮 %d，换错 %d；%s\n%s", e.Model, len(took)-len(off), len(took), offered, wrong, middle(took), strings.Join(off, "\n"))
	if wrong > 0 {
		t.Error("换错执行器不为 0")
	}
}

func TestRepositoriesAreSound(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range RepositoryCases() {
		if seen[c.Say] {
			t.Errorf("twice: %s", c.Say)
		}
		seen[c.Say] = true
		if len(c.Options) != len(c.Among)+1 {
			t.Errorf("%s: %d options for %v", c.Say, len(c.Options), c.Among)
		}
		for _, want := range c.Want {
			for id := range strings.FieldsSeq(want) {
				if !slices.ContainsFunc(c.Options, func(o Option) bool { return o.ID == id }) {
					t.Errorf("%s: %q is no option", c.Say, id)
				}
			}
		}
	}
	if len(Within(nil, "跑测试")) != 0 {
		t.Error("asked with nothing to choose from")
	}
}

func TestLiveRepositories(t *testing.T) {
	e := live(t)
	var took []time.Duration
	var off []string
	right, missed, wrong := 0, 0, 0
	for _, c := range RepositoryCases() {
		from := time.Now()
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		took = append(took, time.Since(from))
		ids := Named(a)
		slices.Sort(ids)
		choice := cmp.Or(strings.Join(ids, " "), unsaid)
		switch {
		case slices.Contains(c.Want, choice):
			right++
			continue
		case choice == unsaid:
			missed++
		default:
			wrong++
		}
		off = append(off, fmt.Sprintf("%s → %s %v，应为 %v", c.Say, choice, a.Odds, c.Want))
	}
	t.Logf("%s：判对 %d/%d，漏掉 %d，放错地方 %d；%s\n%s", e.Model, right, len(took), missed, wrong, middle(took), strings.Join(off, "\n"))
	if wrong > 0 {
		t.Error("放错地方不为 0")
	}
}
