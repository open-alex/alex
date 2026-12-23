package hub

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// The terminal would write in the same directory as the turn that runs.
func TestTakeOverOnlyOnceTheTurnStopped(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "核对账单", nil)
	cmd := mac.dispatched(1)
	path := "/api/v1/threads/" + string(res.ThreadID) + "/detach"
	if w := webCall(t, h, http.MethodPost, path, map[string]any{}, nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "先停下它") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
	if w := webCall(t, h, http.MethodPost, path, map[string]any{}, nil); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestRenameAndPutAwayAConversation(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "核对账单", nil)
	cmd := mac.dispatched(1)
	path := "/api/v1/threads/" + string(res.ThreadID)
	list := func(query string) (out struct {
		Threads []domain.Thread
		Total   int
	}) {
		t.Helper()
		if err := json.Unmarshal(webCall(t, h, http.MethodGet, "/api/v1/threads?"+query, nil, nil).Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	change := func(body any, code int, says string) {
		t.Helper()
		if w := webCall(t, h, http.MethodPatch, path, body, nil); w.Code != code || !strings.Contains(w.Body.String(), says) {
			t.Fatalf("%v: %d %s", body, w.Code, w.Body)
		}
	}
	away := map[string]any{"archived": true}

	change(map[string]any{"title": "  账单\n核对 "}, http.StatusOK, "")
	change(map[string]any{"title": " \n"}, http.StatusBadRequest, "名字不能是空的")
	change(map[string]any{"title": strings.Repeat("长", 201)}, http.StatusBadRequest, "最多 200 个字")
	if got := list("q=" + url.QueryEscape("账单 核对")); got.Total != 1 || got.Threads[0].Title != "账单 核对" {
		t.Fatalf("%+v", got)
	}
	change(away, http.StatusConflict, "还在做")
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))

	approval, err := h.store.CreateApproval(t.Context(), domain.Approval{ThreadID: res.ThreadID, SessionID: res.SessionID, NodeID: mac.id, Kind: domain.ApprovalToolPerm})
	if err != nil {
		t.Fatal(err)
	}
	change(away, http.StatusConflict, "在等你")
	if err := h.store.ResolveApproval(t.Context(), approval.ID, domain.ApprovalDenied, "owner"); err != nil {
		t.Fatal(err)
	}
	change(away, http.StatusOK, "")
	if now, shelf := list(""), list("archived=1"); now.Total != 0 || shelf.Total != 1 {
		t.Fatalf("%d left, %d away", now.Total, shelf.Total)
	}
	gone := func() {
		t.Helper()
		p, err := h.progress(t.Context())
		if all, _ := json.Marshal(p); err != nil || strings.Contains(string(all), string(res.ThreadID)) {
			t.Fatalf("still reported: %s %v", all, err)
		}
	}
	gone()
	change(map[string]any{"archived": false}, http.StatusOK, "")
	if got := list(""); got.Total != 1 {
		t.Fatalf("%d", got.Total)
	}
	// Putting away what did not get done answers it.
	chat(t, h, "再核对一遍", map[string]string{"thread_id": string(res.ThreadID)})
	cmd = mac.dispatched(2)
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "broken"}))
	change(away, http.StatusOK, "")
	gone()
	if w := webCall(t, h, http.MethodPatch, "/api/v1/threads/thr_none", away, nil); w.Code != http.StatusNotFound {
		t.Fatalf("%d", w.Code)
	}
}

// A collaborator works in the owner's conversations; what they are called and
// which of them are on view is the owner's.
func TestOnlyTheOwnerRenamesAndPutsAway(t *testing.T) {
	h := stagingHub(t)
	id := newConversation(t, h, "核对账单", "completed")
	change := func(body string, who func(*http.Request)) int {
		return peerCall(h, http.MethodPatch, "/api/v1/threads/"+string(id), body, remotePeer, who).Code
	}
	for _, body := range []string{`{"title":"改了"}`, `{"archived":true}`} {
		if code := change(body, asPrincipal("ops", "ops-token")); code != http.StatusForbidden {
			t.Errorf("%s: %d", body, code)
		}
	}
	if th, err := h.store.GetThread(t.Context(), id); err != nil || th.Title != "核对账单" {
		t.Errorf("%+v %v", th, err)
	}
	if w := peerCall(h, http.MethodPatch, "/api/v1/threads/"+string(id), `{"title":"改了"}`, "127.0.0.1:12345", nil); w.Code != http.StatusOK {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestTheListSaysWhatItCannotDo(t *testing.T) {
	h := newTestHub(t)
	id := newConversation(t, h, "在做", "running")
	for _, c := range []struct {
		method, path string
		body         any
		code         int
		says         string
	}{
		{http.MethodGet, "/api/v1/threads?q=" + strings.Repeat("a", 60000), nil, http.StatusBadRequest, "搜索词太长，最多 200 个字"},
		{http.MethodGet, "/api/v1/threads?q=" + url.QueryEscape(strings.Repeat("长", 200)), nil, http.StatusOK, `"total":0`},
		{http.MethodGet, "/api/v1/search?q=" + strings.Repeat("a", 60000), nil, http.StatusBadRequest, "搜索词太长，最多 1000 个字"},
		{http.MethodGet, "/api/v1/threads?before=nonsense", nil, http.StatusBadRequest, "列表里没有这个位置"},
		// Both or neither.
		{http.MethodPatch, "/api/v1/threads/" + string(id), map[string]any{"title": "改了", "archived": true}, http.StatusConflict, "还在做"},
		{http.MethodPatch, "/api/v1/threads/" + string(id), map[string]any{"title": "", "archived": false}, http.StatusBadRequest, "名字不能是空的"},
	} {
		if w := webCall(t, h, c.method, c.path, c.body, nil); w.Code != c.code || !strings.Contains(w.Body.String(), c.says) {
			t.Errorf("%s %.60s: %d %.200s", c.method, c.path, w.Code, w.Body)
		}
	}
	if th, err := h.store.GetThread(t.Context(), id); err != nil || th.Title != "在做" {
		t.Errorf("%+v %v", th, err)
	}
}

func newConversation(t *testing.T, h *Hub, title, status string) domain.ThreadID {
	t.Helper()
	ag, per, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	chat, err := h.store.UpsertChat(t.Context(), domain.Chat{AgentID: ag.ID, PersonaID: per.ID, Channel: "web", ExternalChatID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	th, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: title, Status: status})
	if err != nil {
		t.Fatal(err)
	}
	return th.ID
}

// What did not get done may be put away, which answers it. A step of a goal may not.
func TestOnlyWhatIsSettledIsPutAway(t *testing.T) {
	h, dep, mid, _ := controlPair(t)
	ag, per, err := h.EnsureDefaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	chat, err := h.store.UpsertChat(t.Context(), domain.Chat{AgentID: ag.ID, PersonaID: per.ID, Channel: "web", ExternalChatID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		status  string
		mission domain.MissionID
		says    string
	}{{"completed", "", ""}, {"failed", "", ""}, {"outcome_unknown", "", ""}, {"paused_quota", "", "在等你"}, {"outcome_unknown", dep, "在等你"}} {
		th, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: c.mission, Title: "一条", Status: c.status})
		if err != nil {
			t.Fatal(err)
		}
		if why, err := busyWith(t.Context(), h, th.ID); err != nil || (why == "") != (c.says == "") || !strings.Contains(why, c.says) {
			t.Errorf("%s %s: %q %v", c.status, c.mission, why, err)
		}
	}
	waits, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: mid, Title: "等着", Status: "completed"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.registerWait(t.Context(), mid, waitRequest{Kind: "mission", Thread: waits.ID, Mission: dep, Instruction: "核对清单"}); err != nil {
		t.Fatal(err)
	}
	if why, err := busyWith(t.Context(), h, waits.ID); err != nil || !strings.Contains(why, "在等条件") {
		t.Errorf("%q %v", why, err)
	}
	if hits, err := h.store.ListThreadPage(t.Context(), store.ThreadFilter{Title: "等着", Limit: 5}); err != nil || hits.Total != 1 {
		t.Errorf("%+v %v", hits, err)
	}
}
