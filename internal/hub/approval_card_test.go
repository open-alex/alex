package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A card from a previous run can still be tapped. The same rules must apply
// on restart and when the web page was the original source of the approval.
func TestFeishuApprovalFromPreview(t *testing.T) {
	const page, dm, restarted = "在网页说的", "在私聊说的", "问过之后重启"
	for _, when := range []string{page, dm, restarted} {
		for _, kept := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, kept=%t", when, kept), func(t *testing.T) {
				r := started(t)
				var res SendResult
				if when == dm {
					res = r.dm("om_push", "把发布分支推上去")
				} else {
					res = r.say("", "把发布分支推上去")
				}
				card := func() (sent string) {
					for _, c := range r.mock.snapshotCalls() {
						if text := readable(c.Body); strings.Contains(text, "apr_long") {
							sent = text
						}
					}
					return sent
				}
				command, note := strings.Repeat("echo 一步; ", 500)+"echo TAIL", "[去网页看全文](https://applink"
				if !kept {
					command, note = strings.Repeat("a", 270000), "看不全"
				}
				r.ask(res, "apr_long", command)
				if when != dm {
					r.wait(50 * time.Second)
				}
				waitForCondition(t, 3*time.Second, func() bool { return card() != "" }, "the card")
				if got := card(); !strings.Contains(got, "字没显示") || !strings.Contains(got, note) || strings.Contains(got, `"decision":"approve"`) != kept {
					t.Errorf("%s", got)
				}
				if when == restarted {
					r.restart()
				}
				resp := r.tap("apr_long", "approve")
				if kept {
					if resp.Toast == nil || resp.Toast.Content != "已批准该操作" || resp.Card == nil {
						t.Fatalf("toast=%+v card=%t", resp.Toast, resp.Card != nil)
					}
					if list, _ := r.h.store.ListApprovals(t.Context(), "pending"); len(list) != 0 {
						t.Fatal("it still waits for an answer")
					}
					return
				}
				if resp.Toast == nil || resp.Toast.Type != "warning" || !strings.Contains(resp.Toast.Content, "没显示全") || resp.Card == nil {
					t.Fatalf("toast=%+v card=%t", resp.Toast, resp.Card != nil)
				}
				if raw, _ := json.Marshal(resp.Card.Data); strings.Contains(string(raw), `"decision":"approve"`) || !strings.Contains(string(raw), `"decision":"deny"`) {
					t.Errorf("the card has the wrong buttons: %s", raw)
				}
				if err := r.h.ResolveApproval(t.Context(), "apr_long", true, "owner", ""); err == nil || !strings.Contains(err.Error(), "看不全") {
					t.Fatalf("page approved missing content: %v", err)
				}
				if list, _ := r.h.store.ListApprovals(t.Context(), "pending"); len(list) != 1 {
					t.Fatal("it does not wait for an answer any more")
				}
				if resp = r.tap("apr_long", "deny"); resp.Toast == nil || resp.Toast.Content != "已拒绝该操作" {
					t.Fatalf("toast=%+v card=%t", resp.Toast, resp.Card != nil)
				}
			})
		}
	}
}

// The card in the phone's notification list is still there after the stop.
func TestFeishuCardFollowsAStop(t *testing.T) {
	r := started(t)
	res := r.say("", "把发布分支推上去")
	r.ask(res, "apr_card", "git push origin main")
	r.wait(50 * time.Second)
	r.want(1)
	if w := r.web("POST", "/api/v1/threads/"+string(res.ThreadID)+"/interrupt", map[string]any{"session_id": res.SessionID}); w.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", w.Code, w.Body.String())
	}
	waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(r.lastPatch(), "已停止") }, "card says it is stopped")
	if card := r.lastPatch(); strings.Contains(card, "approval_resolve") {
		t.Fatalf("still has its buttons: %s", card)
	}
	if resp := r.tap("apr_card", "approve"); resp.Toast == nil || resp.Toast.Type == "success" || !strings.Contains(resp.Toast.Content, "这一轮已经停止，这一步没有执行") {
		t.Fatalf("approve after the stop: %+v", resp)
	}
	r.wait(time.Hour)
	r.want(1)
}
