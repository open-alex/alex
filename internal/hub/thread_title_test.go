package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestConversationIsNamedAfterItsFirstAnswer(t *testing.T) {
	h := newTestHub(t)
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: "nod_mac", Name: "mac", AuthTokenHash: store.HashToken("t"), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	defer srv.Close()
	d, err := node.NewDaemon(t.Context(), node.DaemonConfig{NodeID: "nod_mac", NodeName: "mac", NodeDir: t.TempDir(), BearerToken: "t",
		HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), Harnesses: []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}, {Harness: domain.HarnessCC, Status: "ready"}, {Harness: domain.HarnessCodex, Status: "ready"}, {Harness: domain.HarnessPi, Status: "ready"}},
		Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: adapter.NewFakeAdapter(""), domain.HarnessCC: adapter.NewFakeAdapter(""), domain.HarnessCodex: adapter.NewFakeAdapter(""), domain.HarnessPi: adapter.NewFakeAdapter("")}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.WithoutCancel(t.Context())) }()
	go func() { _ = d.Run(t.Context()) }()
	if err := d.WaitConnected(t.Context()); err != nil {
		t.Fatal(err)
	}

	const said = "这啥意思 [FAKE:TITLE:报税退回的原因]"
	named := func(th domain.Thread, words ...string) string {
		t.Helper()
		if th.Title == "" {
			th.Title = titleFrom(words[0])
		}
		th, err := h.store.CreateThread(t.Context(), th)
		if err != nil {
			t.Fatal(err)
		}
		// In turns: his words, then the answer after which the title is looked for.
		// Without an answer, that turn failed or was still going on. Without words,
		// Alex went on by itself.
		for i, text := range words {
			if text == "" {
				continue
			}
			m := domain.Message{ThreadID: th.ID, SenderType: []string{"user", "assistant"}[i%2], Direction: "inbound", Content: text}
			if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
				t.Fatal(err)
			}
			if i%2 == 1 {
				nameThread(t.Context(), h, th.ID)
			}
		}
		if th, err = h.store.GetThread(t.Context(), th.ID); err != nil {
			t.Fatal(err)
		}
		return th.Title
	}

	asked := func() (n int) {
		t.Helper()
		if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT count(*) FROM usage_events WHERE session_id=? AND input_tokens>0`, titleKey).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	codex, fake := domain.ModelCandidate{Harness: domain.HarnessCodex}, domain.ModelCandidate{Harness: domain.HarnessFake}
	gone := fake
	gone.AllowedNodeIDs = []domain.NodeID{"nod_gone"}
	for _, c := range []struct {
		why   string
		fast  []domain.ModelCandidate // none: as it came
		named bool
	}{
		{"the tier has someone for it as it comes", nil, true},
		{"Codex costs too much for a title", []domain.ModelCandidate{codex}, false},
		{"it is passed over, not asked first", []domain.ModelCandidate{codex, fake}, true},
		{"nobody knows what Pi costs", []domain.ModelCandidate{{Harness: domain.HarnessPi}}, false},
		{"one without a device costs nothing", []domain.ModelCandidate{gone, fake}, true},
	} {
		if c.fast != nil {
			if _, err := h.UpdateModelTier(t.Context(), "fast", domain.ModelTier{Candidates: c.fast}); err != nil {
				t.Fatal(err)
			}
		}
		before := asked()
		if got := named(domain.Thread{}, said, "税号填错了。"); (got == "报税退回的原因") != c.named || !c.named && got != titleFrom(said) {
			t.Errorf("%s, yet it is called %q", c.why, got)
		}
		if n := asked() - before; (n == 1) != c.named || n > 1 {
			t.Errorf("%s, yet %d questions are on record", c.why, n)
		}
	}
	const fails = "[FAKE:429]"
	for _, c := range []struct {
		why   string
		words []string
		want  string
		asked int
	}{
		{"it is about nothing until he comes to it", []string{"在吗", "在。", said, "税号填错了。"}, "报税退回的原因", 2},
		{"he went on before the first answer", []string{"在吗", "", said, "税号填错了。"}, "报税退回的原因", 1},
		{"it has its title", []string{said, "税号填错了。", "那怎么改", "重新填一次。"}, "报税退回的原因", 1},
		{"three questions are enough", []string{"在吗", "在。", "", "还在。", "", "一直在。", said, "税号填错了。"}, "在吗", 3},
		{"a question that failed is one of them", []string{fails, "在。", "", "还在。", "", "一直在。", said, "税号填错了。"}, fails, 3},
		{"the third thing he says may be what it is about", []string{"在吗", "", "忙吗", "", said, "税号填错了。"}, "报税退回的原因", 1},
		{"more of what he said is not sent anywhere for a title", []string{"在吗", "", "忙吗", "", "那好", "", said, "税号填错了。"}, "在吗", 0},
	} {
		before := asked()
		if got := named(domain.Thread{}, c.words...); got != c.want {
			t.Errorf("%s, yet it is called %q", c.why, got)
		}
		if n := asked() - before; n != c.asked {
			t.Errorf("%s, yet %d questions were asked", c.why, n)
		}
	}
	// The same turn may end twice, as after a restart.
	idle, err := h.store.CreateThread(t.Context(), domain.Thread{Title: "在吗"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []domain.Message{{SenderType: "user", Content: "在吗"}, {SenderType: "assistant", Content: "在。"}} {
		m.ThreadID, m.Direction = idle.ID, "inbound"
		if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	before := asked()
	nameThread(t.Context(), h, idle.ID)
	nameThread(t.Context(), h, idle.ID)
	if n := asked() - before; n != 1 {
		t.Errorf("asked %d times about the same words", n)
	}
	// What he takes back is not to live on in a name made of it.
	const back = "这张不对 [FAKE:TITLE:发票抬头重开]"
	th, err := h.store.CreateThread(t.Context(), domain.Thread{Title: titleFrom(back)})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []domain.Message{{SenderType: "user", Direction: "inbound", Content: back, ExternalMsgID: "om_1"}, {SenderType: "assistant", Direction: "outbound", Content: "抬头少了两个字。"}} {
		m.ThreadID = th.ID
		if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	nameThread(t.Context(), h, th.ID)
	if th, _ = h.store.GetThread(t.Context(), th.ID); th.Title != "发票抬头重开" {
		t.Fatalf("called %q", th.Title)
	}
	if _, err := h.HandleFeishuRecall(t.Context(), "om_1"); err != nil {
		t.Fatal(err)
	}
	if th, _ = h.store.GetThread(t.Context(), th.ID); th.Title == "发票抬头重开" {
		t.Fatal("still called after words that were taken back")
	}
	// Nor in one made of the answer to them.
	if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: idle.ID, SenderType: "user", Direction: "inbound", Content: "税号是 110 [FAKE:TITLE:税号 110]", ExternalMsgID: "om_2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.HandleFeishuRecall(t.Context(), "om_2"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: idle.ID, SenderType: "assistant", Direction: "outbound", Content: "110 是对的。"}); err != nil {
		t.Fatal(err)
	}
	before = asked()
	if nameThread(t.Context(), h, idle.ID); asked() != before {
		t.Error("asked for a title after words that were taken back")
	}
	var kept int
	if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT count(*) FROM system_state WHERE value LIKE '%发票抬头重开%'`).Scan(&kept); err != nil || kept > 0 {
		t.Fatalf("kept %d times, %v", kept, err)
	}
	before = asked()
	for what, got := range map[string]string{
		"a title he gave":       named(domain.Thread{Title: "今年的税"}, said, "税号填错了。"),
		"a mission's":           named(domain.Thread{Title: said, MissionID: "mis_tax"}, said, "税号填错了。"),
		"one without an answer": named(domain.Thread{Title: said}, said),
	} {
		if want := map[string]string{"a title he gave": "今年的税"}[what]; got != want && (want != "" || got != said) {
			t.Errorf("%s became %q", what, got)
		}
	}
	if n := asked() - before; n != 0 {
		t.Errorf("%d questions for titles nobody wants", n)
	}
}

// He pastes a log and asks at the end of it. What is asked must reach whoever
// makes the title, whichever of his sentences it stands in. The name of a file
// must not, for it tells more than a title needs.
func TestTitleIsAskedForWithWhatHeAsks(t *testing.T) {
	log := strings.Repeat("2026-12-24 10:00:01 INFO worker 7 heartbeat ok, queue=0, lag=0ms\n", 60)
	const asks = "为什么发票导出总是超时"
	for name, said := range map[string][]string{
		"at the end of the only one": {log + asks},
		"at the start of it":         {asks + "\n" + log},
		"after two logs":             {log, log, asks},
		"between two logs":           {log, log + asks, log},
	} {
		t.Run(name, func(t *testing.T) {
			h, old := ownerDesk(t)
			old.drop()
			mac := newStopDevice(t, h, "study", func(d *stopDevice, _ *domain.Node) { d.repos = []protocol.RepositoryIdentity{} })
			th, err := h.store.CreateThread(t.Context(), domain.Thread{Title: titleFrom(said[0])})
			if err != nil {
				t.Fatal(err)
			}
			for _, words := range said {
				m := domain.Message{ThreadID: th.ID, SenderType: "user", Direction: "inbound", Content: words, Attachments: []domain.MessageAttachment{{ID: "ast_1", Name: "张三 体检.pdf"}}}
				if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
					t.Fatal(err)
				}
				// Another executor went on with it.
				m.SenderID, m.Attachments = "handoff", nil
				if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: th.ID, SenderType: "assistant", Direction: "outbound", Content: "看过了。"}); err != nil {
				t.Fatal(err)
			}
			go nameThread(t.Context(), h, th.ID)
			var p protocol.AskOnceParams
			mac.wait(protocol.MethodAskOnce, 1, &p)
			if !strings.Contains(p.Prompt, asks) {
				t.Errorf("not told what he asks:\n%s", p.Prompt)
			}
			if n := len([]rune(p.Prompt)); n > 4000 {
				t.Errorf("%d characters", n)
			}
			if strings.Contains(p.Prompt, "体检") {
				t.Error("told the name of a file")
			}
		})
	}
}

// What was said in a group is not sent anywhere for the sake of a title, neither
// from there nor when the owner goes on with it on the page.
func TestOnlyTheOwnersOwnConversationsAskForATitle(t *testing.T) {
	h, old := ownerDesk(t)
	old.drop()
	mac := newStopDevice(t, h, "study", func(d *stopDevice, _ *domain.Node) { d.repos = []protocol.RepositoryIdentity{} })
	openFeishuGroup(t, h, "oc_ops")
	inbound := func(chat, kind string) SendResult {
		res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_" + chat, MsgType: "text", Text: "税单怎么退回来了", ChatID: chat, ChatType: kind,
			IsMention: true, SenderID: "ou_owner", ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	n := 0
	asks := func(where string, res SendResult, want bool) {
		t.Helper()
		before := mac.count(protocol.MethodAskOnce)
		if _, err := h.store.AppendMessage(t.Context(), domain.Message{ThreadID: res.ThreadID, SenderType: "assistant", Direction: "outbound", Content: "看过了。"}); err != nil {
			t.Fatal(err)
		}
		n++
		if cmd := mac.rest(n); cmd.ThreadID != res.ThreadID {
			t.Fatalf("%s: %+v", where, res)
		}
		if want {
			waitForCondition(t, 3*time.Second, func() bool { return mac.count(protocol.MethodAskOnce) == before+1 }, "a title for what he said "+where)
			return
		}
		time.Sleep(100 * time.Millisecond)
		if mac.count(protocol.MethodAskOnce) != before {
			t.Errorf("asked %s", where)
		}
	}
	asks("on the page", chat(t, h, "税单怎么退回来了", nil), true)
	asks("in Feishu", inbound("oc_dm", "p2p"), true)
	group := inbound("oc_ops", "group")
	asks("in a group", group, false)
	asks("on the page, in the group's conversation", chat(t, h, "那怎么改", map[string]string{"thread_id": string(group.ThreadID)}), false)
}

// An executor that thinks past its time has spent as much as one that answers.
func TestQuestionWithoutAReplyIsOnRecord(t *testing.T) {
	h, old := ownerDesk(t)
	old.drop()
	newStopDevice(t, h, "study", func(d *stopDevice, _ *domain.Node) { d.repos, d.silent = []protocol.RepositoryIdentity{}, true })
	c := ClassifierCandidate{ModelCandidate: domain.ModelCandidate{Harness: domain.HarnessCC, Model: "small"}}
	for node, want := range map[domain.NodeID]int64{"nod_study": 1500, "nod_mac": 0} {
		purpose := domain.SessionID("for-" + node)
		if _, err := askExecutor(t.Context(), h, node, c, purpose, "税单怎么退回来了", 50*time.Millisecond); err == nil {
			t.Fatal("no answer, no error")
		}
		var spent int64
		if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT COALESCE(sum(input_tokens),0) FROM usage_events WHERE session_id=? AND model='small'`, string(purpose)).Scan(&spent); err != nil || spent < want || want == 0 && spent != 0 {
			t.Errorf("%s: %d on record, %v", node, spent, err)
		}
	}
}

func TestReadTitle(t *testing.T) {
	for reply, want := range map[string]string{
		`{"title":"报税退回的原因"}`:                            "报税退回的原因",
		"好的\n```json\n{\"title\": \" 周报 [初稿]\\n\"}\n```": "周报 ［初稿］",
		"报税退回的原因":                                        "",
		`{"title":""}`:                                   "",
		`{"title":`:                                      "",
		`} {`:                                            "",
		`{"title":"` + strings.Repeat("长", 49) + `"}`: "",
	} {
		if got := readTitle(reply); got != want {
			t.Errorf("%q: %q", reply, got)
		}
	}
}
