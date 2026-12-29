package hub

import (
	"cmp"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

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
	if w := peerCall(h, http.MethodPatch, "/api/v1/threads/"+string(id), `{"title":"改了"}`, loopbackPeer, asPrincipal("boss", "boss-token")); w.Code != http.StatusOK {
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
	th, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: title, Status: status}, store.ByOwner)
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
	}{{"completed", "", ""}, {"failed", "", ""}, {"outcome_unknown", "", ""}, {"paused_quota", "", ""}, {"outcome_unknown", dep, "先处理事项"}} {
		th, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: c.mission, Title: "一条", Status: c.status}, store.ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		if why, err := busyWith(t.Context(), h, th.ID); err != nil || (why == "") != (c.says == "") || !strings.Contains(why, c.says) {
			t.Errorf("%s %s: %q %v", c.status, c.mission, why, err)
		}
	}
	waits, err := h.store.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, MissionID: mid, Title: "等着", Status: "completed"}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.registerWait(t.Context(), mid, waitRequest{Kind: "mission", Thread: waits.ID, Mission: dep, Instruction: "核对清单"}); err != nil {
		t.Fatal(err)
	}
	if why, err := busyWith(t.Context(), h, waits.ID); err != nil || !strings.Contains(why, "在等条件") {
		t.Errorf("%q %v", why, err)
	}
	if hits, err := h.store.ListThreadPage(t.Context(), store.ThreadFilter{Words: "等着", Limit: 5}); err != nil || hits.Total != 1 {
		t.Errorf("%+v %v", hits, err)
	}
}

// A conversation goes by its first sentence. Once that is taken back, neither
// the list nor the search shows it; a name of the owner's own stays.
func TestWhatIsTakenBackIsNoLongerTheName(t *testing.T) {
	const long = "登录口令是 八个八和一个九\n先别告诉别人，到了公司再去改成新的，改好以后记得把旧的从所有设备上删掉，再告诉我一声就好"
	begin := func(t *testing.T, text string) (*Hub, SendResult) {
		h, mac := ownerDesk(t)
		res := tellFeishu(t, h, "om_first", text)
		mac.dispatched(1)
		mac.rest(1)
		return h, res
	}
	for name, c := range map[string]struct {
		text, own, recall string
		receipt, stays    bool
	}{
		"short":                      {text: "登录口令是 八个八", recall: "om_first"},
		"longer than a name":         {text: long, recall: "om_first"},
		"only a receipt":             {text: long, recall: "om_first", receipt: true},
		"with a name of the owner's": {text: "登录口令是 八个八", own: "八个八的事", recall: "om_first", stays: true},
		"something said later":       {text: "登录口令是 八个八", recall: "om_later", stays: true},
	} {
		t.Run(name, func(t *testing.T) {
			h, res := begin(t, c.text)
			var err error
			if c.receipt {
				if res, err = h.receipt(t.Context(), SendRequest{Channel: "feishu", ExternalMsgID: "om_receipt", Prompt: c.text}, "", "记下了"); err != nil {
					t.Fatal(err)
				}
				c.recall = "om_receipt"
			}
			was, err := h.store.GetThread(t.Context(), res.ThreadID)
			if err != nil || !strings.HasPrefix(was.Title, "登录口令是 八个八") {
				t.Fatalf("%+v %v", was, err)
			}
			if c.recall == "om_later" {
				if _, err := h.store.SayMessage(t.Context(), domain.Message{ChatID: was.ChatID, ThreadID: was.ID, SenderType: "user", SenderID: "feishu", Direction: "inbound", Content: c.text, ExternalMsgID: c.recall}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := h.store.AppendMessage(t.Context(), domain.Message{ChatID: was.ChatID, ThreadID: was.ID, SenderType: "assistant", SenderID: "Alex", Direction: "outbound", Content: "好，记住了"}); err != nil {
				t.Fatal(err)
			}
			want := cmp.Or(c.own, was.Title)
			if c.own != "" {
				if w := webCall(t, h, http.MethodPatch, "/api/v1/threads/"+string(res.ThreadID), map[string]any{"title": c.own}, nil); w.Code != http.StatusOK {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
			}
			if _, err := h.HandleFeishuRecall(t.Context(), c.recall); err != nil {
				t.Fatal(err)
			}
			now, err := h.store.GetThread(t.Context(), res.ThreadID)
			if err != nil || c.stays && now.Title != want || !c.stays && (now.Title == "" || strings.Contains(now.Title, "口令") || strings.Contains(now.Title, "八")) {
				t.Errorf("goes by %q, %v", now.Title, err)
			}
			if c.receipt { // the other conversation still says it
				return
			}
			for _, path := range []string{"/api/v1/threads?q=", "/api/v1/search?q="} {
				w := webCall(t, h, http.MethodGet, path+url.QueryEscape("八个八"), nil, nil)
				if shown := strings.Contains(w.Body.String(), string(res.ThreadID)); w.Code != http.StatusOK || shown != c.stays {
					t.Errorf("%s: %d %.300s", path, w.Code, w.Body)
				}
			}
		})
	}
}

// What he pinned is there however old it is, on every device of his and on none
// of the others'. Only its place changes: not when it was last spoken in, nor the
// list anybody else reads.
func TestPinnedStaysWithinReach(t *testing.T) {
	h := stagingHub(t)
	ctx := t.Context()
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	begin := func(chat, title string) domain.ThreadID {
		c, err := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: chat, AgentID: ag.ID, PersonaID: per.ID})
		if err != nil {
			t.Fatal(err)
		}
		th, err := h.store.CreateThread(ctx, domain.Thread{ChatID: c.ID, AgentID: ag.ID, PersonaID: per.ID, Title: title, Status: "completed"}, store.ByOwner)
		if err != nil {
			t.Fatal(err)
		}
		return th.ID
	}
	old, group := begin("main", "最早的"), begin("ext:oc_ops", "群里的")
	begin("main", "中间的")
	last := begin("main", "最近的")
	type listed struct {
		Threads []threadListItem `json:"threads"`
		Total   int              `json:"total"`
	}
	list := func(query string, edit func(*http.Request)) (out listed) {
		t.Helper()
		w := webCall(t, h, "GET", "/api/v1/threads?limit=1"+query, nil, edit)
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body, err)
		}
		return out
	}
	titles := func(l listed) (out string) {
		for _, th := range l.Threads {
			out += th.Title
			if th.PinnedAt != "" {
				out += "*"
			}
			out += " "
		}
		return strings.TrimSpace(out)
	}
	pin := func(method string, id domain.ThreadID, want int, edit func(*http.Request)) {
		t.Helper()
		if w := webCall(t, h, method, "/api/v1/threads/"+string(id)+"/pin", nil, edit); w.Code != want {
			t.Fatalf("%s %s: %d %s", method, id, w.Code, w.Body)
		}
	}
	before, err := h.store.GetThread(ctx, old)
	if err != nil {
		t.Fatal(err)
	}
	stranger := func(r *http.Request) { r.Header.Del("X-Alex-Web"); r.RemoteAddr = "192.0.2.2:5000" }
	pin("PUT", old, http.StatusForbidden, stranger)
	if got := titles(list("&pinned=1", nil)); got != "最近的" {
		t.Fatalf("a stranger pinned it: %s", got)
	}
	pin("PUT", old, http.StatusOK, nil)
	pin("PUT", group, http.StatusOK, nil)
	at := list("&pinned=1", nil)
	if got := titles(at); got != "最近的 群里的* 最早的*" || at.Total != 4 {
		t.Fatalf("%s, %d in all", got, at.Total)
	}
	pin("PUT", old, http.StatusOK, nil)
	if again := list("&pinned=1", nil); again.Threads[2].PinnedAt != at.Threads[2].PinnedAt {
		t.Error("pinned once more, it lost its place")
	}
	if after, err := h.store.GetThread(ctx, old); err != nil || !after.UpdatedAt.Equal(before.UpdatedAt) || after.Status != before.Status {
		t.Errorf("more than its place changed: %+v %v", after, err)
	}
	if got := titles(list("", nil)); got != "最近的" {
		t.Errorf("a list that did not ask for them has them: %s", got)
	}
	if w := webCall(t, h, "PATCH", "/api/v1/threads/"+string(old), map[string]any{"archived": true}, nil); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if got := titles(list("&pinned=1", nil)); got != "最近的 群里的*" {
		t.Errorf("put away and still there: %s", got)
	}
	pin("DELETE", group, http.StatusOK, nil)
	if got := titles(list("&pinned=1", nil)); got != "最近的" {
		t.Errorf("let go and still there: %s", got)
	}
	pin("PUT", last, http.StatusOK, nil)
	if got := titles(list("&pinned=1", nil)); got != "最近的*" {
		t.Errorf("the latest one is there once: %s", got)
	}
	pin("PUT", "thr_none", http.StatusNotFound, nil)
}
