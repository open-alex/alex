package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// detailOf is a conversation as its page has it, without the words in it: see refersTo in
// web/src/api/useEvents.ts.
func detailOf(t *testing.T, h *Hub, id domain.ThreadID) string {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads/"+string(id)+"?steps=brief", nil, viaDomain)
	var v map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatal(w.Code, w.Body)
	}
	delete(v, "messages")
	delete(v, "tool_runs")
	raw, _ := json.Marshal(v)
	return string(raw)
}

// A page that shows one conversation reads it again for an event that names it, or names one it
// refers to, or names none. So whatever changes in a conversation, one of these has to come.
func reachesEveryPage(t *testing.T, h *Hub, what string, act func() []domain.ThreadID) {
	t.Helper()
	var open []domain.ThreadID
	before := map[domain.ThreadID]string{}
	for _, th := range everyThread(t, h) {
		open = append(open, th.ID)
		before[th.ID] = detailOf(t, h, th.ID)
	}
	news, leave := h.bus.Subscribe()
	must := act()
	time.Sleep(50 * time.Millisecond)
	leave()
	var named []string
	for ev := range news {
		raw, _ := json.Marshal(ev.Payload)
		var about struct {
			Thread string `json:"thread_id"`
		}
		_ = json.Unmarshal(raw, &about)
		switch ev.Type {
		case "thread.updated", "thread.filed", "topic.updated", "approval.resolved":
			named = append(named, about.Thread)
		}
	}
	changed := map[domain.ThreadID]bool{}
	for _, id := range open {
		if detailOf(t, h, id) == before[id] {
			continue
		}
		changed[id] = true
		heard := false
		for _, name := range named {
			heard = heard || name == "" || strings.Contains(before[id], name)
		}
		if !heard {
			t.Errorf("%s：%s 变了，消息里只说了 %q，开着它的页面不会重读", what, id, named)
		}
	}
	for _, id := range must {
		if !changed[id] {
			t.Errorf("%s：%s 本该跟着变，这一项没有验到东西", what, id)
		}
	}
}

func TestNewsReachesEveryConversationItChanges(t *testing.T) {
	h, mac := ownerDesk(t)
	kite, err := h.store.SaveProject(t.Context(), store.Project{Name: "Kite"})
	if err != nil {
		t.Fatal(err)
	}
	a := chat(t, h, "整理手册", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "手册整理好了。")
	other := chat(t, h, "写周报", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(2), "写好了。")
	var b, c domain.ThreadID
	reachesEveryPage(t, h, "第一次从一条里开出另一条", func() []domain.ThreadID {
		b = opened(t, h, mac, 3, "核对联系人", a)
		return []domain.ThreadID{a}
	})
	reachesEveryPage(t, h, "从开出来的那条里再开一条", func() []domain.ThreadID {
		c = opened(t, h, mac, 4, "补上电话", b)
		return []domain.ThreadID{a, b}
	})
	reachesEveryPage(t, h, "整件归到一个项目", func() []domain.ThreadID {
		w := webCall(t, h, "PUT", "/api/v1/threads/"+string(c)+"/project", map[string]any{"project": kite}, viaDomain)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		return []domain.ThreadID{a, b, c}
	})
	var back struct{ Was []store.WasFiled }
	reachesEveryPage(t, h, "整件改成不归项目", func() []domain.ThreadID {
		w := webCall(t, h, "PUT", "/api/v1/threads/"+string(b)+"/project", map[string]any{"project": ""}, viaDomain)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &back) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return []domain.ThreadID{a, b, c}
	})
	reachesEveryPage(t, h, "撤回归项目", func() []domain.ThreadID {
		if w := webCall(t, h, "PUT", "/api/v1/threads/"+string(b)+"/project", map[string]any{"back": back.Was}, viaDomain); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		return []domain.ThreadID{a, b, c}
	})
	var change string
	reachesEveryPage(t, h, "拿出来单成一件", func() []domain.ThreadID {
		change = puts(t, h, "DELETE", "threads/"+string(b)+"/topic", nil).Change
		return []domain.ThreadID{a, b, c}
	})
	reachesEveryPage(t, h, "撤回拿出来", func() []domain.ThreadID {
		puts(t, h, "POST", "topics/changes/"+change+"/undo", nil)
		return []domain.ThreadID{a, b, c}
	})
	reachesEveryPage(t, h, "整件并到另一件", func() []domain.ThreadID {
		puts(t, h, "POST", "topics/"+string(a)+"/merge", map[string]any{"into": other})
		return []domain.ThreadID{a, b, c, other}
	})
	reachesEveryPage(t, h, "给一件事改名", func() []domain.ThreadID {
		if w := webCall(t, h, "PATCH", "/api/v1/threads/"+string(other), map[string]any{"title": "周报和手册"}, viaDomain); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		return []domain.ThreadID{a, b, c, other}
	})
}

// 从一条对话往另一条里加话，那一条也多了一句。开着它的页面要知道，哪怕两条没有别的关系。
func TestNewsReachesTheConversationThatIsGivenWords(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	idle := chat(t, h, "给邻居写封信", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(1), "写好了。")
	a := chat(t, h, "整理手册", withCC(nil)).ThreadID
	mac.answers(mac.dispatched(2), "手册整理好了。")
	d.says(decide.Say, "整理手册", 0.95)
	sayOnWeb(viaLocal)(t, h, "", "门牌号先不写")
	wrong := mac.dispatched(3)
	mac.answers(wrong, "记下了。")
	reachesEveryPage(t, h, "把一句改到另一条", func() []domain.ThreadID {
		if code, _, body := move(t, h, routeOf(t, h, a, "门牌号先不写"), idle); code != 200 {
			t.Fatal(code, body)
		}
		return []domain.ThreadID{idle}
	})
	mac.answers(mac.dispatched(4), "门牌号没有写。")
	reachesEveryPage(t, h, "助手把话带到另一条", func() []domain.ThreadID {
		if _, why := calls(t, h, wrong, "alex_session_send", map[string]any{"thread_id": idle, "message": "手册里的地址改了"}); why != "" {
			t.Fatal(why)
		}
		return []domain.ThreadID{idle}
	})
}

// 批准的结果要说是哪条对话的，开着别的对话的页面就不用跟着重读。
func TestAnApprovalSaysWhichConversationItIsIn(t *testing.T) {
	r := newApprovalRig(t)
	d := r.connect(r.sess.ID)
	news, leave := r.h.bus.Subscribe()
	r.click(r.ask("apr_one"), true)
	r.now = r.now.Add(time.Minute)
	d.decisions()
	r.ask("apr_late")
	r.now = r.now.Add(48 * time.Hour)
	r.h.expireApprovals(t.Context())
	leave()
	n := 0
	for ev := range news {
		if ev.Type != "approval.resolved" && ev.Type != protocol.EventApprovalRequested {
			continue
		}
		n++
		if got := fmt.Sprint(ev.Payload.(map[string]any)["thread_id"]); got != string(r.th.ID) {
			t.Errorf("%s 说的是 %q：%v", ev.Type, got, ev.Payload)
		}
	}
	if n < 5 { // two asked; one answered, and heard; one out of time
		t.Errorf("只听到 %d 条", n)
	}
}
