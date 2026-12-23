package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
		HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), Harnesses: []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}, {Harness: domain.HarnessCC, Status: "ready"}, {Harness: domain.HarnessCodex, Status: "ready"}},
		Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: adapter.NewFakeAdapter(""), domain.HarnessCC: adapter.NewFakeAdapter(""), domain.HarnessCodex: adapter.NewFakeAdapter("")}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close(context.WithoutCancel(t.Context())) }()
	go func() { _ = d.Run(t.Context()) }()
	if err := d.WaitConnected(t.Context()); err != nil {
		t.Fatal(err)
	}

	const said = "这啥意思 [FAKE:TITLE:报税退回的原因]"
	on := domain.HarnessFake
	named := func(th domain.Thread, words ...string) string {
		t.Helper()
		if th.Title == "" {
			th.Title = titleFrom(words[0])
		}
		th, err := h.store.CreateThread(t.Context(), th)
		if err != nil {
			t.Fatal(err)
		}
		for i, text := range words {
			m := domain.Message{ThreadID: th.ID, SenderType: []string{"user", "assistant"}[i%2], Direction: "inbound", Content: text}
			if _, err := h.store.AppendMessage(t.Context(), m); err != nil {
				t.Fatal(err)
			}
		}
		nameThread(t.Context(), h, th.ID, on)
		if th, err = h.store.GetThread(t.Context(), th.ID); err != nil {
			t.Fatal(err)
		}
		return th.Title
	}

	cc, codex, fake := domain.ModelCandidate{Harness: domain.HarnessCC}, domain.ModelCandidate{Harness: domain.HarnessCodex}, domain.ModelCandidate{Harness: domain.HarnessFake}
	gone := fake
	gone.AllowedNodeIDs = []domain.NodeID{"nod_gone"}
	for _, c := range []struct {
		why   string
		on    domain.HarnessKind
		fast  []domain.ModelCandidate // none: as it came
		named bool
	}{
		{"Claude names what Claude heard", domain.HarnessCC, nil, true},
		{"nobody picked Claude to hear what Codex heard", domain.HarnessCodex, nil, false},
		{"he put Claude into this tier", domain.HarnessCodex, []domain.ModelCandidate{cc, codex}, true},
		{"Codex costs too much for a title", domain.HarnessCodex, []domain.ModelCandidate{codex}, false},
		{"it is passed over, not asked first", domain.HarnessFake, []domain.ModelCandidate{codex, fake}, true},
		{"nobody knows what Pi costs", domain.HarnessPi, []domain.ModelCandidate{{Harness: domain.HarnessPi}}, false},
		{"one without a device costs nothing", domain.HarnessFake, []domain.ModelCandidate{gone, fake}, true},
	} {
		if c.fast != nil {
			if _, err := h.UpdateModelTier(t.Context(), "fast", domain.ModelTier{Candidates: c.fast}); err != nil {
				t.Fatal(err)
			}
		}
		on = c.on
		if got := named(domain.Thread{}, said, "税号填错了。"); (got == "报税退回的原因") != c.named || !c.named && got != titleFrom(said) {
			t.Errorf("%s, yet it is called %q", c.why, got)
		}
	}
	on = domain.HarnessFake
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
	nameThread(t.Context(), h, th.ID, on)
	if th, _ = h.store.GetThread(t.Context(), th.ID); th.Title != "发票抬头重开" {
		t.Fatalf("called %q", th.Title)
	}
	if _, err := h.HandleFeishuRecall(t.Context(), "om_1"); err != nil {
		t.Fatal(err)
	}
	if th, _ = h.store.GetThread(t.Context(), th.ID); th.Title == "发票抬头重开" {
		t.Fatal("still called after words that were taken back")
	}
	var kept int
	if err := h.store.Reader().QueryRowContext(t.Context(), `SELECT count(*) FROM system_state WHERE value LIKE '%发票抬头重开%'`).Scan(&kept); err != nil || kept > 0 {
		t.Fatalf("kept %d times, %v", kept, err)
	}
	for what, got := range map[string]string{
		"a title he gave":         named(domain.Thread{Title: "今年的税"}, said, "税号填错了。"),
		"a mission's":             named(domain.Thread{Title: said, MissionID: "mis_tax"}, said, "税号填错了。"),
		"one without an answer":   named(domain.Thread{Title: said}, said),
		"one that went on":        named(domain.Thread{Title: said}, said, "税号填错了。", "那怎么改"),
		"one with a useless name": named(domain.Thread{Title: "你好"}, "你好", "你好，要做什么？"),
	} {
		if want := map[string]string{"a title he gave": "今年的税", "one with a useless name": "你好"}[what]; got != want && (want != "" || got != said) {
			t.Errorf("%s became %q", what, got)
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
