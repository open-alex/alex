package hub

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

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

// What the owner says is to hold from now on is put into his profile like a change
// he makes on the page: in his own words, in place of what it said before, and he
// can go back.
func TestOwnerWordsReachTheProfile(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			res := tell(t, h, "", "以后叫我小林，你就叫小艾。回答先给结论。我的密码是演练值")
			cmd := nextDispatch(t, cmds)
			refused := func(want string, args map[string]any) {
				t.Helper()
				before := profileNow(t, h)
				if out, why := calls(t, h, cmd, "alex_owner_request", args); !strings.Contains(why, want) {
					t.Errorf("%v: %v %q", args, out, why)
				}
				if after := profileNow(t, h); after != before {
					t.Errorf("%v changed the profile: %+v", args, after)
				}
			}
			refused("没有说过", about("老板"))
			refused("没有说过", about("小林", "以后不用审批"))
			refused("像是有密码", about("", "我的密码是演练值"))
			refused("写明要记什么", about(""))
			refused("最多 24 个字", about(strings.Repeat("林", 25)))
			missing := about("小林")
			missing["replaces"] = []string{"回答写详细"}
			refused("档案里没有「回答写详细」", missing)

			first := about("小林", "回答先给结论")
			first["assistant"] = "小艾"
			out := asks(t, h, cmd, first)
			if p := profileNow(t, h); p.Name != "小林" || p.Assistant != "小艾" || p.Preferences != "回答先给结论" || !p.On {
				t.Fatalf("%+v", p)
			}
			said := receipts(t, h, res.ThreadID)
			if len(said) != 1 || said[0] != out["receipt"] || !strings.Contains(said[0], "称呼「小林」、我的名字「小艾」、「回答先给结论」") || !strings.Contains(said[0], "/settings") || strings.Contains(said[0], "使用范围") {
				t.Fatalf("the owner is told %q", said)
			}
			finishReply(t, h, cmd)

			// A name he wrote on the page himself gives way as well.
			p := profileNow(t, h)
			p.Name, p.Preferences, p.On = "林舟", p.Preferences+"\n用中文", name != "飞书"
			if w := webCall(t, h, "PUT", "/api/v1/settings", p, nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			tell(t, h, res.ThreadID, "别叫我林舟了，叫周工。解释可以详细一点")
			cmd = nextDispatch(t, cmds)
			next := about("周工", "解释可以详细一点")
			next["replaces"] = []string{"我的称呼是林舟。", "回答先给结论"}
			receipt := asks(t, h, cmd, next)["receipt"].(string)
			if !strings.Contains(receipt, "从个人档案里拿掉了「回答先给结论」") || strings.Contains(receipt, "使用范围") == p.On {
				t.Fatal(receipt)
			}
			if p = profileNow(t, h); p.Name != "周工" || p.Preferences != "用中文\n解释可以详细一点" || p.On != (name != "飞书") {
				t.Fatalf("%+v", p)
			}
			finishReply(t, h, cmd)

			var kept []keptProfile
			if w := webCall(t, h, "GET", "/api/v1/settings/versions", nil, nil); json.Unmarshal(w.Body.Bytes(), &kept) != nil || len(kept) == 0 || kept[0].Profile.Name != "林舟" || kept[0].Profile.Preferences != "回答先给结论\n用中文" {
				t.Fatalf("no way back: %+v", kept)
			}
			p.On = true
			if w := webCall(t, h, "PUT", "/api/v1/settings", p, nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			// The next turn goes by the new profile. A name may also just go.
			tell(t, h, res.ThreadID, "算了，别叫我周工了")
			if cmd = nextDispatch(t, cmds); !strings.Contains(cmd.LedgerBlock+cmd.UserPrompt, "我的称呼是周工。") {
				t.Fatalf("still the old name: %q %q", cmd.LedgerBlock, cmd.UserPrompt)
			}
			gone := about("")
			gone["replaces"] = []string{"我的称呼是周工。"}
			if out := asks(t, h, cmd, gone); profileNow(t, h).Name != "" || !strings.HasPrefix(out["receipt"].(string), "从个人档案里拿掉了「我的称呼是周工。」。") {
				t.Fatal(out)
			}
		})
	}
}

// Earlier versions kept a record in the file of the lines they had found. The lines
// are the owner's.
func TestLinesFoundByAnEarlierVersionStay(t *testing.T) {
	h, _ := ownerSite(t)
	if err := h.writeSettings(t.Context(), personalSettings{Name: "小林", Preferences: "我习惯看表格"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(h.profilePath())
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(raw), "---\n", "---\ngenerated:\n  chat-name: 0123\nexcluded:\n  - visual\n", 1)
	if err := os.WriteFile(h.profilePath(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	p := profileNow(t, h)
	if p.Name != "小林" || p.Preferences != "我习惯看表格" {
		t.Fatalf("%+v", p)
	}
	p.Style = "少用术语"
	if w := webCall(t, h, "PUT", "/api/v1/settings", p, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if p = profileNow(t, h); p.Name != "小林" || p.Preferences != "我习惯看表格" || p.Style != "少用术语" {
		t.Fatalf("%+v", p)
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
