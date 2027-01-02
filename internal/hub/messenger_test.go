package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// Two apps number their conversations, people and messages alike. What is said in
// one is no part of the other, and one goes on when the other is stopped.
func TestTwoAppsSideBySide(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	if h.vault == nil {
		h.vault, _ = store.NewVault(h.store, make([]byte, 32))
	}
	at := time.Now().Truncate(time.Second)
	h.nowFn = func() time.Time { return at }
	var prompts []string
	newStopDevice(t, h, "reader", func(d *stopDevice, _ *domain.Node) {
		d.version, d.runs = "test", []domain.HarnessKind{domain.HarnessCC}
		d.answer = func(m protocol.WireMessage) any {
			if m.Method != protocol.MethodAskOnce {
				return nil
			}
			var q protocol.AskOnceParams
			_ = json.Unmarshal(m.Params, &q)
			prompts = append(prompts, q.Prompt)
			return protocol.AskOnceResult{Text: `{"matters":[{"title":"找他","need":true,"messages":[1],"replies":[{"text":"好"}]}]}`}
		}
	})
	slack := larkarchive.App{ID: "slack", Name: "Slack", Open: "https://slack.test/c/{chat}", Marks: []string{larkarchive.MarkToMe}}
	both := []store.PersonalSource{
		{ID: "one", Epoch: "e", Enabled: true, Days: 7, Updated: at.UnixMilli(), Binding: larkarchive.Binding{Provider: "larkagentx", Pin: "p", Tenant: "t", Account: "me", LiveOnly: true}},
		{ID: "two", Epoch: "e", Enabled: true, Days: 7, Updated: at.UnixMilli(), App: slack, Binding: larkarchive.Binding{Provider: "messages", Pin: "p", Tenant: "t", Account: "me", LiveOnly: true}},
	}
	if both[0].SameAccount(both[1]) {
		t.Fatal("one account of two apps")
	}
	now := func(id string) store.PersonalSource {
		t.Helper()
		l, e := h.vault.PersonalSources(ctx)
		if e != nil {
			t.Fatal(e)
		}
		for _, s := range l {
			if s.ID == id {
				return s
			}
		}
		t.Fatal("no source", id)
		return store.PersonalSource{}
	}
	act := func(q archiveRequest) (archiveView, error) { return personalAction(ctx, h, q) }
	for _, s := range both {
		if e := h.vault.SavePersonal(ctx, s, nil, at); e != nil {
			t.Fatal(e)
		}
	}
	// A source that cannot tell who wrote to him alone is not asked for that.
	if _, e := act(archiveRequest{Action: "watch", ID: "two", Watch: store.PersonalWatch{At: true, Direct: true}}); e == nil {
		t.Fatal("watches what it cannot tell")
	}
	for id, w := range map[string]store.PersonalWatch{"one": {At: true, Direct: true}, "two": {At: true}} {
		if _, e := act(archiveRequest{Action: "watch", ID: id, Watch: w}); e != nil {
			t.Fatal(e)
		}
	}
	say := func(id, number, text string) {
		t.Helper()
		r := larkarchive.Record{ID: number, At: at.UnixMilli(), Kind: "message", Chat: "c1", Sender: "u1", Text: text, Incoming: true, ToMe: true}
		if e := h.vault.SavePersonal(ctx, now(id), []larkarchive.Record{r}, at); e != nil {
			t.Fatal(e)
		}
	}
	names := []larkarchive.Name{{Kind: "chat", ID: "c1", Name: "群", Open: "n1"}}
	say("one", "1", "said in Feishu")
	say("two", "1", "said in Slack")
	for _, s := range both {
		if e := h.vault.SavePersonalNames(ctx, now(s.ID), names, names, at); e != nil {
			t.Fatal(e)
		}
	}
	read := func() {
		at = at.Add(time.Minute)
		for _, s := range both {
			for readWatched(ctx, h, now(s.ID)) {
			}
		}
	}
	read()
	if len(prompts) != 2 || !strings.Contains(prompts[0], "飞书里的消息") || strings.Contains(prompts[0], "said in Slack") || !strings.Contains(prompts[1], "Slack里的消息") || strings.Contains(prompts[1], "said in Feishu") {
		t.Fatal(prompts)
	}
	matters := func() map[string]matterView {
		t.Helper()
		v, e := act(archiveRequest{Action: "matters"})
		if e != nil {
			t.Fatal(e)
		}
		out := map[string]matterView{}
		for _, m := range v.Matters {
			out[m.Source+" "+m.Messages[len(m.Messages)-1].Text] = m
		}
		return out
	}
	got := matters()
	a, b := got["one said in Feishu"], got["two said in Slack"]
	if len(got) != 2 || a.App.ID != "feishu" || a.App.Name != "飞书" || a.Link != "https://applink.feishu.cn/client/chat/open?openChatId=n1" || b.App.Name != "Slack" || b.Link != "https://slack.test/c/n1" {
		t.Fatalf("%+v", got)
	}
	// Put away in the one it was asked for, and not in the other.
	if _, e := act(archiveRequest{Action: "matter-done", ID: "one", MatterID: b.ID}); e == nil {
		t.Fatal("put away over the other app")
	}
	if _, e := act(archiveRequest{Action: "pause", ID: "one"}); e != nil {
		t.Fatal(e)
	}
	say("two", "2", "and again")
	read()
	if got = matters(); len(prompts) != 3 || !strings.Contains(prompts[2], "and again") || strings.Contains(prompts[2], "said in Feishu") || got["one said in Feishu"].App.ID != "feishu" {
		t.Fatalf("one stopped the other: %d %+v", len(prompts), got)
	}
}
