package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// Nobody answers "who am I" for the model. Whatever keeps the profile away, the
// model is told which case it is, so it can say so instead of guessing.
func TestWhoAmIReachesTheModelWithTheFacts(t *testing.T) {
	h, binding, cmds, _ := verifiedDMFixture(t)
	ctx := t.Context()
	openFeishuGroup(t, h, "oc_identity")
	sent := func(name, words, want string) protocol.DispatchCommandParams {
		t.Helper()
		select {
		case cmd := <-cmds:
			finishReply(t, h, cmd)
			if !strings.Contains(cmd.UserPrompt, words) || !strings.Contains(cmd.LedgerBlock, want) {
				t.Errorf("%s: the model got %q with %q", name, cmd.UserPrompt, cmd.LedgerBlock)
			}
			if all := cmd.UserPrompt + cmd.PrefixBlock + cmd.LedgerBlock; want != "小林" && (strings.Contains(all, "小林") || want != "没有填写称呼" && strings.Contains(all, "机密")) {
				t.Errorf("%s: the profile was passed on: %q", name, all)
			}
			return cmd
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: the question never reached the model", name)
		}
		return protocol.DispatchCommandParams{}
	}
	dm := func(id, kind, key, want string) protocol.DispatchCommandParams {
		t.Helper()
		r, err := h.HandleFeishuInbound(ctx, FeishuInboundEvent{ChatID: "oc_identity", MessageID: id, SenderID: "ou_owner", ChatType: kind, ownerBinding: key, MsgType: "text", Text: "新话题：我是谁？", IsMention: true})
		if err != nil || r.SessionID == "" {
			t.Fatalf("%s: %+v %v", id, r, err)
		}
		return sent(id, "我是谁？", want)
	}
	dm("missing", "p2p", binding, "尚未设置个人档案")
	profile := personalSettings{Name: "小林", Preferences: "机密", binding: binding}
	save := func() {
		t.Helper()
		if err := h.writeSettings(profile); err != nil {
			t.Fatal(err)
		}
	}
	save()
	dm("ok", "p2p", binding, "小林")
	dm("group", "group", binding, "这是群聊")
	dm("someone-else", "p2p", "other", "未验证为本人")
	profile.Name = ""
	save()
	if cmd := dm("nameless", "p2p", binding, "没有填写称呼"); !strings.Contains(cmd.LedgerBlock, "机密") {
		t.Error("the rest of the profile was lost with the name")
	}
	profile.Name, profile.binding = "小林", ""
	save()
	dm("unbound", "p2p", binding, "未绑定个人档案，本人可以在「设置 → 使用范围」绑定")
}

func TestWhoAmIFromTheWeb(t *testing.T) {
	for name, via := range map[string]func(*http.Request){"local": viaLocal, "domain": viaDomain} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			ask := func(thread domain.ThreadID, want string) protocol.DispatchCommandParams {
				t.Helper()
				speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": "你知道我是谁吗？", "thread_id": string(thread)}, via)
				cmd := nextDispatch(t, cmds)
				finishReply(t, h, cmd)
				if cmd.UserPrompt != "你知道我是谁吗？" || !strings.Contains(cmd.LedgerBlock, want) || want != "小林" && strings.Contains(cmd.LedgerBlock, "小林") {
					t.Errorf("the model got %q with %q, want %q", cmd.UserPrompt, cmd.LedgerBlock, want)
				}
				return cmd
			}
			ask("", "尚未设置个人档案")
			for _, web := range []bool{false, true} {
				if err := h.writeSettings(personalSettings{Name: "小林", Web: web}); err != nil {
					t.Fatal(err)
				}
				want := "没有共用档案，可以在「设置 → 使用范围」打开"
				if web {
					want = "小林"
				}
				first := ask("", want)
				// Said once, a fact stays in the conversation.
				if again := ask(first.ThreadID, ""); again.SessionID != first.SessionID || strings.Contains(again.LedgerBlock, "<alex_delta>") {
					t.Errorf("the same fact was sent twice: %q", again.LedgerBlock)
				}
			}
		})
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
		if s.Feishu != enabled || strings.Contains(h.ownerProfile(binding), "本人甲") != enabled || !strings.Contains(h.ownerProfile(webOwner), "本人甲") {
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
