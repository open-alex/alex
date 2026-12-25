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
