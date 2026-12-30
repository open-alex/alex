package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

type partAnswer struct {
	choice string
	sure   float64
}

func splitClassifier(t *testing.T, h *Hub, choices map[string]partAnswer) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			State     string
			Questions map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		var state struct {
			Text string `json:"new_message"`
		}
		_ = json.Unmarshal([]byte(q.State), &state)
		answers := map[string]any{}
		for k := range q.Questions {
			a := partAnswer{"unsaid", 1}
			switch k {
			case "act":
				a = partAnswer{decide.New, 0.999}
				if v, ok := choices[state.Text]; ok {
					a = v
				}
			case "split":
				a = partAnswer{"B1", 0.999}
			case "where", "order":
				a = partAnswer{"none", 1}
				if v := choices[state.Text]; k == "order" && strings.HasPrefix(v.choice, decide.Stop) {
					a.choice = decide.Stop // as a model that tells the part to stop does
				}
			}
			answers[k] = map[string]any{"choice": a.choice, "confidence": a.sure}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	t.Cleanup(srv.Close)
	setClassifier(t, h, true, nil, map[string]any{"model": "test-model", "endpoint": srv.URL + "/v1/systemone"})
}

func TestSplitAfterPreview(t *testing.T) {
	h, mac := ownerDesk(t)
	splitClassifier(t, h, nil)
	const a, b = "整理骑行清单，", "另查一下展览的开放时间"
	words := a + b
	say := func() SendResult {
		return speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": words, "harness": "cc", "external_msg_id": "split-one"}, viaDomain)
	}
	asked := say()
	if asked.Asking == nil || asked.Asking.Said != words || len(mac.begun()) != 0 {
		t.Fatalf("确认前已开工，或没有保留原句: %+v", asked)
	}
	id := asked.Asking.ID
	choice := labelled(t, asked.Asking, "分开做")
	if code, _ := pick(t, h, id, choice, noOwner); code == 200 {
		t.Fatal("别人也能拆句")
	}
	if code, body := pick(t, h, id, choice, viaDomain); code != 200 {
		t.Fatal(code, body)
	}
	first, second := mac.dispatched(1), mac.dispatched(2)
	if first.ThreadID == second.ThreadID {
		t.Fatal("两段都进了一处")
	}
	if first.PermissionMode != domain.PermBypass || second.PermissionMode != domain.PermBypass {
		t.Fatalf("new conversations lost the owner's default: %s, %s", first.PermissionMode, second.PermissionMode)
	}
	for _, p := range []string{first.UserPrompt, second.UserPrompt} {
		if !strings.Contains(p, words) {
			t.Fatal("派发时丢失原话", p)
		}
	}
	if !strings.Contains(first.UserPrompt, "本段原话：\n"+a+"\n") || !strings.Contains(second.UserPrompt, "本段原话：\n"+b+"\n") {
		t.Fatal("分段错误")
	}
	if code, _ := pick(t, h, id, choice, viaDomain); code == 200 {
		t.Fatal("重复派发")
	}
	if res := say(); res.Asking != nil || len(mac.begun()) != 2 {
		t.Fatal("重试重复派发", res)
	}
}

func TestSplitKeepsOriginalWhenUncertain(t *testing.T) {
	for _, tc := range []struct {
		name    string
		choices map[string]partAnswer
	}{
		{"second destination uncertain", map[string]partAnswer{"另查展期": {decide.New, .3}}},
		{"no classifier", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			if tc.choices != nil {
				splitClassifier(t, h, tc.choices)
			}
			words := "查地铁时刻，另查展期"
			res := atHome(t, h, words, withCC(nil))
			if res.Asking != nil || !strings.Contains(mac.dispatched(1).UserPrompt, words) || len(mac.begun()) != 1 {
				t.Fatal("没有把整句送到同一处", res)
			}
		})
	}
}

func TestSplitLeavesExplicitChoicesAndFilesAlone(t *testing.T) {
	c := Classifier{On: true, Candidates: []ClassifierCandidate{{Reach: "here"}}}
	for _, req := range []SendRequest{
		{AssetIDs: []string{"file"}}, {Quote: "quoted"}, {feishuRoute: &OutboxPayload{ChatType: "group"}},
		{PermissionMode: domain.PermBypass}, {PermissionMode: "full_access"}, {MissionID: "goal"}, {modelPrompt: "转发材料"},
	} {
		req.ownerBinding, req.Channel, req.Prompt = webOwner, "web", "问展览还有几天，另查天气"
		if cuts := askSplit(req, c, decide.Just{}, &decide.Question{}); len(cuts) != 0 {
			t.Fatal("不应拆", req)
		}
	}
}

func TestSplitResumesAfterFirstPart(t *testing.T) {
	h, mac := ownerDesk(t)
	splitClassifier(t, h, nil)
	words := "查下周的机票，另整理场地清单"
	res := atHome(t, h, words, withCC(nil))
	if res.Asking == nil {
		t.Fatal(res)
	}
	ctx := t.Context()
	log, w, err := waitingFor(ctx, h, res.Asking.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The first part reached its destination, and the parent record has
	// not caught up yet, as after a lost connection or a restart.
	one := partID(log.ID, 0)
	first := chat(t, h, w.Question.Parts[0].Text, withCC(map[string]string{"external_msg_id": one}))
	mac.answers(mac.dispatched(1), "机票价格对比好了")
	if err = h.store.SaveRoute(ctx, store.Route{ID: one, At: log.At, Message: one, By: byOwner, Choice: decide.New, ThreadID: first.ThreadID}); err != nil {
		t.Fatal(err)
	}
	w.Request.NodeName = "unavailable"
	save := func() {
		t.Helper()
		raw, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		log.Waiting = string(raw)
		if err := h.store.SaveRoute(ctx, log); err != nil {
			t.Fatal(err)
		}
	}
	save()
	if code, body := pick(t, h, log.ID, decide.Split, viaDomain); code == 200 {
		t.Fatal("第二段应该未送达", body)
	}
	log, w, err = waitingFor(ctx, h, log.ID)
	if err != nil || !w.Question.Parts[0].Sent || w.Question.Parts[1].Sent || len(w.Question.Options) != 1 || w.Question.Said != words {
		t.Fatal("未送达的半句或原话丢失", err, w.Question)
	}
	if waiting := waitingOnPage(t, h, viaDomain); len(waiting) != 1 || waiting[0].Passed {
		t.Fatal("只送达第一段，第二段仍在等重试，不能把确认藏到早先的问题里", waiting)
	}
	if code, _ := pickSplitPart(t, h, log.ID, 0, 1, decide.New, viaDomain); code == 200 {
		t.Fatal("已发出的第一段不能再改")
	}
	if code, _ := pick(t, h, log.ID, decide.New, viaDomain); code == 200 {
		t.Fatal("已经发了一段，不能再派发整句")
	}
	w.Request.NodeName = ""
	save()
	if code, body := pick(t, h, log.ID, decide.Split, viaDomain); code != 200 {
		t.Fatal(code, body)
	}
	if sent := mac.dispatched(2); sent.ThreadID == first.ThreadID || !strings.Contains(sent.UserPrompt, "本段原话：\n另整理场地清单\n") || len(mac.begun()) != 2 {
		t.Fatal("重试没有只发第二段", sent.UserPrompt)
	}
	if len(waitingOnPage(t, h, viaDomain)) != 0 {
		t.Fatal("成功后还在等")
	}
}

func TestSplitStopsOnlyThatWork(t *testing.T) {
	h, mac := ownerDesk(t)
	first := chat(t, h, "核对手册", withCC(nil))
	mac.dispatched(1)
	splitClassifier(t, h, map[string]partAnswer{"停一下手册，": {decide.Stop + "_T1", 0.999}})
	c := readClassifier(t.Context(), h)
	c.Candidates[0].Trial = &ClassifierTrial{Of: 20, Right: 20}
	if err := writeClassifier(t.Context(), h, c); err != nil {
		t.Fatal(err)
	}
	res := atHome(t, h, "停一下手册，另查展期", withCC(nil))
	if res.Asking == nil || !strings.Contains(res.Asking.Parts[0].Label, "停掉") {
		t.Fatal("没有在动手前说清要停哪一项", res)
	}
	for _, change := range []struct {
		part int
		to   string
	}{{1, decide.New}, {2, decide.Say + "_" + string(first.ThreadID)}} {
		if code, _ := pickSplitPart(t, h, res.Asking.ID, 0, change.part, change.to, viaDomain); code == 200 {
			t.Fatal("停止段被篡改，或把另一段送去了要停止的对话")
		}
	}
	if code, body := pick(t, h, res.Asking.ID, decide.Split, viaDomain); code != 200 {
		t.Fatal(code, body)
	}
	if stop := mac.stopped(1); stop.SessionID != first.SessionID {
		t.Fatalf("停的是另一件: %+v", stop)
	}
	if sent := mac.dispatched(2); sent.ThreadID == first.ThreadID || !strings.Contains(sent.UserPrompt, "本段原话：\n另查展期\n") {
		t.Fatal(sent)
	}
}

func TestSplitSameDestinationIsOneRequest(t *testing.T) {
	h, mac := ownerDesk(t)
	first := chat(t, h, "整理报告", withCC(nil))
	mac.answers(mac.dispatched(1), "已起草")
	a, b := "先复核报告数字，", "再按复核结果更新图表"
	here := partAnswer{decide.Say + "_T1", .999}
	splitClassifier(t, h, map[string]partAnswer{a + b: here, a: here, b: here})
	res := atHome(t, h, a+b, withCC(nil))
	if res.Asking != nil || res.ThreadID != first.ThreadID || !strings.Contains(mac.dispatched(2).UserPrompt, a+b) {
		t.Fatal("同一个目标被拆开", res)
	}
}

func TestSplitMovePreservesCommonConditions(t *testing.T) {
	h, mac := ownerDesk(t)
	hostedAt(t, h, mac.id)
	splitClassifier(t, h, nil)
	res := atHome(t, h, "整理骑行清单，另写场地说明。都用英文", withCC(nil))
	if res.Asking == nil {
		t.Fatal(res)
	}
	id := res.Asking.ID
	if code, body := pick(t, h, id, decide.Split, viaDomain); code != 200 {
		t.Fatal(code, body)
	}
	for i, answer := range []string{"已整理。", "已写好。"} {
		cmd := mac.dispatched(i + 1)
		if cmd.CWD != hostedRepo || cmd.PermissionMode != domain.PermBypass {
			t.Fatalf("split part %d: %s at %s", i+1, cmd.PermissionMode, cmd.CWD)
		}
		mac.answers(cmd, answer)
	}
	w := webCall(t, h, "POST", "/api/v1/routes/"+partID(id, 0)+"/move", map[string]any{"thread_id": ""}, viaDomain)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	moved := mac.dispatched(3)
	if moved.CWD != hostedRepo || moved.PermissionMode != domain.PermBypass {
		t.Fatalf("moved part: %s at %s", moved.PermissionMode, moved.CWD)
	}
	if prompt := moved.UserPrompt; !strings.Contains(prompt, "本段原话：\n整理骑行清单，\n") || !strings.Contains(prompt, "都用英文") {
		t.Fatal("更换去向后丢失分工或共同条件", prompt)
	}
}
