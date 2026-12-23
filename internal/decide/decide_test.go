package decide

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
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
		if len(c.Options) < 4 {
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
	if len(Cases()) < 143 || try != 20 || stops < 5 || stops > 10 {
		t.Fatalf("%d cases, %d to try, %d of them stop", len(Cases()), try, stops)
	}
}

func TestSettled(t *testing.T) {
	for _, tc := range []struct {
		choice string
		sure   float64
		want   bool
	}{{"say_T1", .7, true}, {"say_T1", .69, false}, {"stop_T1", .94, false}, {"stop_T1", .95, true}, {StopAll, .94, false}, {New, .7, true}, {Overall, .7, true}, {Unclear, 1, false}, {Which, 1, false}, {Chat, .7, true}} {
		if got := Settled(Answer{Choice: tc.choice, Sure: tc.sure}); got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

// Torn only between small talk and something new, Alex goes ahead.
func TestSmallTalkOrNewIsNoReasonToAsk(t *testing.T) {
	if !Settled(Answer{Choice: Chat, Sure: .5, Odds: map[string]float64{Chat: .5, New: .45}}) || Settled(Answer{Choice: New, Sure: .5, Odds: map[string]float64{New: .5, "say_T1": .5}}) {
		t.Fatal("asks at the wrong time")
	}
}

// Runs every sentence against a real model, in the exact words Alex
// uses. ALEX_DECIDE_URL and ALEX_DECIDE_MODEL name it, ALEX_DECIDE_KEY_FILE
// holds its key if it needs one.
func TestLive(t *testing.T) {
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
	var right, did, wrong, stopped int
	var took []time.Duration
	var off []string
	from, _ := strconv.Atoi(os.Getenv("ALEX_DECIDE_FROM")) // skip this many, to try a wording on the last ones
	for _, c := range Cases()[from:] {
		from := time.Now()
		a, err := e.Ask(t.Context(), c.Question)
		if err != nil {
			t.Fatalf("%s: %v", c.Say, err)
		}
		took = append(took, time.Since(from))
		if c.Right(a) {
			right++
		} else {
			off = append(off, fmt.Sprintf("%s → %s %.2f，应为 %v", c.Say, a.Choice, a.Sure, c.Want))
		}
		if Settled(a) {
			did++
			if !c.Right(a) {
				wrong++
			}
		}
		if c.StopsWrongly(a) {
			stopped++
		}
	}
	slices.Sort(took)
	n := len(took)
	t.Logf("%s：判对 %d/%d，直接办 %d，反问 %d，办错 %d，误停 %d；中位 %s，最慢一成 %s\n%s", e.Model, right, n, did, n-did, wrong, stopped,
		took[n/2].Round(time.Millisecond), took[n*9/10].Round(time.Millisecond), strings.Join(off, "\n"))
	if stopped > 0 {
		t.Error("误停不为 0")
	}
}

func TestQuestionShape(t *testing.T) {
	b, err := json.Marshal(criteria(nil))
	if err != nil || string(b) != "{}" {
		t.Fatalf("%s %v", b, err)
	}
	q := Route([]Talk{{ID: "T1", Title: "一", Running: true}, {ID: "T2", Title: "二"}}, "停")
	var ids []string
	for _, o := range q.Options {
		ids = append(ids, o.ID)
	}
	if got := strings.Join(ids, " "); got != "stop_T1 say_T1 say_T2 which overall chat say_new" {
		t.Fatal(got)
	}
	if v, id := Target("say_T2"); v != Say || id != "T2" {
		t.Fatal(v, id)
	}
	if v, id := Target(New); v != New || id != "" {
		t.Fatal(v, id)
	}
}
