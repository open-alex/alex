package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

func TestIdentityWithoutExecutor(t *testing.T) {
	h, binding, cmds, _ := verifiedDMFixture(t)
	ctx := t.Context()
	openFeishuGroup(t, h, "oc_identity")
	dm := func(id, kind, key, want string) {
		t.Helper()
		r, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{ChatID: "oc_identity", MessageID: id, SenderID: "ou_owner", ChatType: kind, ownerBinding: key, MsgType: "text", Text: "我是谁？", IsMention: true})
		if err != nil || r.SessionID != "" || !strings.Contains(r.StatusText, want) || strings.Contains(r.StatusText, "机密") || (want != "小林" && strings.Contains(r.StatusText, "小林")) {
			t.Fatalf("identity reply: %+v %v", r, err)
		}
	}
	dm("missing", "p2p", binding, "尚未设置")
	if err := h.writeSettings(personalSettings{Name: "小林", Preferences: "机密", binding: binding}); err != nil {
		t.Fatal(err)
	}
	dm("ok", "p2p", binding, "小林")
	dm("group", "group", binding, "群聊")
	dm("bad", "p2p", "other", "未验证")
	for _, tc := range []struct {
		web  bool
		want string
	}{{false, "已关闭"}, {true, "小林"}} {
		if err := h.writeSettings(personalSettings{Name: "小林", Web: tc.web}); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{"/api/v1/chat/send", "/api/v1/intake/send"} {
			w := webCall(t, h, "POST", path, map[string]string{"prompt": "你知道我是谁吗？"}, nil)
			if w.Code != 200 || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatal(w.Code, w.Body.String())
			}
		}
	}
	select {
	case cmd := <-cmds:
		t.Fatal("identity dispatched", cmd.SessionID)
	default:
	}
}

func TestManagedInstructionsSwitch(t *testing.T) {
	h, binding, _, send := verifiedDMFixture(t)
	const path = "/api/v1/settings/instructions"
	const marker = "按测试约定附上交付证据"
	publish := func(n int, on bool) int {
		w := webCall(t, h, "PUT", path, map[string]any{"revision": n, "markdown": marker, "web": true, "feishu": on}, nil)
		if strings.Contains(w.Body.String(), binding) {
			t.Fatal("owner binding leaked")
		}
		return w.Code
	}
	if w := webCall(t, h, "GET", path, nil, func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.2") }); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if publish(0, true) != 200 || publish(0, false) != 409 {
		t.Fatal("publish or stale version check failed")
	}
	a := send("rules1", "整理一下本月交付")
	b := send("rules2", "继续")
	if strings.Count(a.PrefixBlock, marker) != 1 || a.PrefixHash != b.PrefixHash || b.SessionID != a.SessionID || strings.Contains(a.UserPrompt+a.LedgerBlock, marker) {
		t.Fatal("rules missing or unstable")
	}
	if publish(1, false) != 200 {
		t.Fatal("disable failed")
	}
	c := send("rules3", "继续")
	if c.ResumeRef != "" || c.SessionID == b.SessionID || strings.Contains(c.PrefixBlock+c.LedgerBlock, marker) {
		t.Fatal("revoked rules retained")
	}
}
func TestInstructionsNotSelectedByClient(t *testing.T) {
	h, _, cmds, _ := verifiedDMFixture(t)
	const marker = "只供本机网页"
	if w := webCall(t, h, "PUT", "/api/v1/settings/instructions", map[string]any{"revision": 0, "markdown": marker, "web": true}, nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	for _, web := range []bool{true, false} {
		req := map[string]string{"prompt": "整理一下本月交付", "node": "TestNode", "harness": "codex"}
		if !web {
			req["channel"] = "web"
			req["ownerBinding"] = webOwner
		}
		w := webCall(t, h, "POST", "/api/v1/chat/send", req, nil)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		select {
		case c := <-cmds:
			if strings.Contains(c.PrefixBlock, marker) != web {
				t.Fatal("wrong client scope")
			}
			h.handleNodeEvent(t.Context(), protocol.NodeEventParams{SessionID: c.SessionID, EventType: protocol.EventSessionCompleted, Payload: json.RawMessage("{}")})
		case <-time.After(3 * time.Second):
			t.Fatal("missing dispatch")
		}
	}
}

func TestExplicitProfileBindingAndRevocation(t *testing.T) {
	h, binding, _, _ := verifiedDMFixture(t)
	settings := func(method string, changes map[string]any) personalSettings {
		r := webCall(t, h, method, "/api/v1/settings", changes, nil)
		var result personalSettings
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &result) != nil {
			t.Fatalf("%s: %d", method, r.Code)
		}
		return result
	}
	s := settings("PUT", map[string]any{"revision": "new", "name": "本人甲", "web_enabled": true})
	if !s.FeishuAvailable || s.Feishu || h.ownerProfile(binding) != "" {
		t.Fatal("silently enabled DM")
	}
	for _, enabled := range []bool{true, false} {
		s = settings("PUT", map[string]any{"revision": s.Revision, "name": "本人甲", "web_enabled": true, "bind_feishu": enabled})
		if s.Feishu != enabled || strings.Contains(h.identityAnswer(binding), "本人甲") != enabled || !strings.Contains(h.identityAnswer(webOwner), "本人甲") {
			t.Fatal("scope change lost or crossed sources")
		}
	}
}

func TestForgottenKnowledgeStartsCleanSession(t *testing.T) {
	h, binding, _, send := verifiedDMFixture(t)
	putTestProfile(t, h.cfg.HomeDir, binding, "称呼：小林")
	w := webCall(t, h, "POST", "/api/v1/settings/memories", map[string]string{"title": "蓝鸟交付", "content": "蓝鸟交付时间由林舟决定"}, nil)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	a := send("qa_before", "蓝鸟交付时间")
	if !strings.Contains(a.LedgerBlock, "林舟") {
		t.Fatal("memory not loaded")
	}
	var records []struct{ ID string }
	if json.Unmarshal(w.Body.Bytes(), &records) != nil || len(records) != 1 {
		t.Fatal("missing memory")
	}
	w = webCall(t, h, "DELETE", "/api/v1/settings/memories?id="+records[0].ID, nil, nil)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	b := send("qa_after", "接着说，蓝鸟交付时间")
	if a.ThreadID != b.ThreadID || a.SessionID == b.SessionID || b.ResumeRef != "" || strings.Contains(b.LedgerBlock, "林舟") {
		t.Fatal("forgotten context survived")
	}
}
