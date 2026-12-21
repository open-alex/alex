package hub

import (
	"github.com/open-alex/alex/internal/domain"
	"strings"
	"testing"
	"time"
)

func TestGeneratedProfileSources(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	ag, per, e := h.EnsureDefaults(ctx)
	if e != nil {
		t.Fatal(e)
	}
	web, e := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "main", AgentID: ag.ID, PersonaID: per.ID})
	if e != nil {
		t.Fatal(e)
	}
	th, e := h.store.CreateThread(ctx, domain.Thread{AgentID: ag.ID, ChatID: web.ID, PersonaID: per.ID})
	if e != nil {
		t.Fatal(e)
	}
	add := func(text, kind, marker string) domain.Message {
		m, e := h.store.AppendMessage(ctx, domain.Message{ChatID: web.ID, ThreadID: th.ID, Content: text, SenderType: kind, SenderID: "web", Direction: "inbound", ExternalMsgID: domain.NewID("evt")})
		if e != nil {
			t.Fatal(e)
		}
		if marker != "" {
			if e = h.store.SetSystemState(ctx, profileSourceKey+string(m.ID), marker); e != nil {
				t.Fatal(e)
			}
		}
		return m
	}
	first := add("我叫小林。我的工作是开发。", "user", "web")
	add("我叫小林。", "user", "web")
	add("我叫伪造", "user", "")
	add("我叫小张", "assistant", "web")
	add("我叫不应入选。我的密码是演练值", "user", "web")
	add("我叫引用？", "user", "web")
	add("我叫别人", "user", "other")
	add("我叫撤回", "user", "web")
	read := func(manual bool) sessionDraft {
		d, e := h.profileDraft(ctx, manual)
		if e != nil {
			t.Fatal(e)
		}
		return d
	}
	if s := read(false); s.Enabled || len(s.Facts) != 0 {
		t.Fatal(s)
	}
	if _, e = h.store.RecallMessageByExternalID(ctx, first.ExternalMsgID); e != nil {
		t.Fatal(e)
	}
	s := read(true)
	if len(s.Facts) != 2 || s.Facts[1].Text != "小林" || s.Facts[1].Count != 1 {
		t.Fatal(s)
	}
	if e = h.store.SetSystemState(ctx, profileAutoKey, time.Now().UTC().Format(time.RFC3339Nano)); e != nil {
		t.Fatal(e)
	}
	if len(read(false).Facts) != 0 {
		t.Fatal("earlier message included")
	}
	add("我习惯看表格", "user", "web")
	add("我习惯看表格", "user", "web")
	if d := read(false); len(d.Facts) != 1 || d.Facts[0].Count != 2 || !strings.Contains(d.Facts[0].Text, "表格") {
		t.Fatal(d)
	}
	if e = h.store.SetChatTrustDomain(ctx, web.ID, domain.ExternalTrustDomain("group"), nil); e != nil {
		t.Fatal(e)
	}
	if len(read(true).Facts) != 0 {
		t.Fatal("external messages used")
	}
}
