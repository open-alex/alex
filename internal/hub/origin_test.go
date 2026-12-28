package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

func originIn(t *testing.T, h *Hub, id domain.ThreadID) store.Origin {
	t.Helper()
	got, err := h.store.Origins(t.Context(), []domain.ThreadID{id})
	if err != nil {
		t.Fatal(err)
	}
	return got[id]
}

// inTheList is one conversation as the list on the page shows it.
func inTheList(t *testing.T, h *Hub, id domain.ThreadID) (raw string) {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/threads?groups=too", nil, viaDomain)
	var v struct{ Threads []json.RawMessage }
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	for _, th := range v.Threads {
		if strings.Contains(string(th), `"ID":"`+string(id)+`"`) {
			return string(th)
		}
	}
	t.Fatalf("%s is not listed", id)
	return ""
}

func TestAConversationKnowsWhoBeganIt(t *testing.T) {
	h, cmds := ownerSite(t)
	for name, via := range map[string]func(*http.Request){"owner": viaDomain, "other": noOwner} {
		// Where it came from is not for a program to say.
		w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "整理值班手册", "came_from": "thr_x", "begun_by": "alex", "begun": map[string]string{"by": "alex", "from": "thr_x"}}, via)
		var res SendResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		finishReply(t, h, nextDispatch(t, cmds))
		if got := originIn(t, h, res.ThreadID); got != (store.Origin{By: name}) {
			t.Fatalf("%s: %+v", name, got)
		}
		if row := inTheList(t, h, res.ThreadID); !strings.Contains(row, `"begun_by":"`+name+`"`) || strings.Contains(row, "came_from") {
			t.Fatal(row)
		}
	}
}

func TestAScheduledConversationIsNobodysChild(t *testing.T) {
	r := started(t)
	w := r.web("POST", "/api/v1/triggers", map[string]any{"name": "晨报", "kind": "interval", "schedule_expr": "1h", "prompt": "写一份晨报", "target_node": "TestNode", "enabled": true})
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r.forward(time.Hour)
	if n := r.h.TickTriggers(t.Context()); n != 1 {
		t.Fatalf("%d tasks started", n)
	}
	list, err := r.h.store.ListSessionsByStatus(t.Context(), domain.SessionRunning)
	if err != nil || len(list) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	if got := originIn(t, r.h, list[0].ThreadID); got != store.BySchedule {
		t.Fatalf("%+v", got)
	}
}

// The owner takes a sentence out of a conversation because it does not belong
// there.
func TestAMovedSentenceDoesNotComeFromWhereItWasWrong(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	a := chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	mac.rest(1)
	d.says(decide.Say, "整理值班手册", 0.9)
	sayOnWeb(viaLocal)(t, h, "", "另起一份发布清单")
	mac.dispatched(2)
	code, res, body := move(t, h, routeOf(t, h, a.ThreadID, "另起一份发布清单"), "")
	if code != 200 || res.ThreadID == a.ThreadID {
		t.Fatalf("%d %s", code, body)
	}
	if got := originIn(t, h, res.ThreadID); got != store.ByOwner {
		t.Fatalf("%+v", got)
	}
}

func TestAGroupDoesNotLearnWhereAConversationCameFrom(t *testing.T) {
	h, cmds := ownerSite(t)
	from := speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接手体检报告"}, viaDomain).ThreadID
	finishReply(t, h, nextDispatch(t, cmds))
	ag, per, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		trust string
		named bool
	}{{"owner", true}, {"ext:oc_group", false}} {
		chat, err := h.store.UpsertChat(t.Context(), domain.Chat{Channel: "web", ExternalChatID: c.trust, AgentID: ag.ID, PersonaID: per.ID})
		if err != nil {
			t.Fatal(err)
		}
		if err = h.store.SetChatTrustDomain(t.Context(), chat.ID, c.trust, nil); err != nil {
			t.Fatal(err)
		}
		th, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: "值班安排"}, store.Origin{By: "owner", From: from})
		if err != nil {
			t.Fatal(err)
		}
		one := webCall(t, h, "GET", "/api/v1/threads/"+string(th.ID), nil, viaDomain).Body.String()
		for where, got := range map[string]string{"list": inTheList(t, h, th.ID), "page": one} {
			if strings.Contains(got, `"came_from":{"id":"`+string(from)+`","title":"接手体检报告"}`) != c.named || strings.Contains(got, "体检") != c.named {
				t.Fatalf("%s of %s: %s", where, c.trust, got)
			}
		}
	}
}

// A hidden parent must not reappear under the inherited topic on either
// surface. Check only this child's row: the owner may see other conversations.
func checkParallelOrigin(t *testing.T, h *Hub, child, root domain.ThreadID, visible, archived bool) {
	t.Helper()
	check := func(where string, raw []byte) {
		t.Helper()
		var v struct {
			From  *openedFrom  `json:"came_from"`
			Topic *store.Topic `json:"topic"`
			Flows []workFlow   `json:"flows"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		if visible {
			if v.From == nil || v.From.ID != root || v.From.Title == "" || v.Topic == nil || v.Topic.ID != root {
				t.Fatalf("%s lost an authorized origin or topic: %+v", where, v)
			}
			if where == "detail" && (len(v.Flows) != 1 || v.Flows[0].Root != root) {
				t.Fatalf("missing verified parent flow on %s", child)
			}
		} else if v.From != nil || v.Topic != nil && v.Topic.ID == root || len(v.Flows) > 0 {
			t.Fatalf("%s revealed the hidden parent: %+v", where, v)
		}
	}
	detail := webCall(t, h, "GET", "/api/v1/threads/"+string(child), nil, viaDomain)
	if detail.Code != http.StatusOK {
		t.Fatalf("child detail: %d", detail.Code)
	}
	check("detail", detail.Body.Bytes())
	path := "/api/v1/threads?groups=too&limit=200"
	if archived {
		path += "&archived=1"
	}
	res := webCall(t, h, "GET", path, nil, viaDomain)
	var list struct{ Threads []json.RawMessage }
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &list) != nil {
		t.Fatalf("child list: %d", res.Code)
	}
	for _, raw := range list.Threads {
		var row domain.Thread
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		if row.ID == child {
			check("list", raw)
			return
		}
	}
	t.Fatalf("child %s not present in the expected list", child)
}

func TestParallelOriginAfterOwnerRebind(t *testing.T) {
	h, mac := ownerDesk(t)
	root := tellFeishu(t, h, "om_parent", "比较两份采购清单，核对交付时间和费用。").ThreadID
	first := mac.dispatched(1)
	mac.works(first, "origin")
	asks(t, h, first, independentChecks())
	mac.answers(first, "分两项核对。")
	a, b := mac.dispatched(2), mac.dispatched(3)
	mac.works(a, "branch-a")
	mac.works(b, "branch-b")
	mac.answers(a, "周三到货。")
	mac.answers(b, "含税 123 元。")
	summary := mac.dispatched(4)
	mac.works(summary, "summary")
	mac.answers(summary, "可在预算内采购。")
	waitForCondition(t, 5*time.Second, func() bool {
		advanceParallel(t.Context(), h)
		flows := getFlows(t, h, root)
		return len(flows) == 1 && flows[0].State == "done"
	}, "a completed flow from the original owner")
	checkParallelOrigin(t, h, a.ThreadID, root, true, false)
	bindTo(t, h, "ou_replacement")
	checkParallelOrigin(t, h, a.ThreadID, root, false, false)
	checkParallelOrigin(t, h, b.ThreadID, root, false, false)
}
