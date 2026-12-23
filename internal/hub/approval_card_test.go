package hub

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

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
