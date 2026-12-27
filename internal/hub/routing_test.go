package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// shown is what the classifier got to see for its last question.
func (d *decider) shown() (talks []decide.Talk, just map[string]string, said string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var s struct {
		Talks []decide.Talk     `json:"conversations"`
		Just  map[string]string `json:"just_before"`
		Said  string            `json:"new_message"`
	}
	_ = json.Unmarshal([]byte(d.state[len(d.state)-1]), &s)
	return s.Talks, s.Just, s.Said
}

func running(t *testing.T, h *Hub, tid domain.ThreadID) bool {
	t.Helper()
	live, err := h.store.LiveTurns(t.Context(), tid)
	if err != nil {
		t.Fatal(err)
	}
	return len(live) > 0
}

// "Drop it" said after something else was finished is about that. The backup
// that happens to run must not pay for it.
func TestDropWhatWasJustTalkedAbout(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			d.says(decide.New, "", 1)
			work := tell(t, h, "", "跑全量备份").ThreadID
			mac.dispatched(1)
			just := tell(t, h, "", "写这周周报").ThreadID
			mac.answers(mac.dispatched(2), "写好了，要直接发到群里吗？")
			d.says(decide.Say, "写这周周报", 0.98)
			d.order = decide.Stop
			if res := tell(t, h, "", "放弃吧"); res.RouteAction == "stopped" || res.ThreadID != just || !running(t, h, work) {
				t.Fatalf("%+v", res)
			}
			if len(d.seen) == 0 || !strings.Contains(d.seen[len(d.seen)-1], "要直接发到群里吗") {
				t.Fatalf("it was not told what was said last: %q", d.seen)
			}
		})
	}
}

// An earlier conversation that began with "stop" draws the next one to itself.
// The question beside the choice notices, and only then is asked once more.
func TestStopIsNotDrawnToAnOldConversation(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	d.says(decide.New, "", 1)
	atHome(t, h, "停一下旧的定时", nil)
	mac.rest(1)
	work := atHome(t, h, "跑全量备份", nil).ThreadID
	mac.dispatched(2)
	d.mu.Lock()
	d.order = decide.Stop
	d.pick = func(means map[string]string, _ string) (string, float64) {
		if _, again := means["none"]; again {
			return option(means, decide.Stop, "跑全量备份"), 0.98
		}
		return option(means, decide.Say, "停一下旧的定时"), 0.8
	}
	d.mu.Unlock()
	if res := atHome(t, h, "停一下", nil); res.RouteAction != "stopped" || res.ThreadID != work {
		t.Fatalf("%+v", res)
	}
}

// What runs can be stopped however much was talked about since.
func TestStopReachesWorkFromLongAgo(t *testing.T) {
	for _, second := range []bool{false, true} {
		t.Run(map[bool]string{false: "只有它在跑", true: "还有一件刚开始"}[second], func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			old := chat(t, h, "跑全量备份", map[string]string{"harness": "cc"}).ThreadID
			mac.dispatched(1)
			const since = 21 // more than the page lists
			for i := range since {
				chat(t, h, fmt.Sprintf("随口问的第 %d 件", i), map[string]string{"harness": "cc"})
				mac.rest(i + 2)
			}
			if second {
				chat(t, h, "剪播客", map[string]string{"harness": "cc"})
				mac.dispatched(since + 2)
			}
			alone := false
			d.mu.Lock()
			d.pick = func(means map[string]string, _ string) (string, float64) {
				for id, m := range means {
					alone = alone || strings.HasPrefix(id, decide.Stop) && strings.Contains(m, "Nothing else runs")
				}
				return option(means, decide.Stop, "跑全量备份"), 0.99
			}
			d.mu.Unlock()
			res := sayOnWeb(viaDomain)(t, h, "", "停一下")
			if res.RouteAction != "stopped" || res.ThreadID != old || alone == second {
				t.Fatalf("%+v, told that nothing else runs: %v", res, alone)
			}
			if talks, _, _ := d.shown(); len(talks) != 8 {
				t.Fatalf("shown %d conversations", len(talks))
			}
		})
	}
}

// A pasted log is cut before it is asked about. Whole, it takes the model longer
// than anybody waits, and the sentences after it would not be asked about at all.
func TestPastedWordsAreCutForTheClassifier(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	chat(t, h, "接口偶尔超时", map[string]string{"harness": "cc"})
	mac.answers(mac.dispatched(1), "把那段时间的日志贴给我")
	d.says(decide.Say, "接口偶尔超时", 1)
	words := "这是昨晚的日志：" + strings.Repeat("\nupstream timed out", 400) + "\n哪里不对？"
	res := sayOnWeb(viaDomain)(t, h, "", words)
	if _, _, said := d.shown(); len([]rune(said)) > 420 || !strings.HasPrefix(said, "这是昨晚的日志") || !strings.HasSuffix(said, "哪里不对？") {
		t.Fatalf("%d characters: %q", len([]rune(said)), said)
	}
	if cmd := mac.dispatched(2); cmd.ThreadID != res.ThreadID || !strings.HasPrefix(cmd.UserPrompt, words) {
		t.Fatalf("the executor got only %d of %d bytes", len(cmd.UserPrompt), len(words))
	}
}

// "Two of them, rather" is about what was said last, also when that has not been
// sent yet.
func TestWhatWaitsWasSaidLast(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"}).ThreadID
	mac.dispatched(1)
	chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
	mac.answers(mac.dispatched(2), "核对完了，差两条")
	d.says(decide.New, "", 1)
	if res := chat(t, h, "再加一节交接", map[string]string{"thread_id": string(a)}); !res.Held {
		t.Fatalf("%+v", res)
	}
	d.says(decide.Chat, "", 1)
	sayOnWeb(viaDomain)(t, h, "", "不对 加两节")
	talks, just, _ := d.shown()
	k := slices.IndexFunc(talks, func(o decide.Talk) bool { return o.ID == just["conversation"] })
	if k < 0 || talks[k].Title != "整理值班手册" || just["user"] != "再加一节交接" {
		t.Fatalf("%v %v", talks, just)
	}
}

// Of two sentences that wait for turns of their own, the second is still the
// last one said after the first has gone out.
func TestWhatStillWaitsWasSaidLast(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"}).ThreadID
	mac.dispatched(1)
	d.says(decide.New, "", 1)
	chat(t, h, "封面换成蓝色", map[string]string{"thread_id": string(a), "effort": "high"})
	chat(t, h, "目录加上页码", map[string]string{"thread_id": string(a), "effort": "low"})
	time.Sleep(5 * time.Millisecond)
	mac.rest(1)
	if cmd := mac.dispatched(2); strings.Contains(cmd.UserPrompt, "目录加上页码") {
		t.Fatalf("one turn for both: %q", cmd.UserPrompt)
	}
	d.says(decide.Chat, "", 1)
	atHome(t, h, "再说吧", nil)
	if _, just, _ := d.shown(); just["user"] != "目录加上页码" || just["assistant"] != "(has not got to it yet)" {
		t.Fatal(just)
	}
}

// Words that were never sent stay there, but others were said since.
func TestWordsLeftUnsentWereNotSaidLast(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"}).ThreadID
	cmd := mac.dispatched(1)
	d.says(decide.New, "", 1)
	if res := chat(t, h, "封面换成蓝色", map[string]string{"thread_id": string(a)}); !res.Held {
		t.Fatalf("%+v", res)
	}
	mustStop(t, h, a, "停")
	mac.killed(cmd)
	chat(t, h, "目录加上页码", map[string]string{"thread_id": string(a)})
	mac.answers(mac.dispatched(2), "页码加好了，要不要顺便加页眉？")
	d.says(decide.Chat, "", 1)
	atHome(t, h, "要", nil)
	if talks, just, _ := d.shown(); just["user"] != "目录加上页码" || talks[0].LastUser != "目录加上页码" {
		t.Fatalf("%v %v", talks, just)
	}
}

// Work that was stopped or failed is not "still being worked on".
func TestEndedWorkReadsAsEnded(t *testing.T) {
	for _, how := range []string{"停下", "失败"} {
		h, mac := ownerDesk(t)
		d := sorted(t, h)
		a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"}).ThreadID
		cmd := mac.dispatched(1)
		mac.works(cmd, "cli-x")
		if how == "停下" {
			mustStop(t, h, a, "停")
			mac.killed(cmd)
		} else {
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "disk full"}))
		}
		d.says(decide.Chat, "", 1)
		atHome(t, h, "啥情况", nil)
		if _, just, _ := d.shown(); !strings.Contains(just["assistant"], how) {
			t.Errorf("%s: %v", how, just)
		}
	}
}

// A sentence that is taken out of a conversation leaves alone what else was said
// to the same turn, whether that went in while it ran or began it.
func TestMoveKeepsWhatElseTheTurnHeard(t *testing.T) {
	for name, begin := range map[string]func(*testing.T, *Hub, *stopDevice, *decider, domain.ThreadID) protocol.DispatchCommandParams{
		"边跑边听进去的": func(t *testing.T, h *Hub, mac *stopDevice, d *decider, a domain.ThreadID) protocol.DispatchCommandParams {
			mac.rest(1)
			atHome(t, h, "起草发布说明", nil)
			turn := mac.dispatched(2)
			mac.works(turn, "cli-x")
			d.says(decide.New, "", 1)
			if res := chat(t, h, "再加一节交接", map[string]string{"thread_id": string(a)}); !res.Steered {
				t.Fatalf("%+v", res)
			}
			return turn
		},
		"排着合成一轮的": func(t *testing.T, h *Hub, mac *stopDevice, _ *decider, a domain.ThreadID) protocol.DispatchCommandParams {
			if _, err := h.store.Writer().Exec(`UPDATE sessions SET harness='cc' WHERE thread_id=?`, a); err != nil {
				t.Fatal(err)
			}
			atHome(t, h, "再加一节交接", nil)
			atHome(t, h, "起草发布说明", nil)
			mac.rest(1)
			turn := mac.dispatched(2)
			if !strings.Contains(turn.UserPrompt, "再加一节交接") || !strings.Contains(turn.UserPrompt, "起草发布说明") {
				t.Fatalf("not one turn: %q", turn.UserPrompt)
			}
			return turn
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			a := chat(t, h, "整理值班手册", map[string]string{"harness": "fake"}).ThreadID
			mac.dispatched(1)
			d.says(decide.Say, "整理值班手册", 0.95)
			turn := begin(t, h, mac, d, a)
			code, res, body := move(t, h, routeOf(t, h, a, "起草发布说明"), "")
			if code != 200 {
				t.Fatal(body)
			}
			mac.stopped(1)
			mac.killed(turn)
			got := map[domain.ThreadID]string{}
			for n := 3; n <= 4; n++ {
				cmd := mac.dispatched(n)
				got[cmd.ThreadID] = cmd.UserPrompt
			}
			if !strings.Contains(got[a], "再加一节交接") || strings.Contains(got[a], "起草发布说明") || !strings.Contains(got[res.ThreadID], "起草发布说明") {
				t.Fatalf("%q", got)
			}
			if v := openThread(t, h, a).said(); strings.Contains(v, "没有送到") || strings.Count(v, "再加一节交接") != 1 {
				t.Fatal(v)
			}
		})
	}
}

// A turn may get done although it was to stop: at that very moment, or on a
// device the stop did not reach. What else it had heard is done then, too, and
// must not go out once more. Nor when the turn was not stopped and fails later.
func TestMoveOutOfATurnThatGetsDoneAllTheSame(t *testing.T) {
	for _, how := range []string{"设备答应停", "设备没回话", "设备断线", "设备不肯停，后来出错"} {
		t.Run(how, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			a := chat(t, h, "整理值班手册", map[string]string{"harness": "fake"}).ThreadID
			mac.rest(1)
			d.says(decide.Say, "整理值班手册", 0.95)
			atHome(t, h, "起草发布说明", nil)
			turn := mac.dispatched(2)
			mac.works(turn, "cli-x")
			d.says(decide.New, "", 1)
			if res := chat(t, h, "把交接邮件发给值班组", map[string]string{"thread_id": string(a)}); !res.Steered {
				t.Fatalf("%+v", res)
			}
			devices := []*stopDevice{mac}
			switch how {
			case "设备没回话":
				mac.ignores = true
			case "设备断线":
				devices = append(devices, newStopDevice(t, h, "laptop"))
				mac.drop()
			case "设备不肯停，后来出错":
				mac.refuse = "进程没有响应"
			}
			code, res, body := move(t, h, routeOf(t, h, a, "起草发布说明"), "")
			if code != 200 {
				t.Fatal(body)
			}
			if how == "设备断线" {
				mac.connect(turn.SessionID)
			}
			if mac.refuse == "" {
				mac.answers(turn, "说明写好了，邮件已发给值班组")
			} else {
				mac.event(turn.SessionID, protocol.EventSessionError, ending(turn, map[string]any{"error_class": domain.ErrProtocol, "message": "disk full"}))
			}
			chat(t, h, "还有谁没回", map[string]string{"thread_id": string(a)}) // goes out behind whatever waits
			sent := map[domain.ThreadID]string{}
			for until := time.Now().Add(5 * time.Second); !strings.Contains(sent[a], "还有谁没回") || !strings.Contains(sent[res.ThreadID], "起草发布说明"); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(until) {
					t.Fatalf("%q", sent)
				}
				clear(sent)
				for _, dev := range devices {
					for n := 1; n <= dev.count(protocol.MethodDispatchCommand); n++ {
						if cmd := dev.dispatched(n); cmd.CommandID != turn.CommandID {
							sent[cmd.ThreadID] += cmd.UserPrompt + "\n"
						}
					}
				}
			}
			if strings.Contains(sent[a], "把交接邮件发给值班组") {
				t.Fatalf("sent twice: %q", sent[a])
			}
			if v := openThread(t, h, a).said(); strings.Count(v, "把交接邮件发给值班组") != 1 {
				t.Fatal(v)
			}
		})
	}
}

// A page that heard nothing back says it again under the same number.
func TestOrderToStopArrivesTwice(t *testing.T) {
	for _, open := range []bool{true, false} {
		t.Run(map[bool]string{true: "开着那条对话", false: "在首页"}[open], func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"}).ThreadID
			cmd := mac.dispatched(1)
			mac.works(cmd, "cli-x")
			d.says(decide.Stop, "整理值班手册", 0.99)
			body := map[string]string{"prompt": "停一下", "external_msg_id": "web-7"}
			path := "/api/v1/intake/send"
			if open {
				path, body["thread_id"] = "/api/v1/chat/send", string(a)
				d.says(decide.Stop, "", 0.99)
			}
			if res := speak(t, h, path, body, viaDomain); res.RouteAction != "stopped" {
				t.Fatalf("%+v", res)
			}
			mac.stopped(1)
			mac.killed(cmd)
			other := chat(t, h, "核对发布清单", map[string]string{"harness": "cc"}).ThreadID
			mac.dispatched(2)
			d.says(decide.Stop, "核对发布清单", 0.99)
			if res := speak(t, h, path, body, viaDomain); res.RouteAction != "stopped" || res.ThreadID != a || res.StatusText != "已停止。" || !running(t, h, other) {
				t.Fatalf("%+v", res)
			}
			if v := openThread(t, h, a).said(); strings.Count(v, "停一下") != 1 || mac.count(protocol.MethodDispatchCommand) != 2 {
				t.Fatal(v)
			}
		})
	}
}

// With more at work than there is room for, everything can still be stopped, and
// the owner is told that not all of it is listed.
func TestAskingWhichOfManyToStop(t *testing.T) {
	var near []place
	for i := range 7 {
		near = append(near, place{Thread: domain.Thread{ID: domain.ThreadID(fmt.Sprintf("thr_%d", i+1)), Title: fmt.Sprintf("第%d件", i+1)}, running: i < 6})
	}
	q := asking(decide.Answer{Choice: decide.Unclear, Sure: 1}, func(c string) string { return c }, near, near, 6)
	var got []string
	for _, o := range q.Options {
		got = append(got, o.Choice)
	}
	if want := "stop_thr_1 stop_thr_2 stop_thr_3 stop_all say_thr_7 say_new"; strings.Join(got, " ") != want || !strings.Contains(q.Text, "有 6 件在跑，这里只列了 3 件") {
		t.Fatalf("%s: %q", q.Text, got)
	}
	// Those that others can read are not listed.
	if q = asking(decide.Answer{Choice: decide.Unclear, Sure: 1}, func(c string) string { return c }, near[:3], near[:2], -1); !strings.Contains(q.Text, "有 3 件在跑，这里只列了 2 件") {
		t.Fatal(q.Text)
	}
}

// However much is at work, the classifier also gets to see what was talked
// about last.
func TestNearestKeepsRoomForWhatIsDone(t *testing.T) {
	var all []place
	for i := range 14 {
		all = append(all, place{Thread: domain.Thread{ID: domain.ThreadID(fmt.Sprintf("thr_%d", i))}, running: i < 9})
	}
	var ids []string
	for _, p := range nearest(all, 8) {
		ids = append(ids, string(p.ID))
	}
	if want := "thr_0 thr_1 thr_2 thr_3 thr_4 thr_5 thr_6 thr_7 thr_8 thr_9 thr_10 thr_11"; strings.Join(ids, " ") != want {
		t.Fatalf("%q", ids)
	}
}

// Both questions together take no longer than one may.
func TestTwoSlowQuestionsShareTheirTime(t *testing.T) {
	h, mac := ownerDesk(t)
	var rounds atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Questions map[string]any `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		out := map[string]any{}
		for name := range q.Questions {
			choice := decide.New
			if name != "act" {
				choice = decide.Stop
			} else {
				rounds.Add(1)
				time.Sleep(addressPatience * 7 / 10)
			}
			out[name] = map[string]any{"choice": choice, "confidence": 0.94, "probabilities": map[string]float64{choice: 0.99}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": out})
	}))
	t.Cleanup(srv.Close)
	setClassifier(t, h, true, nil, map[string]any{"endpoint": srv.URL + "/v1/systemone", "model": "m"})
	c := readClassifier(t.Context(), h)
	c.Candidates[0].Trial = &ClassifierTrial{At: time.Now(), Right: 20, Of: 20}
	if err := writeClassifier(t.Context(), h, c); err != nil {
		t.Fatal(err)
	}
	chat(t, h, "跑全量备份", map[string]string{"harness": "cc"})
	mac.dispatched(1)
	from := time.Now()
	res := atHome(t, h, "停一下", nil)
	if took := time.Since(from); rounds.Load() != 2 {
		t.Fatalf("asked %d times: %+v", rounds.Load(), res)
	} else if took > addressPatience+time.Second {
		t.Fatalf("it took %s: %+v", took, res)
	}
}

// What others say in a group, and files, are no orders to stop.
func TestOnlyTheOwnersPlainWordsStop(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"}).ThreadID
	mac.dispatched(1)
	d.says(decide.Stop, "", 1)
	group := &OutboxPayload{ChatID: "oc_team", ChatType: "group"}
	for name, c := range map[string]struct {
		req  SendRequest
		want bool
	}{
		"本人":     {SendRequest{Prompt: "停一下", ownerBinding: webOwner}, true},
		"不是本人":   {SendRequest{Prompt: "停一下"}, false},
		"本人在群里说": {SendRequest{Prompt: "停一下", ownerBinding: webOwner, feishuRoute: group}, false},
		"带着文件":   {SendRequest{Prompt: "停一下", ownerBinding: webOwner, AssetIDs: []string{"ast_1"}}, false},
	} {
		before := len(d.questions())
		if got := saysStop(t.Context(), h, &c.req, a); got != c.want || (len(d.questions()) > before) != c.want {
			t.Errorf("%s: %v, asked %d times", name, got, len(d.questions())-before)
		}
	}
}

// A picture is looked at without asking back: where it most likely belongs, but
// never on a guess in work that is under way, and it stops nothing.
func TestUnsurePictureIsLookedAt(t *testing.T) {
	for name, c := range map[string]struct {
		verb  string
		sure  float64
		busy  bool
		there bool // it goes where the last answer asked for it
		asks  bool
	}{
		"多半是那条":         {decide.Say, 0.45, false, true, false},
		"多半是那条，可那条在跑":   {decide.Say, 0.65, true, false, false},
		"那条在跑，很准":       {decide.Say, 0.75, true, true, false},
		"不知道是哪条":        {decide.Which, 0.9, false, false, false},
		"像是叫停，没把握就先问一声": {decide.Stop, 0.8, true, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			chat(t, h, "核对账单", map[string]string{"harness": "cc"}) // so that there are two it may be about
			mac.rest(1)
			a := chat(t, h, "页面排版乱了", map[string]string{"harness": "cc"}).ThreadID
			if cmd := mac.dispatched(2); !c.busy {
				mac.answers(cmd, "把乱掉的那一屏截图发我")
			}
			h.assets = NewAssetStore(h.store, t.TempDir(), 0)
			if _, err := h.store.CreateAsset(t.Context(), domain.Asset{ID: "ast_1", Name: "a.png", ContentType: "image/png", SizeBytes: 3, SHA256: "x", StoragePath: "x"}); err != nil {
				t.Fatal(err)
			}
			d.says(c.verb, "页面排版乱了", c.sure)
			w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]any{"prompt": "就这个", "asset_ids": []string{"ast_1"}}, viaDomain)
			var res SendResult
			if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if (res.Asking != nil) != c.asks || (res.ThreadID == a) != c.there || !running(t, h, a) && c.busy {
				t.Fatalf("%s", w.Body)
			}
			if _, _, said := d.shown(); said != "就这个 (with 1 attached files)" {
				t.Fatalf("%q", said)
			}
		})
	}
}

// A message that is nothing but a picture has no words. Those Alex puts in for
// the executor must not be taken for the owner's.
func TestPictureWithoutAWord(t *testing.T) {
	h, mock, conn, cmds := feishuInbox(t)
	mock.picture = []byte("\x89PNG\r\n\x1a\n")
	d := sorted(t, h)
	d.says(decide.New, "", 1)
	if err := feishuDelivers(t, conn, "om_pic", "oc_dm", "p2p", "ou_owner", "image", `{"image_key":"img_a"}`); err != nil {
		t.Fatal(err)
	}
	if cmd := nextDispatch(t, cmds); !strings.Contains(cmd.UserPrompt, "请查看随消息提交的附件") {
		t.Fatalf("%q", cmd.UserPrompt)
	}
	if len(d.questions()) == 0 {
		t.Fatal("the single image bypassed the classifier")
	}
	if _, _, said := d.shown(); said != "(with 1 attached files)" {
		t.Fatalf("%q", said)
	}
}

// Words given back to a conversation whose turn is over at once go out at once:
// no device will tell of that end.
func TestMoveOutOfATurnThatHadNotBegun(t *testing.T) {
	h, mac := ownerDesk(t)
	oneAtATime(t, h)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"}).ThreadID
	mac.dispatched(1)
	mac.rest(1)
	chat(t, h, "跑全量备份", map[string]string{"harness": "cc"})
	mac.dispatched(2)
	d.says(decide.Say, "整理值班手册", 0.95)
	if res := atHome(t, h, "起草发布说明", nil); res.ThreadID != a || !res.Queued {
		t.Fatalf("%+v", res)
	}
	chat(t, h, "再加一节交接", map[string]string{"thread_id": string(a)})
	if waits, err := h.store.Followups(t.Context(), a); err != nil || len(waits) != 1 {
		t.Fatalf("%v %+v", err, waits)
	}
	if code, _, body := move(t, h, routeOf(t, h, a, "起草发布说明"), ""); code != 200 {
		t.Fatal(body)
	}
	live, err := h.store.LiveTurns(t.Context(), a)
	if waits, e := h.store.Followups(t.Context(), a); err != nil || e != nil || len(waits) != 0 || len(live) != 1 {
		t.Fatalf("%v %v: still held %+v, turns %+v", err, e, waits, live)
	}
}

// Nothing is said to a conversation, and nothing goes out of it, while a
// sentence is on its way in.
func TestMoveWaitsForWhatIsBeingSaid(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"}).ThreadID
	mac.dispatched(1)
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.95)
	atHome(t, h, "起草发布说明", nil)
	turn := mac.dispatched(2)
	mac.works(turn, "cli-x")
	id := routeOf(t, h, a, "起草发布说明")
	_, release := hold(t.Context(), h, a)
	moved := make(chan int)
	go func() { code, _, _ := move(t, h, id, ""); moved <- code }()
	time.Sleep(300 * time.Millisecond)
	stops := mac.count(protocol.MethodInterruptTurn)
	release()
	if stops != 0 {
		t.Error("stopped while something was being said to it")
	}
	mac.stopped(1)
	mac.killed(turn)
	if code := <-moved; code != 200 {
		t.Fatal(code)
	}
}

// A single screenshot can answer a request in the previous conversation.
// Its placeholder is for the executor only. Without a routing decision,
// don't guess that a new upload belongs to an old native transcript.
func TestFeishuSinglePictureGoesWhereTheClassifierSays(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{true: "requested", false: "no classifier"}[enabled], func(t *testing.T) {
			h, mac, _, conn := album(t, 0)
			conn.says(t, "om_help_page", "页面排版乱了")
			first := mac.dispatched(1)
			mac.works(first, "native-page")
			mac.answers(first, "请把乱掉的那一屏截图发我")
			settled(t, h, first.ThreadID)
			var d *decider
			if enabled {
				d = sorted(t, h)
				d.says(decide.Say, "页面排版乱了", 0.96)
			}
			conn.shows(t, "om_page_image")
			next := mac.dispatched(2)
			if (next.ThreadID == first.ThreadID) != enabled || len(next.Attachments) != 1 || next.Attachments[0].Earlier || !strings.Contains(next.UserPrompt, "请查看随消息提交的附件") {
				t.Fatalf("routed to %s (earlier %s), files %+v, prompt %q", next.ThreadID, first.ThreadID, next.Attachments, next.UserPrompt)
			}
			if enabled {
				if len(d.questions()) == 0 {
					t.Fatal("no classification")
				}
				if _, _, said := d.shown(); said != "(with 1 attached files)" {
					t.Fatalf("classifier got %q", said)
				}
			} else if next.ResumeRef != "" || strings.Contains(next.LedgerBlock, "请把乱掉的那一屏截图发我") {
				t.Fatal("reused the old conversation without a routing decision")
			}
			mac.done(next)
		})
	}
}

// An uncaptioned batch stays separate even with a classifier that would
// otherwise send every attachment to the previous conversation.
func TestFeishuWordlessBatchDoesNotResumeAnEarlierAlbum(t *testing.T) {
	h, mac, _, conn := album(t, 300*time.Millisecond)
	old := previousAlbum(t, h, mac, conn)
	d := sorted(t, h)
	d.says(decide.Say, "旧材料", 1)
	conn.shows(t, "om_left")
	conn.shows(t, "om_right")
	next := mac.dispatched(2)
	if next.ThreadID == old.ThreadID || next.ResumeRef != "" || len(next.Attachments) != 2 || strings.Contains(next.LedgerBlock, "旧批次核对结果") {
		t.Fatalf("wrong batch: thread %s, resume %s, files %+v", next.ThreadID, next.ResumeRef, next.Attachments)
	}
	for _, file := range next.Attachments {
		if file.Earlier || file.ID == old.Attachments[0].ID || file.ID == old.Attachments[1].ID {
			t.Fatalf("old material returned: %+v", file)
		}
	}
	mac.done(next)
	mac.noMore(2)
}
