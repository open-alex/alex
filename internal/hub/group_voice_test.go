package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestVoiceChoiceAtAdmissionAndDelivery(t *testing.T) {
	g := newGroupTown(t, repeats)
	ctx := t.Context()
	g.under(g.ask(saying{text: "发布"}))
	group := g.groups().Groups[0]
	group.bot = strings.TrimPrefix(group.Connection, "bot:")
	choice := voiceChoice{Profile: g.id, Chat: group.Chat, Mode: "only", Connection: group.Connection}
	g.posts("voice", choice)
	if !maySpeak(ctx, g.h, group.bot, group.Chat) || maySpeak(ctx, g.h, "", group.Chat) || maySpeak(ctx, g.h, "someone", group.Chat) {
		t.Fatal("voice leak")
	}
	choice.Mode = "silent"
	g.posts("voice", choice)
	if v := g.groups().Groups[0]; v.Voice != "silent" {
		t.Fatal(v)
	}
	at := feishu.GroupPlace{Bot: group.bot, Chat: group.Chat}
	if _, e := postAsBot(ctx, g.h, nil, at, decide.Hello(), "", "test", group.Connection); e == nil || !strings.Contains(e.Error(), "身份") {
		t.Fatal(e)
	}
	if maySpeak(ctx, g.h, group.bot, group.Chat) {
		t.Fatal("muted bot spoke")
	}
	choice.Mode = "auto"
	choice.Connection = "stale"
	if e := chooseVoice(ctx, g.h, choice); e == nil {
		t.Fatal("stale binding")
	}
}

func TestPersonalWebArchiveOnly(t *testing.T) {
	d := reviewableMission(t)
	h, ctx := d.h, t.Context()
	if h.vault == nil {
		var err error
		h.vault, err = store.NewVault(h.store, make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
	}
	source := store.PersonalSource{ID: "s", Binding: larkarchive.Binding{Account: "me", Pin: "p"}, Days: 30}
	record := larkarchive.Record{Kind: "message", ID: "1", Chat: "private", Text: "仅个人检索的彩排计划", At: h.now().UnixMilli()}
	if e := h.vault.SavePersonal(ctx, source, []larkarchive.Record{record}, h.now()); e != nil {
		t.Fatal(e)
	}
	const url = "/api/v1/channels/feishu/personal"
	action := func(op string) map[string]string { return map[string]string{"Action": op, "ID": "s"} }
	if w := webCall(t, h, "POST", url, action("search"), noOwner); w.Code == 200 || strings.Contains(w.Body.String(), record.Text) {
		t.Fatal("visible to outsider")
	}
	if w := webCall(t, h, "POST", url, action("search"), viaDomain); w.Code != 200 || !strings.Contains(w.Body.String(), record.Text) {
		t.Fatal(w.Code, w.Body)
	}
	n := 1
	check := func(owner, want bool) {
		t.Helper()
		via := noOwner
		if owner {
			via = viaDomain
		}
		speak(t, h, "/api/v1/chat/send", map[string]string{"harness": "cc", "prompt": "查一下我的安排"}, via)
		n++
		cmd := d.mac.dispatched(n)
		d.mac.works(cmd, "im-"+cmd.CommandID)
		res, why := calls(t, h, cmd, "alex_im_search", map[string]any{"personal_archive": true, "query": "彩排"})
		b, _ := json.Marshal(res)
		if strings.Contains(string(b), record.Text) != want {
			t.Fatalf("%v %s %s", owner, why, b)
		}
		d.mac.answers(cmd, "已查")
		settled(t, h, cmd.ThreadID)
	}
	check(true, false)
	for _, op := range []string{"allow", "deny"} {
		if w := webCall(t, h, "POST", url, action(op), viaDomain); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		check(true, op == "allow")
		check(false, false)
	}
}

func TestPersonalDraftToOneNamedBot(t *testing.T) {
	g := newGroupTown(t, repeats)
	ctx, h := t.Context(), g.h
	g.under(g.ask(saying{text: "发布"}))
	group := g.groups().Groups[0]
	choice := voiceChoice{Profile: g.id, Chat: group.Chat, Mode: "only", Connection: group.Connection}
	g.posts("voice", choice)
	if h.vault == nil {
		t.Fatal("no vault")
	}
	s := store.PersonalSource{ID: "source", Binding: larkarchive.Binding{Pin: "p", Account: "me"}, Agent: true, Enabled: true, Days: 30}
	msg := larkarchive.Record{Kind: "message", ID: "m", Chat: "private", Text: "private evidence", At: h.now().UnixMilli()}
	if e := h.vault.SavePersonal(ctx, s, []larkarchive.Record{msg}, h.now()); e != nil {
		t.Fatal(e)
	}
	s.Version++
	read := func() store.PersonalRecord {
		t.Helper()
		list, e := h.vault.PersonalSearch(ctx, s, "", h.now())
		if e != nil || len(list) != 1 {
			t.Fatal(e)
		}
		return list[0]
	}
	r := read()
	r.Draft = "private suggestion"
	if e := h.vault.PersonalTask(ctx, s, r, "", "draft"); e != nil {
		t.Fatal(e)
	}
	q := archiveRequest{Action: "stage", Key: r.Key, Chat: group.Chat, Connection: group.Connection, Summary: "已安排明天复核"}
	if e := handoffPersonal(ctx, h, s, q); e != nil {
		t.Fatal(e)
	}
	r = read()
	if r.Task != "staged" || len(g.saidTo(group.Chat)) != 0 {
		t.Fatal("premature delivery")
	}
	q.Transfer = r.Transfer.ID
	q.Action = "confirm"
	choice.Mode = "silent"
	g.posts("voice", choice)
	if e := handoffPersonal(ctx, h, s, q); e == nil {
		t.Fatal("changed target allowed")
	}
	choice.Mode = "only"
	g.posts("voice", choice)
	if e := handoffPersonal(ctx, h, s, q); e == nil {
		t.Fatal("a voice change did not invalidate preview")
	}
	q.Action = "cancel"
	if e := handoffPersonal(ctx, h, s, q); e != nil {
		t.Fatal(e)
	}
	q.Action = "stage"
	if e := handoffPersonal(ctx, h, s, q); e != nil {
		t.Fatal(e)
	}
	q.Transfer = read().Transfer.ID
	q.Action = "confirm"
	q.Summary = "unapproved change"
	if e := handoffPersonal(ctx, h, s, q); e != nil {
		t.Fatal(e)
	}
	if e := handoffPersonal(ctx, h, s, q); e == nil {
		t.Fatal("approval reused")
	}
	posts := g.saidTo(group.Chat)
	if len(posts) != 1 || !strings.Contains(posts[0], r.Transfer.Summary) || strings.Contains(posts[0], "private") || strings.Contains(posts[0], q.Summary) || read().Task != "sent" {
		t.Fatal(posts)
	}
}

func TestVoiceNeedsPlatformEvidence(t *testing.T) {
	ev := FeishuInboundEvent{tenant: "tenant", MessageID: "om_question", ChatID: "oc_room"}
	first := sharedMessage(ev)
	if first == "" {
		t.Fatal("no shared key")
	}
	ev.tenant = "different"
	if sharedMessage(ev) == first {
		t.Fatal("cross-tenant claim")
	}
	ev.tenant = ""
	if sharedMessage(ev) != "" {
		t.Fatal("unverified tenant")
	}
}

// Two bots and the owner's own account sit in one group and all hear the same
// question. One bot answers it. What his account hears becomes a matter for him
// alone, whoever may speak there, and is never said in the group.
func TestOneVoiceWhereHisAccountListensToo(t *testing.T) {
	g := newGroupTown(t, repeats)
	h, ctx := g.h, t.Context()
	first := g.app
	id := g.create("值班答疑")
	second := g.scan(id)
	g.waits("值班答疑", feishu.BotConnected)
	waitForCondition(t, 10*time.Second, func() bool { return g.town.connected(second) }, "the second bot to be connected")
	newStopDevice(t, h, "reader", func(d *stopDevice, _ *domain.Node) {
		d.version, d.runs = "test", []domain.HarnessKind{domain.HarnessFake}
		d.answer = func(m protocol.WireMessage) any {
			if m.Method != protocol.MethodAskOnce {
				return nil
			}
			return protocol.AskOnceResult{Text: `{"matters":[{"title":"问发布窗口","need":true,"messages":[1],"replies":[{"text":"私下的建议"}]}]}`}
		}
	})
	if w := webCall(t, h, "PUT", "/api/v1/tiers/"+draftTier, map[string]any{"candidates": []map[string]any{{"harness": "fake"}}}, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	at := h.now()
	s := store.PersonalSource{ID: "his", Epoch: "e", Enabled: true, Days: 7, Updated: at.UnixMilli(), Binding: larkarchive.Binding{Pin: "p", Account: "me", LiveOnly: true},
		Watch: store.PersonalWatch{At: true, Since: at.Add(-time.Minute).UnixMilli()}}
	if e := h.vault.SavePersonal(ctx, s, nil, at); e != nil {
		t.Fatal(e)
	}
	his := func() store.PersonalSource {
		t.Helper()
		l, e := h.vault.PersonalSources(ctx)
		if e != nil || len(l) != 1 {
			t.Fatal(l, e)
		}
		return l[0]
	}
	// His account numbers the group and the message in its own way.
	hears := func(n, text string) {
		t.Helper()
		r := larkarchive.Record{ID: n, At: h.now().Add(-30 * time.Second).UnixMilli(), Kind: "message", Chat: "7001", Sender: "zhou", Text: text, Incoming: true, ToMe: true}
		if e := h.vault.SavePersonal(ctx, his(), []larkarchive.Record{r}, h.now()); e != nil {
			t.Fatal(e)
		}
		if !readWatched(ctx, h, his()) {
			t.Fatal("his account's message was not read")
		}
	}
	both := func(text string) string {
		g.app = first
		q := g.ask(saying{text: text})
		g.app = second
		g.ask(saying{id: q, text: text})
		return q
	}
	answers := func() (n int) {
		for _, p := range g.mock.posted() {
			if strings.Contains(p.text, "私下的建议") || strings.Contains(p.text, "问发布窗口") {
				t.Fatalf("what is for him alone was said: %+v", p)
			}
			if strings.Contains(p.text, "答：") {
				n++
			}
		}
		return n
	}
	waiting := func() int {
		t.Helper()
		l, e := h.vault.PersonalMatters(ctx, his(), true, h.now())
		if e != nil {
			t.Fatal(e)
		}
		return len(l)
	}

	q := both("几点发布")
	hears("1", "几点发布")
	g.under(q)
	g.quiet()
	if n := answers(); n != 1 || waiting() != 1 {
		t.Fatalf("%d answers in the group, %d matters for him", n, waiting())
	}

	// He picks the second one. It alone answers, whoever heard it first.
	var chosen groupView
	for _, v := range g.groups().Groups {
		if v.Profile == id {
			chosen = v
		}
	}
	g.posts("voice", voiceChoice{Profile: id, Chat: chosen.Chat, Mode: "only", Connection: chosen.Connection})
	q = both("发布要多久")
	hears("2", "发布要多久")
	g.under(q)
	g.quiet()
	if n := answers(); n != 2 || waiting() != 2 {
		t.Fatalf("%d answers in the group, %d matters for him", n, waiting())
	}
	for _, p := range g.mock.posted() {
		if p.under == q && p.app != second {
			t.Fatalf("another one answered: %+v", p)
		}
	}

	// Nobody is to speak there. He still learns of it, and the group hears nothing.
	g.posts("voice", voiceChoice{Profile: id, Chat: chosen.Chat, Mode: "silent", Connection: chosen.Connection})
	both("谁来发布")
	hears("3", "谁来发布")
	g.quiet()
	if n := answers(); n != 2 || waiting() != 3 {
		t.Fatalf("%d answers in the group, %d matters for him", n, waiting())
	}
}
