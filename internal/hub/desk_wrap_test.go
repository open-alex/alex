package hub

import (
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func wrapRows(t *testing.T, h *Hub) map[string]deskMatter {
	t.Helper()
	out := map[string]deskMatter{}
	for _, r := range homeRows(t, h) {
		if r.Remainder != "" {
			if _, ok := out[r.Title]; ok {
				t.Fatalf("duplicate: %s", r.Title)
			}
			out[r.Title] = r
		}
	}
	return out
}

func TestDeskWrapIndependent(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	start := func(n int, tid domain.ThreadID, prompt string) protocol.DispatchCommandParams {
		chat(t, h, prompt, map[string]string{"thread_id": string(tid)})
		cmd := mac.dispatched(n)
		mac.works(cmd, "work")
		return cmd
	}
	cmd := start(1, "", "核对两份报价")
	bad := map[string]any{"action": "wrap", "pending": []string{"写入前应校验整批", " "}}
	if _, why := calls(t, h, cmd, ownerRequestTool, bad); why == "" {
		t.Fatal("accepted empty item")
	}
	if _, why := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wrap", "until": "time", "then": "核对"}); why == "" {
		t.Fatal("accepted pretend wake")
	}
	items := map[string]any{"action": "wrap", "pending": []string{"核对含税价", " 比较运费 ", "比较运费"}, "need_owner": []string{"请补充收货地址"}}
	for range 2 {
		asks(t, h, cmd, items)
	}
	mac.answers(cmd, "还有两项没查。")
	next := start(2, cmd.ThreadID, "换个话题，今天几号？")
	asks(t, h, next, map[string]any{"action": "wrap"})
	mac.answers(next, "周四")
	other := start(3, "", "新对话")
	mac.answers(other, "好的")
	if _, err := h.store.FileThread(t.Context(), cmd.ThreadID, other.ThreadID); err != nil {
		t.Fatal(err)
	}
	rows := wrapRows(t, h)
	if len(rows) != 3 || rows["请补充收货地址"].State != resultOwner || rows["核对含税价"].State != resultFailed {
		t.Fatalf("%+v", rows)
	}
	closeOne := func(tid domain.ThreadID, title, action string, how int) {
		t.Helper()
		w := webCall(t, h, http.MethodPatch, "/api/v1/threads/"+string(tid), map[string]any{"settle": action, "remainder_id": rows[title].ID}, viaLocal)
		if w.Code != how {
			t.Fatalf("%d: %s", w.Code, w.Body)
		}
	}
	if w := webCall(t, h, http.MethodPatch, "/api/v1/threads/"+string(cmd.ThreadID), map[string]any{"settle": "complete", "remainder_id": rows["比较运费"].ID}, notThePage); w.Code != 403 {
		t.Fatalf("not owner: %d", w.Code)
	}
	closeOne(other.ThreadID, "比较运费", "complete", 409)
	closeOne(cmd.ThreadID, "比较运费", "complete", 200)
	closeOne(cmd.ThreadID, "比较运费", "shelve", 409)
	closeOne(cmd.ThreadID, "请补充收货地址", "shelve", 200)
	again := start(4, cmd.ThreadID, "继续核对含税价")
	asks(t, h, again, map[string]any{"action": "wrap", "pending": []string{"核对含税价"}})
	mac.answers(again, "还在等报价")
	if got := wrapRows(t, h); len(got) != 1 || got["核对含税价"].ID != rows["核对含税价"].ID {
		t.Fatalf("settled unrelated work: %+v", got)
	}
}

func TestDeskWrapOnlyNewWork(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	var tid domain.ThreadID
	for i, tc := range []struct {
		prompt, kind, tool, target string
		wrap                       bool
		want                       int
	}{
		{"只回答", "", "", "", false, 0},
		{"看文件", "file", "Read", "a.txt", false, 0},
		{"查知识", "mcp", "mcp__alex__alex_kb_read", "", false, 0},
		{"编辑文件", "file", "Edit", "a.txt", false, 1},
		{"读完了", "", "", "", false, 1},
		{"跑命令", "command", "shell", "pwd", false, 2},
		{"改完了", "file", "Write", "b.txt", true, 2},
	} {
		tid = chat(t, h, tc.prompt, map[string]string{"thread_id": string(tid)}).ThreadID
		cmd := mac.dispatched(i + 1)
		mac.works(cmd, "session")
		if tc.kind != "" {
			mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": domain.NewID("step"), "tool": tc.tool, "kind": tc.kind, "target": tc.target, "status": "ok"}))
		}
		if tc.wrap {
			asks(t, h, cmd, map[string]any{"action": "wrap"})
		}
		mac.answers(cmd, "我会核对，等你点一下")
		if got := wrapRows(t, h); len(got) != tc.want {
			t.Fatalf("%s: %+v", tc.prompt, got)
		}
	}
	if got := wrapRows(t, h); got["编辑文件"].Detail != "没交代" || got["跑命令"].Detail != "没交代" {
		t.Fatal(got)
	}
	mac.noMore(7)
	// Old replies with historical writes are never inspected when the desk opens.
	old := newConversation(t, h, "之前的问答", "completed")
	if _, err := h.store.UpsertToolRun(t.Context(), domain.ToolRun{ThreadID: old, SessionID: "old", Kind: "file", Tool: "Write", Status: "ok"}); err != nil {
		t.Fatal(err)
	}
	if got := wrapRows(t, h); len(got) != 2 {
		t.Fatal(got)
	}
}

func TestDeskWrapTextOnly(t *testing.T) {
	for _, harness := range []string{"pi", "agy"} {
		t.Run(harness, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			chat(t, h, "核对运费", map[string]string{"harness": harness, "permission_mode": "plan"})
			cmd := mac.dispatched(1)
			mac.works(cmd, "test")
			frame := wrapFrame(cmd.CommandID)
			if !strings.Contains(cmd.LedgerBlock, frame) {
				t.Fatalf("missing wrap format for %q (%s)", cmd.Harness, cmd.By)
			}
			// Only the current final frame can register notes. Nothing in a
			// quote, a previous turn, or an attempted executable action can.
			th := mustThread(t, h, cmd.ThreadID)
			sess, err := h.store.GetSession(t.Context(), cmd.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			for _, answer := range []string{
				"示例\n" + frame + `{"action":"wrap","pending":["引用"]}` + "\n完",
				"示例\n" + wrapFrame("old") + `{"action":"wrap","pending":["旧的"]}`,
			} {
				if got := textWrap(t.Context(), h, th, sess, cmd.CommandID, answer); got != answer {
					t.Fatal(got)
				}
			}
			// A malformed frame, or one that asks for more than a note, records
			// nothing and still never reaches him.
			for _, raw := range []string{`{"action":"wait","until":"time","seconds":600,"then":"执行"}`, `{"action":"wrap","pending":[`, ""} {
				if got := textWrap(t.Context(), h, th, sess, cmd.CommandID, "示例\n"+frame+raw+"\n"); got != "示例" {
					t.Fatal(got)
				}
			}
			if rows := wrapRows(t, h); len(rows) != 0 {
				t.Fatal(rows)
			}
			mac.answers(cmd, "需要再查。\n"+frame+`{"action":"wrap","pending":["核对运费"],"need_owner":["补充地址"]}`)
			if rows := wrapRows(t, h); len(rows) != 2 || rows["补充地址"].State != resultOwner {
				t.Fatal(rows)
			}
			for _, m := range messagesIn(t, h, cmd.ThreadID) {
				if m.SenderType == "assistant" && m.Content != "需要再查。" {
					t.Fatal(m.Content)
				}
			}
		})
	}
}

func TestDeskWrapGateway(t *testing.T) {
	for _, harness := range []domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC} {
		t.Run(string(harness), func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) { d.runs = []domain.HarnessKind{harness} })
			chat(t, h, "检查报价", map[string]string{"harness": string(harness), "permission_mode": "plan"})
			cmd := mac.dispatched(1)
			mac.works(cmd, "session")
			if _, why := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wrap", "need_owner": []string{"补上发票"}, "seconds": 60}); why == "" {
				t.Fatal("unrelated action arguments accepted")
			}
			asks(t, h, cmd, map[string]any{"action": "wrap", "need_owner": []string{"补上发票"}})
			mac.answers(cmd, "需要发票")
			if got := wrapRows(t, h); len(got) != 1 || got["补上发票"].State != resultOwner {
				t.Fatal(got)
			}
			if _, why := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wrap", "pending": []string{"迟到"}}); why == "" {
				t.Fatal("ended turn accepted a write")
			}
		})
	}
}

func TestDeskWrapWake(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	chat(t, h, "稍后核对", nil)
	cmd := mac.dispatched(1)
	mac.works(cmd, "session")
	if _, why := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "wait", "until": "time", "then": "核对"}); why == "" {
		t.Fatal("accepted wait without a time")
	}
	if p, err := h.progress(t.Context()); err != nil || len(p.Conditions) != 0 {
		t.Fatalf("refused wait created a condition: %+v %v", p.Conditions, err)
	}
	out := asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3600, "then": "核对含税价"})
	mac.answers(cmd, "登记好了")
	if out["wait_id"] == nil || homeRows(t, h)[out["mission_id"].(string)].State != "waiting" || len(wrapRows(t, h)) != 0 {
		t.Fatalf("wait: %+v %+v", out, homeRows(t, h))
	}
}

// The program on a device lists the tools. One from before the wrap action
// cannot be blamed for not calling it, and is held to it once it is replaced.
func TestDeskWrapNeedsTheDeviceToOfferIt(t *testing.T) {
	for _, old := range []bool{true, false} {
		h := newTestHub(t)
		mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) { d.old = old })
		chat(t, h, "跑命令", nil)
		cmd := mac.dispatched(1)
		mac.works(cmd, "session")
		mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": "step", "tool": "shell", "kind": "command", "target": "pwd", "status": "ok"}))
		mac.answers(cmd, "跑完了")
		if got := wrapRows(t, h); (len(got) == 0) != old {
			t.Fatalf("old %v: %+v", old, got)
		}
	}
}
