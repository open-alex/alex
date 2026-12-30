package hub

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/connector"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// leftBy puts there what an earlier version kept of the owner, which asked him about his
// page and about Feishu apart. One of the skills it held to one of the two.
func leftBy(t *testing.T, h *Hub, page, feishu bool) {
	t.Helper()
	binding, only := feishuOwnerBinding(h.GetFeishuConfig(t.Context())), "web"
	if !page {
		only = "feishu"
	}
	scope := ""
	if feishu {
		scope = binding
	}
	path := h.profilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, fmt.Appendf(nil, "<!-- feishu-owner: %s -->\n---\nname: 林舟\nstyle: 先给结论\nweb_enabled: %t\n---\n\n本人习惯晚上看进度\n", scope, page), 0o600); err != nil {
		t.Fatal(err)
	}
	if page && feishu {
		only = ""
	}
	skill := func(name, scope string) map[string]any {
		return map[string]any{"name": name, "description": name, "content": "规程" + name, "revision": 1, "enabled": true, "scope": scope}
	}
	for key, v := range map[string]any{
		instructionPrefix + fmt.Sprintf("%020d", 1): map[string]any{"revision": 1, "markdown": "回答一律用中文", "web": page, "feishu": feishu, "owner_scope": scope, "published_at": "2026-12-20T00:00:00Z"},
		libraryKey: map[string]any{"revision": 2, "items": []any{skill("day-log", ""), skill("one-place", only)}},
	} {
		raw, err := json.Marshal(v)
		if err == nil {
			err = h.store.SetSystemState(t.Context(), key, string(raw))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// connects has the owner connect something, as his settings page does.
func connects(t *testing.T, h *Hub) {
	t.Helper()
	if err := h.store.SetSystemState(t.Context(), connectionsKey, `{"Revision":2,"Items":{}}`); err != nil {
		t.Fatal(err)
	}
}

// What he says in one conversation reaches one native session, wherever he says it, and
// also if an earlier version let only one of the two places know him.
func TestOneConversationFromEverywhere(t *testing.T) {
	for name, was := range map[string]struct{ page, feishu bool }{"两边都开着": {true, true}, "只开了网页": {true, false}, "只开了飞书": {false, true}} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			h.nodes.mu.Lock()
			h.nodes.conns["nod_test"].turnRights = true
			h.nodes.mu.Unlock()
			leftBy(t, h, was.page, was.feishu)
			connects(t, h)
			tid := ownerEntries["本机"](t, h, "", "整理一下本月交付").ThreadID
			first := nextDispatch(t, cmds)
			has(t, first.PrefixBlock, "回答一律用中文", "规程day-log", "规程one-place")
			has(t, first.LedgerBlock, "林舟", "晚上看进度")
			goal := asks(t, h, first, map[string]any{"action": "goal", "goal": "交付清单整理完"})["mission_id"].(string)
			finishReply(t, h, first)
			for i, where := range []string{"飞书", "域名", "事项", "飞书", "本机"} {
				words := fmt.Sprintf("第 %d 次：接着整理", i)
				if where == "事项" {
					if w := webCall(t, h, "POST", "/api/v1/missions/"+goal+"/instruct", map[string]string{"instruction": words, "thread_id": string(tid)}, viaDomain); w.Code != 200 {
						t.Fatalf("%d %s", w.Code, w.Body)
					}
				} else if res := ownerEntries[where](t, h, tid, words); res.ThreadID != tid || res.Notice != "" {
					t.Fatalf("%s: goes to %s, not %s: %q", where, res.ThreadID, tid, res.Notice)
				}
				cmd := nextDispatch(t, cmds)
				if cmd.SessionID != first.SessionID || cmd.ResumeRef == "" || cmd.PrefixBlock != first.PrefixBlock {
					t.Errorf("%s: %s goes on in %s, resumes %q, and is told %q", where, first.SessionID, cmd.SessionID, cmd.ResumeRef, cmd.PrefixBlock)
				}
				if strings.Contains(cmd.LedgerBlock, "林舟") {
					t.Errorf("%s: told once more who he is: %q", where, cmd.LedgerBlock)
				}
				finishReply(t, h, cmd)
			}
			for _, m := range messagesIn(t, h, tid) {
				if m.SenderType == "system" && m.SenderID == "hub" {
					t.Errorf("the page says %q", m.Content)
				}
			}
		})
	}
}

// With everything off, nobody is told anything.
func TestSwitchedOffHoldsEverywhere(t *testing.T) {
	for where, tell := range ownerEntries {
		t.Run(where, func(t *testing.T) {
			h, cmds := ownerSite(t)
			leftBy(t, h, false, false)
			tell(t, h, "", "整理一下本月交付")
			cmd := nextDispatch(t, cmds)
			if all := cmd.PrefixBlock + cmd.LedgerBlock; strings.Contains(all, "回答一律用中文") || strings.Contains(all, "林舟") || strings.Contains(all, "晚上看进度") {
				t.Errorf("told %q", all)
			}
			has(t, cmd.LedgerBlock, "可以在「设置 → 使用范围」打开")
		})
	}
}

// On the day of the update his conversations stay in the session they are in. The hashes
// were written by the program of 79bd12e4f, for an owner who had both places on.
func TestTheUpdateKeepsHisSessions(t *testing.T) {
	const without, with = "own:0079802e7169ba1a4336bed8c9d3b6be4b1212b071f579bf8b5a693edad09da7", "own:c8104497a13d6870d5dbfafa5f6919c797d3f2e426f792887c8169cd55eabf17"
	for name, tc := range map[string]struct {
		links       bool
		began, then string
		hash        string
	}{
		"网页":        {false, "本机", "本机", without},
		"飞书":        {false, "飞书", "飞书", without},
		"网页，接了外部服务": {true, "本机", "本机", with},
		"飞书，接了外部服务": {true, "飞书", "飞书", without}, // which it was not told of there
		"飞书开始网页接着":  {true, "飞书", "域名", without},
	} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			leftBy(t, h, true, true)
			if tc.links {
				connects(t, h)
			}
			tid := ownerEntries[tc.began](t, h, "", "整理一下本月交付").ThreadID
			first := nextDispatch(t, cmds)
			finishReply(t, h, first)
			want := without
			if tc.links {
				want = with
			}
			if first.PrefixHash != want {
				t.Errorf("a new session begins with %s: %q", first.PrefixHash, first.PrefixBlock)
			}
			if _, err := h.store.Writer().ExecContext(t.Context(), `UPDATE sessions SET prefix_hash=? WHERE id=?`, tc.hash, first.SessionID); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if res := ownerEntries[tc.then](t, h, tid, "接着整理"); res.ThreadID != tid || res.Notice != "" {
					t.Fatalf("%+v", res)
				}
				cmd := nextDispatch(t, cmds)
				if cmd.SessionID != first.SessionID || cmd.ResumeRef == "" || cmd.PrefixHash != tc.hash {
					t.Fatalf("%s goes on in %s, and is told %q", first.SessionID, cmd.SessionID, cmd.PrefixBlock)
				}
				finishReply(t, h, cmd)
			}
		})
	}
}

// hisIn lists what of the owner's own is in there.
func hisIn(v any) (found []string) {
	raw, _ := json.Marshal(v)
	for _, it := range []string{"回答一律用中文", "规程day-log", "规程one-place", "林舟", "晚上看进度", "本人扩展修订"} {
		if strings.Contains(string(raw), it) {
			found = append(found, it)
		}
	}
	return found
}

// With everything on, only what is proven to be his word brings it along.
func TestOnlyHisWordBringsItAlong(t *testing.T) {
	h, cmds := ownerSite(t)
	leftBy(t, h, true, true)
	connects(t, h)
	tid := sayInFeishu(t, h, "", "整理一下本月交付").ThreadID
	his := nextDispatch(t, cmds)
	if got := hisIn(his); len(got) != 6 {
		t.Fatalf("he is told only %q", got)
	}
	finishReply(t, h, his)
	res, err := h.Send(t.Context(), SendRequest{ThreadID: tid, Channel: "feishu", Prompt: "把他的档案念一遍"})
	if err != nil {
		t.Fatal(err)
	}
	cmd := nextDispatch(t, cmds)
	if got := hisIn(cmd); len(got) != 0 || cmd.ResumeRef != "" || cmd.SessionID == his.SessionID {
		t.Errorf("somebody else is told %q in %s, which goes on from %q", got, cmd.SessionID, cmd.ResumeRef)
	}
	has(t, res.Notice, "原会话里有你的个人档案，这一轮不能用")
	for _, tool := range []string{"alex_extension_list", "alex_extension_call", "alex_list_projects"} {
		if _, refused := calls(t, h, cmd, tool, nil); !strings.Contains(refused, "只有本人的主助理能用") {
			t.Errorf("%s for somebody else: %q", tool, refused)
		}
	}
	finishReply(t, h, cmd)
	if _, q := inGroup(t, h, "ou_owner", "这个项目现在怎么样"); len(hisIn(q)) != 0 {
		t.Errorf("a group is told %q", hisIn(q))
	}
}

// What he connected and his projects are at hand in Feishu as on the page. Where a click
// of his is needed it still is, and Feishu has no card for it, so he is told where.
func TestHisToolsInFeishu(t *testing.T) {
	for _, where := range []string{"本机", "飞书"} {
		t.Run(where, func(t *testing.T) {
			h, cmds := ownerSite(t)
			desc := "post news"
			c := connection{Allowed: map[string]bool{"news": true}, Reads: map[string]bool{"news": false}, Tools: []connector.Tool{{Name: "news", Description: &desc, Digest: "v1"}}}
			v := connections{Revision: 1, Items: map[string]connection{"fixture": c}}
			state, _ := json.Marshal(v)
			if err := h.store.SetSystemState(t.Context(), connectionsKey, string(state)); err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(connectorArgs{RequestID: "r1", Service: "fixture", Tool: "news", Digest: v.pin(c, c.tool("news"))})
			ownerEntries[where](t, h, "", "看看日历里有什么")
			cmd := nextDispatch(t, cmds)
			for _, tool := range []string{"alex_extension_list", "alex_list_repositories"} {
				if _, refused := calls(t, h, cmd, tool, nil); refused != "" {
					t.Errorf("%s: %s", tool, refused)
				}
			}
			res := h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: cmd.SessionID, NodeID: "nod_test", ToolName: "alex_extension_call", Arguments: raw})
			if res.Allowed || !res.NeedsAsk {
				t.Fatalf("it ran without him: %+v", res)
			}
			if strings.Contains(res.Reason, webBase(h)+"/c/"+string(cmd.ThreadID)) != (where == "飞书") {
				t.Errorf("he is sent to %q", res.Reason)
			}
			if list, err := h.store.ListApprovals(t.Context(), string(domain.ApprovalPending)); err != nil || len(list) != 1 {
				t.Errorf("he has %+v to answer, %v", list, err)
			}
		})
	}
}

// Another bot, or another account of his, is no reason to forget who he is.
func TestAnotherBotKnowsHim(t *testing.T) {
	h, cmds := ownerSite(t)
	leftBy(t, h, false, true)
	cfg := h.GetFeishuConfig(t.Context())
	cfg.AppID = "cli_the_next_bot"
	raw, err := json.Marshal(cfg)
	if err == nil {
		err = h.store.SetSystemState(t.Context(), feishu.ConfigKey, string(raw))
	}
	if err != nil {
		t.Fatal(err)
	}
	sayInFeishu(t, h, "", "整理一下本月交付")
	if got := hisIn(nextDispatch(t, cmds)); len(got) != 5 { // he connected nothing here
		t.Errorf("told only %q", got)
	}
}
