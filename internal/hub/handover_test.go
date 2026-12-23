package hub

import (
	"strings"
	"testing"
	"time"
)

// What Alex goes on with by itself is still the owner's conversation. It keeps
// its memory and his instructions, but nobody took it for something he said.
func TestAWaitWakesUpInTheSameConversation(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			if w := webCall(t, h, "PUT", "/api/v1/settings/instructions", map[string]any{"revision": 0, "markdown": "回答一律用中文", "web": true, "feishu": true}, nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			res := tell(t, h, "", "先定下端口用 8080，两分钟后接着部署")
			first := nextDispatch(t, cmds)
			if _, refused := calls(t, h, first, "alex_extension_list", map[string]any{}); (refused == "") != (name != "飞书") {
				t.Fatalf("%s: %q", name, refused)
			}
			asks(t, h, first, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "接着部署"})
			finishReply(t, h, first)
			setTestNow(h, h.now().Add(3*time.Minute))
			h.tickControls(t.Context())
			woken := nextDispatch(t, cmds)
			if woken.SessionID != first.SessionID || woken.ResumeRef != "native-"+string(first.SessionID) {
				t.Fatalf("woke up in %s resuming %q, not in %s", woken.SessionID, woken.ResumeRef, first.SessionID)
			}
			if !strings.Contains(first.PrefixBlock, "回答一律用中文") || woken.PrefixBlock != first.PrefixBlock {
				t.Fatalf("%q\nis not\n%q", woken.PrefixBlock, first.PrefixBlock)
			}
			// What he connected can send things out. Only he sends them.
			if _, refused := calls(t, h, woken, "alex_extension_list", map[string]any{}); refused == "" {
				t.Fatal("a step that nobody watches can use what he connected")
			}
			if turn, err := h.store.SpokenTurn(t.Context(), woken.SessionID); err != nil || turn.Entry != "" {
				t.Fatalf("taken for his word: %+v %v", turn, err)
			}
			finishReply(t, h, woken)
			// Nor does his next sentence there begin all over again.
			tell(t, h, res.ThreadID, "端口是多少")
			if next := nextDispatch(t, cmds); next.SessionID != first.SessionID {
				t.Fatalf("%s goes on in %s", first.SessionID, next.SessionID)
			}
		})
	}
}
