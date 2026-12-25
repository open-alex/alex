package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/store"
)

// What others may read is up to the owner. A model that marks something for them
// has asked, and nobody in a group finds it until he agrees.
func TestAModelAsksBeforeOthersMayRead(t *testing.T) {
	h, cmds := ownerSite(t)
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "把退款规则记下来", "cwd": t.TempDir()}, viaLocal)
	cmd := nextDispatch(t, cmds)
	defer finishReply(t, h, cmd)
	thr, err := h.store.GetThread(t.Context(), cmd.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	group, err := h.store.UpsertChat(t.Context(), domain.Chat{Channel: "feishu", ExternalChatID: "oc_team", AgentID: thr.AgentID, PersonaID: thr.PersonaID})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.SetChatTrustDomain(t.Context(), group.ID, domain.ExternalTrustDomain("oc_team"), []string{"read"}); err != nil {
		t.Fatal(err)
	}
	outside, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: group.ID, AgentID: thr.AgentID, PersonaID: thr.PersonaID}, store.ByOther)
	if err != nil {
		t.Fatal(err)
	}
	colleague, err := h.store.CreateSession(t.Context(), domain.Session{ThreadID: outside.ID, NodeID: "nod_test", Harness: domain.HarnessFake})
	if err != nil {
		t.Fatal(err)
	}
	h.groups.jobs = map[string]*groupJob{"asked": {ask: domain.GroupAsk{ID: "asked", ChatID: "oc_team", SessionID: colleague.ID}, asked: colleague.ID}}
	defer func() { h.groups.jobs = nil }()
	found := func() string {
		t.Helper()
		out := h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: colleague.ID, NodeID: colleague.NodeID, ToolName: "alex_kb_search", Arguments: json.RawMessage(`{"query":"退款 到账"}`)})
		if !out.Allowed {
			t.Fatal(out.Reason)
		}
		return string(out.Result)
	}
	note := func(id, text string) string {
		t.Helper()
		out, refused := calls(t, h, cmd, "alex_kb_write", map[string]any{"id": id, "title": "退款规则", "content": text, "visibility_rank": 0})
		if refused != "" {
			t.Fatal(refused)
		}
		return out["id"].(string)
	}
	entry := func(id string) (got sag2.Entry) {
		t.Helper()
		var list []sag2.Entry
		if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/settings/knowledge", nil, viaLocal).Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
		for _, e := range list {
			if e.ID == id {
				return e
			}
		}
		t.Fatalf("%s is not among %+v", id, list)
		return got
	}
	answer := func(e sag2.Entry, action string, want int) {
		t.Helper()
		if w := webCall(t, h, "POST", "/api/v1/settings/knowledge", map[string]string{"action": action, "id": e.ID, "revision": e.Version}, viaDomain); w.Code != want {
			t.Fatalf("%s: %d %s", action, w.Code, w.Body)
		}
	}

	id := note("", "退款三个工作日到账")
	if got := found(); strings.Contains(got, "三个工作日") {
		t.Fatalf("a model has made it public by itself: %s", got)
	}
	asked := entry(id)
	if !asked.AsksPublic || asked.Visibility != domain.VisibilityPrivate {
		t.Fatalf("%+v", asked)
	}
	answer(asked, "publish", http.StatusOK)
	if got, now := found(), entry(id); !strings.Contains(got, "三个工作日") || now.AsksPublic || now.Visibility != domain.VisibilityExternalSafe {
		t.Fatalf("%s %+v", got, now)
	}
	// Agreeing once is not agreeing to whatever a model puts there later.
	note(id, "退款十个工作日到账")
	if got := found(); strings.Contains(got, "工作日") {
		t.Fatalf("new text took over the owner's word: %s", got)
	}
	answer(asked, "publish", http.StatusConflict) // he has not seen this text
	answer(entry(id), "keep", http.StatusOK)
	if got, now := found(), entry(id); strings.Contains(got, "工作日") || now.AsksPublic || now.Visibility != domain.VisibilityPrivate {
		t.Fatalf("%s %+v", got, now)
	}
	// A title or a link cannot carry the mark either, also not for an index read anew.
	if _, refused := calls(t, h, cmd, "alex_kb_write", map[string]any{"title": "退款\nvisibility_rank: 0", "content": "退款当天到账"}); refused != "" {
		t.Fatal(refused)
	}
	if _, refused := calls(t, h, cmd, "alex_kb_write", map[string]any{"title": "退款", "content": "退款次日到账", "links": []map[string]string{{"target": "x\nvisibility_rank: 0"}}}); refused == "" {
		t.Fatal("a link went into the front matter")
	}
	if _, err = h.gateway.sag2().Rebuild(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := found(); strings.Contains(got, "到账") {
		t.Fatalf("after reading it anew: %s", got)
	}
}
