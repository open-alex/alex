package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// ask is the owner writing to a bot. It answers what reached the model.
func (p *profilePage) ask(cmds <-chan protocol.DispatchCommandParams, app, id, words string) protocol.DispatchCommandParams {
	p.t.Helper()
	p.town.says(p.t, app, id, "ou_me_"+strings.TrimPrefix(app, "cli_"), "p2p", words)
	cmd := nextDispatch(p.t, cmds)
	waitForCondition(p.t, 5*time.Second, func() bool { return p.h.feishuLive.running(cmd.SessionID) != nil }, "his message to be under way")
	return cmd
}

// onPage goes on with a conversation on the page.
func (p *profilePage) onPage(thread domain.ThreadID, words string) SendResult {
	p.t.Helper()
	return speak(p.t, p.h, "/api/v1/chat/send", map[string]string{"thread_id": string(thread), "prompt": words}, viaLocal)
}

func goesOn(t *testing.T, cmd, first protocol.DispatchCommandParams, voice string) {
	t.Helper()
	if cmd.ThreadID != first.ThreadID || cmd.SessionID != first.SessionID || cmd.ResumeRef != "native-"+string(first.SessionID) {
		t.Fatalf("forgot what was said: %s after %s, %q for %q", cmd.SessionID, first.SessionID, cmd.ResumeRef, cmd.UserPrompt)
	}
	if !strings.Contains(cmd.PrefixBlock, voice) {
		t.Fatalf("talks another way: %s", cmd.PrefixBlock)
	}
}

// He asks a second bot, goes on at his desk and then on the phone again.
func TestATalkWithASecondBotGoesOnWhereverHeIs(t *testing.T) {
	cmds := make(chan protocol.DispatchCommandParams, 4)
	p := newProfilePage(t, cmds)
	id := p.create("支付答疑")
	app := p.scan(id)
	p.waits("支付答疑", botConnected)
	first := p.ask(cmds, app, "om_1", "退款多久到账")
	finishReply(t, p.h, first)
	p.onPage(first.ThreadID, "周末算吗")
	next := nextDispatch(t, cmds)
	goesOn(t, next, first, "支付答疑的口气")
	if res := p.onPage(first.ThreadID, "国庆呢"); !res.Steered || res.SessionID != first.SessionID {
		t.Fatalf("what he adds meanwhile does not reach the same talk: %+v", res)
	}
	finishReply(t, p.h, next)
	next = p.ask(cmds, app, "om_2", "春节呢")
	goesOn(t, next, first, "支付答疑的口气")
}
