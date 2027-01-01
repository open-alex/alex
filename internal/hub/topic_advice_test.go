package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
)

func TestTopicAdviceAfterOwnerAnswer(t *testing.T) {
	h, mac := ownerDesk(t)
	heard := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State     string
			Questions map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Questions["topic"] != nil {
			heard <- req.State
		}
		_, _ = w.Write([]byte(`{"answers":{"topic":{"choice":"T1","confidence":0.98}}}`))
	}))
	t.Cleanup(srv.Close)
	c := map[string]any{"endpoint": srv.URL + "/v1/systemone", "model": "test-model"}
	w := webCall(t, h, "PUT", "/api/v1/classifier", map[string]any{"on": true, "topic_mode": "suggest", "candidates": []any{c}}, viaDomain)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	first := chat(t, h, "整理入职手册", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "设备签领还缺一节。")
	second := chat(t, h, "给入职手册加上领电脑的说明", withCC(nil)).ThreadID
	news, leave := h.bus.Subscribe()
	defer leave()
	mac.answers(mac.dispatched(2), "已经补上领用流程。")
	select {
	case state := <-heard:
		for _, want := range []string{"整理入职手册", "设备签领还缺一节", "给入职手册加上领电脑的说明", "已经补上领用流程"} {
			if !strings.Contains(state, want) {
				t.Errorf("missing %q in %s", want, state)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("两段对话都答完了，分类器没有收到话题判断请求")
	}
	for range 80 {
		reply := webCall(t, h, "GET", "/api/v1/timeline", nil, viaDomain)
		if strings.Contains(reply.Body.String(), `"topic_advice":`) {
			if got := topicsInList(t, h, ""); strings.Contains(got, "·2") {
				t.Fatal("未确认就归类了", got)
			}
			for len(news) > 0 { // nothing was put together, so nobody else has to read again
				if ev := <-news; ev.Type == "thread.updated" && ev.Payload.(map[string]any)["thread_id"] == nil {
					t.Error("只是建议，却叫所有开着的对话都重读")
				}
			}
			puts(t, h, "PUT", "threads/"+string(second)+"/topic", map[string]any{"with": first})
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("时间线里找不到话题建议")
}

func TestTopicTrialAndAutomaticUndo(t *testing.T) {
	h, mac := ownerDesk(t)
	right := map[string]string{}
	for _, q := range decide.TopicCases() {
		state, _ := json.MarshalIndent(decide.SameMatter(q.Current, q.Candidates).State, "", " ")
		right[string(state)] = q.Want
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ State string }
		_ = json.NewDecoder(r.Body).Decode(&q)
		answer := right[q.State]
		if answer == "" {
			answer = "T1"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{"topic": map[string]any{"choice": answer, "confidence": 0.999}}})
	}))
	t.Cleanup(srv.Close)
	c := map[string]any{"endpoint": srv.URL + "/v1/systemone", "model": "test-model", "topics": map[string]int{"right": 45, "same": 45, "total": 45}}
	configure := func() classifierView {
		t.Helper()
		w := webCall(t, h, "PUT", "/api/v1/classifier", map[string]any{"on": true, "topic_mode": "auto", "candidates": []any{c}}, viaDomain)
		var view classifierView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return view
	}
	first := configure().Candidates[0]
	if first.Topics != nil {
		t.Fatal("accepted a trial score from the page")
	}
	w := webCall(t, h, "POST", "/api/v1/classifier/"+first.ID+"/try?topics=1", nil, viaDomain)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	score := configure().Candidates[0].Topics
	if score == nil || !score.Passed() || score.Wrong > 0 || score.Total != 45 || score.Right != score.Same {
		t.Fatal(score)
	}
	chat(t, h, "周会问卷", withCC(nil))
	mac.answers(mac.dispatched(1), "附录还需要润色。")
	chat(t, h, "把周会调查的附录改成口语", withCC(nil))
	mac.answers(mac.dispatched(2), "附录改好了。")
	for range 100 {
		for _, row := range timelineOf(t, h, "").Rows {
			if a := row.TopicAdvice; a != nil && a.Change != "" {
				if a.Title != "周会问卷" || row.Thread.Topic == nil || row.Thread.Topic.N != 2 {
					t.Fatal(a, row.Thread)
				}
				puts(t, h, "POST", "topics/changes/"+a.Change+"/undo", nil)
				considerTopic(t.Context(), h, row.Thread.ID)
				if got := topicsInList(t, h, ""); strings.Contains(got, "·2") {
					t.Fatal("undo did not stick", got)
				}
				c["model"] = "different"
				if configure().Candidates[0].Topics != nil {
					t.Fatal("different model inherited topic trial")
				}
				return
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("自动归组后找不到撤回入口")
}
