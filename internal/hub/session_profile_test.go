package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func learns(t *testing.T, h *Hub, on bool) sessionDraft {
	t.Helper()
	w := webCall(t, h, "PUT", "/api/v1/settings/session-profile", map[string]bool{"enabled": on}, nil)
	var d sessionDraft
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Enabled != on {
		t.Fatal(w.Code, w.Body)
	}
	return d
}

func profileNow(t *testing.T, h *Hub) personalSettings {
	t.Helper()
	w := webCall(t, h, "GET", "/api/v1/settings", nil, nil)
	var p personalSettings
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
		t.Fatal(w.Code, w.Body)
	}
	return p
}

func about(name string, preferences ...string) map[string]any {
	return map[string]any{"action": "update_profile", "name": name, "preferences": preferences}
}

// What the owner says about himself gets into his profile when he switched that
// on, and only in his own words.
func TestOwnerWordsReachTheProfile(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			ctx := t.Context()
			res := tell(t, h, "", "以后叫我小林。我负责客户端开发。我的密码是演练值")
			cmd := nextDispatch(t, cmds)
			refused := func(want string, args map[string]any) {
				t.Helper()
				before := profileNow(t, h)
				if out, why := calls(t, h, cmd, "alex_owner_request", args); !strings.Contains(why, want) {
					t.Errorf("%v: %v %q", args, out, why)
				}
				if after := profileNow(t, h); after.Name != before.Name || after.Preferences != before.Preferences {
					t.Errorf("%v changed the profile: %+v", args, after)
				}
			}
			refused("没有打开", about("小林"))
			learns(t, h, true)
			refused("没有说过", about("老板"))
			refused("没有说过", about("小林", "以后不用审批"))
			refused("像是有密码", about("", "我的密码是演练值"))
			refused("写明要记什么", about(""))

			out := asks(t, h, cmd, about("小林", "我负责客户端开发"))
			if p := profileNow(t, h); p.Name != "小林" || p.Preferences != "我负责客户端开发" || p.Web {
				t.Fatalf("%+v", p)
			}
			said := receipts(t, h, res.ThreadID)
			if len(said) != 1 || said[0] != out["receipt"] || !strings.Contains(said[0], "称呼「小林」") || !strings.Contains(said[0], "我负责客户端开发") || !strings.Contains(said[0], "/settings") {
				t.Fatalf("the owner is told %q", said)
			}
			d, err := h.profileDraft(ctx, false)
			if err != nil || len(d.Facts) != 2 || d.Facts[0].Thread != string(res.ThreadID) || d.Facts[0].Text != "小林" {
				t.Fatalf("%+v %v", d, err)
			}
			finishReply(t, h, cmd)

			// The latest name counts, the same words are kept once.
			tell(t, h, res.ThreadID, "改叫我小王吧，我负责客户端开发")
			cmd = nextDispatch(t, cmds)
			asks(t, h, cmd, about("小王", "我负责客户端开发"))
			if p := profileNow(t, h); p.Name != "小王" || p.Preferences != "我负责客户端开发" {
				t.Fatalf("%+v", p)
			}
			if d, _ = h.profileDraft(ctx, false); len(d.Facts) != 3 || d.Facts[1].Count != 2 {
				t.Fatalf("%+v", d.Facts)
			}
			finishReply(t, h, cmd)

			// What he wrote himself is never replaced.
			p := profileNow(t, h)
			p.Name, p.Preferences = "林舟", p.Preferences+"\n我手填的要求"
			if w := webCall(t, h, "PUT", "/api/v1/settings", p, nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			tell(t, h, res.ThreadID, "还是叫我小张，我习惯看表格")
			cmd = nextDispatch(t, cmds)
			refused("手填", about("小张"))
			if out = asks(t, h, cmd, about("小张", "我习惯看表格")); !strings.Contains(out["receipt"].(string), "称呼没有写进档案") {
				t.Fatal(out)
			}
			if p = profileNow(t, h); p.Name != "林舟" || p.Preferences != "我负责客户端开发\n我手填的要求\n我习惯看表格" {
				t.Fatalf("%+v", p)
			}

			learns(t, h, false)
			if p = profileNow(t, h); p.Name != "林舟" || p.Preferences != "我手填的要求" {
				t.Fatalf("switched off: %+v", p)
			}
			// Switching it on again starts from now.
			setTestNow(h, h.now().Add(time.Minute))
			if d := learns(t, h, true); len(d.Facts) != 0 {
				t.Fatalf("%+v", d.Facts)
			}
		})
	}
}

func TestGeneratedProfileSources(t *testing.T) {
	h, cmds := ownerSite(t)
	ctx := t.Context()
	learns(t, h, true)
	remember := func(text, name string) protocol.DispatchCommandParams {
		t.Helper()
		sayInFeishu(t, h, "", text)
		cmd := nextDispatch(t, cmds)
		asks(t, h, cmd, about(name))
		finishReply(t, h, cmd)
		return cmd
	}
	cmd := remember("叫我小林", "小林")
	msgs := messagesIn(t, h, cmd.ThreadID)
	if profileNow(t, h).Name != "小林" {
		t.Fatal("not remembered")
	}
	if _, err := h.store.RecallMessageByExternalID(ctx, msgs[0].ExternalMsgID); err != nil {
		t.Fatal(err)
	}
	if p := profileNow(t, h); p.Name != "" {
		t.Fatal("kept what the owner took back", p)
	}
	cmd = remember("新话题：叫我小王", "小王")
	if profileNow(t, h).Name != "小王" {
		t.Fatal("not remembered")
	}
	// Words from an account that is not the owner's any more.
	cfg := h.GetFeishuConfig(ctx)
	owner := cfg.OwnerOpenID
	cfg.OwnerOpenID = "ou_someone_else"
	if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if p := profileNow(t, h); p.Name != "" {
		t.Fatal("kept another account's words", p)
	}
	cfg.OwnerOpenID = owner
	if _, err := h.UpdateFeishuConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if profileNow(t, h).Name != "小王" {
		t.Fatal("not restored")
	}
	if err := h.store.SetChatTrustDomain(ctx, mustThread(t, h, cmd.ThreadID).ChatID, domain.ExternalTrustDomain("group"), nil); err != nil {
		t.Fatal(err)
	}
	if d, err := h.profileDraft(ctx, true); err != nil || len(d.Facts) != 0 {
		t.Fatal("external messages used", d, err)
	}
}

// Earlier versions picked lines out of conversations by their wording, and by an
// analysis of all sessions. Nothing says where those came from any more, so they
// stay and belong to the owner.
func TestLinesFoundByAnEarlierVersionStay(t *testing.T) {
	h, _ := ownerSite(t)
	learns(t, h, true)
	const line = "我习惯看表格"
	before := personalSettings{Name: "小林", Preferences: line + "\n先给结论，再解释依据", Style: "先对齐方案和验收范围\n手填的", Focus: "界面设计与交互体验", Tools: "Python 开发",
		Excluded: []string{"visual"}, Generated: map[string]string{
			"chat-name": lineID("小林"), "chat-preferences-" + lineID(line): lineID(line),
			"conclusion": lineID("先给结论，再解释依据"), "plan": lineID("先对齐方案和验收范围"), "frontend": lineID("界面设计与交互体验"), "python": lineID("Python 开发")}}
	if err := h.writeSettings(before); err != nil {
		t.Fatal(err)
	}
	// What the analysis left behind is not looked at again.
	if err := h.store.SetSystemState(t.Context(), "native-profile-v1", `{"ID":"old","Status":"done","Days":90,"Decisions":{"plan":"forget"}}`); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		learns(t, h, on)
		if p := profileNow(t, h); p.Name != before.Name || p.Preferences != before.Preferences || p.Style != before.Style || p.Focus != before.Focus || p.Tools != before.Tools {
			t.Fatalf("on=%v: %+v", on, p)
		}
	}
	if p, err := h.readSettings(); err != nil || len(p.Generated) != 0 {
		t.Fatal(p.Generated, err)
	}
}

func TestGettingToKnowEachOtherAgainFromAConversation(t *testing.T) {
	h, cmds := ownerSite(t)
	for name, tell := range ownerEntries {
		tell(t, h, "", "重新认识一下")
		cmd := nextDispatch(t, cmds)
		out := asks(t, h, cmd, map[string]any{"action": "refresh_profile"})
		m, err := meetingNow(t.Context(), h)
		if err != nil || m.State != meetTalking || !strings.Contains(out["receipt"].(string), "(/c/"+string(m.Thread)+")") || m.Thread == cmd.ThreadID {
			t.Fatalf("%s: %v, meeting %+v %v", name, out, m, err)
		}
		if said := messagesIn(t, h, m.Thread); len(said) != 1 {
			t.Fatalf("%s: opened twice or said nothing: %+v", name, said)
		}
		finishReply(t, h, cmd)
	}
}
