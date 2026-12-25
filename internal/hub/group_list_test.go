package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// What colleagues ask is no conversation of his. However much it is, the next
// sentence on his page finds what he talked about, and so does he in the list.
func TestGroupsDoNotCrowdOutHisOwnConversations(t *testing.T) {
	g := newGroupTown(t, repeats)
	ag, per, err := g.h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	chat, err := g.h.store.UpsertChat(t.Context(), domain.Chat{Channel: "web", ExternalChatID: "main", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	his, err := g.h.store.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: "网关迁到新机器", Status: "completed"}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = g.h.store.CreateSession(t.Context(), domain.Session{ThreadID: his.ID, NodeID: g.mac.id, Harness: domain.HarnessCC, Status: domain.SessionCompleted}); err != nil {
		t.Fatal(err)
	}
	g.isPut(putIn, "oc_0", "ou_colleague")
	for i := range 24 {
		g.under(g.ask(saying{text: fmt.Sprint("怎么发布 ", i), chat: fmt.Sprint("oc_", i%4)}))
	}

	places, err := reachable(t.Context(), g.h, &SendRequest{Channel: "web"}, 20)
	if err != nil || len(places) != 1 || places[0].ID != his.ID {
		t.Fatalf("a sentence of his reaches %+v %v", places, err)
	}
	type row struct {
		ID    domain.ThreadID
		Group *whichGroup
	}
	list := func(query string) (v struct {
		Threads []row
		Total   int
	}) {
		t.Helper()
		w := webCall(t, g.h, "GET", "/api/v1/threads?limit=20"+query, nil, nil)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return v
	}
	if v := list(""); v.Total != 1 || len(v.Threads) != 1 || v.Threads[0].ID != his.ID || v.Threads[0].Group != nil {
		t.Fatalf("his list has %+v", v)
	}
	if v := list("&groups=too"); v.Total != 25 {
		t.Fatalf("both together are %d", v.Total)
	}
	v := list("&groups=only")
	if v.Total != 24 || len(v.Threads) != 20 {
		t.Fatalf("of the groups there are %d of %d", len(v.Threads), v.Total)
	}
	for _, th := range v.Threads {
		if th.Group == nil || th.Group.By != "发布答疑" {
			t.Fatalf("listed as %+v", th.Group)
		}
	}
	if v = list("&groups=only&q=" + "20"); len(v.Threads) != 1 || v.Threads[0].Group.Name != "发布值班" {
		t.Fatalf("it does not say which group: %+v", v)
	}
	addTestCollaborator(t, g.h)
	if w := webCall(t, g.h, "GET", "/api/v1/threads?groups=only", nil, asPrincipal("watcher", "watch-token")); strings.Contains(w.Body.String(), "发布值班") || strings.Contains(w.Body.String(), "发布答疑") {
		t.Fatalf("somebody else reads where his bots are: %s", w.Body)
	}
	g.quiet()
}
