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

// A delegation is about a conversation, a person or both, picked by name and with
// no message to start from. What it has to be about is told by the model, and what
// is none of its business uses up nothing of what it may write.
func TestPersonalSceneWithoutAMessage(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	if h.vault == nil {
		h.vault, _ = store.NewVault(h.store, make([]byte, 32))
	}
	var asked []string
	newStopDevice(t, h, "writer", func(d *stopDevice, _ *domain.Node) {
		d.version, d.runs = "test", []domain.HarnessKind{domain.HarnessCC}
		d.answer = func(m protocol.WireMessage) any {
			if m.Method != protocol.MethodAskOnce {
				return nil
			}
			var q protocol.AskOnceParams
			_ = json.Unmarshal(m.Params, &q)
			asked = append(asked, q.Prompt)
			if strings.Contains(q.Prompt, "要处理的情况：问迁移进度") && !strings.Contains(q.Prompt, "how far") {
				return protocol.AskOnceResult{Text: otherScene}
			}
			return protocol.AskOnceResult{Text: "draft"}
		}
	})
	at := h.now().UnixMilli()
	s := store.PersonalSource{ID: "s", Epoch: "e", Agent: true, Enabled: true, Days: 7, Updated: at,
		Binding: larkarchive.Binding{Pin: "pin", Account: "me", LiveOnly: true, Exclude: []string{"secret"}}}
	said := func(id, chat, sender, text string, human bool) larkarchive.Record {
		return larkarchive.Record{ID: id, At: h.now().UnixMilli(), Kind: "message", Chat: chat, Sender: sender, Text: text, Incoming: human, Live: human, Fresh: sender != "me"}
	}
	if e := h.vault.SavePersonal(ctx, s, []larkarchive.Record{said("old", "room", "peer", "hello", true), said("alarm", "room", "robot", "x", false), said("else", "other", "peer", "x", true)}, h.now()); e != nil {
		t.Fatal(e)
	}
	source := func() store.PersonalSource {
		t.Helper()
		l, e := h.vault.PersonalSources(ctx)
		if e != nil {
			t.Fatal(e)
		}
		return l[0]
	}
	names := []larkarchive.Name{{Kind: "chat", ID: "room", Name: "迁移群"}, {Kind: "chat", ID: "other", Name: "别的群"}, {Kind: "person", ID: "peer", Name: "小周", Is: "user"}, {Kind: "person", ID: "robot", Name: "巡检", Is: "bot"}}
	if e := h.vault.SavePersonalNames(ctx, source(), names, names, h.now()); e != nil {
		t.Fatal(e)
	}
	view, e := personalAction(ctx, h, archiveRequest{Action: "known", ID: "s"})
	if e != nil || len(view.Known) != 4 {
		t.Fatal(view.Known, e)
	}

	try := func(rule store.PersonalRule) (rulePreview, error) {
		rule.Instruction, rule.Hourly = "x", 1
		return previewPersonalRule(ctx, h, source(), archiveRequest{Action: "preview-rule", Hours: untilStopped, Rule: rule})
	}
	for name, rule := range map[string]store.PersonalRule{"everything": {}, "an unknown conversation": {Chat: "made up"}, "an unknown person": {Chat: "room", Sender: "made up"}, "himself": {Sender: "me"}} {
		if _, e := try(rule); e == nil {
			t.Error("took", name)
		}
	}
	for want, rule := range map[int]store.PersonalRule{1: {Chat: "room"}, 2: {Chat: "room", Bots: true}} {
		if got, e := try(rule); e != nil || got.Sample != 2 || got.Matches != want || got.Rule.Until != 0 {
			t.Fatal(want, got, e)
		}
	}
	if got, e := try(store.PersonalRule{Sender: "peer"}); e != nil || got.Matches != 2 || got.Sample != 3 {
		t.Fatal(got, e)
	}
	if got, e := try(store.PersonalRule{Sender: "robot"}); e != nil || !got.Rule.Bots || got.Matches != 1 {
		t.Fatal(got, e)
	}

	enable := func(rule store.PersonalRule) {
		t.Helper()
		rule.Instruction = "x"
		q := archiveRequest{Action: "preview-rule", ID: "s", Hours: 24, Rule: rule}
		v, e := personalAction(ctx, h, q)
		if e != nil {
			t.Fatal(e)
		}
		q.Action, q.PreviewAt, q.Pin = "rule", v.Trial.At, v.Trial.Pin
		if _, e = personalAction(ctx, h, q); e != nil {
			t.Fatal(e)
		}
	}
	enable(store.PersonalRule{Chat: "room", When: "问迁移进度", Once: true, Hourly: 1})
	if _, e := try(store.PersonalRule{Sender: "peer"}); e == nil {
		t.Fatal("two that would both take a message")
	}
	enable(store.PersonalRule{Chat: "room", Sender: "robot", Hourly: 5})

	at = h.now().UnixMilli() + 50
	h.nowFn = func() time.Time { return time.UnixMilli(at) }
	task := func(rec larkarchive.Record) string {
		t.Helper()
		at += 1000
		rec.At = at - 10
		if e := h.vault.SavePersonal(ctx, source(), []larkarchive.Record{rec}, h.now()); e != nil {
			t.Fatal(e)
		}
		processPersonalDraft(ctx, h, source())
		rows, e := h.vault.PersonalSearch(ctx, source(), "", false, h.now())
		if e != nil {
			t.Fatal(e)
		}
		for _, r := range rows {
			if r.ID == rec.ID {
				return r.Task
			}
		}
		return "gone"
	}
	for _, it := range []struct {
		rec  larkarchive.Record
		want string
	}{
		{said("chat1", "room", "peer", "lunch?", true), "passed"},
		{said("mine", "room", "me", "how far", false), ""},
		{said("elsewhere", "other", "peer", "how far", true), ""},
		{said("yes", "room", "newcomer", "how far is it", true), "draft"},
		{said("again", "room", "peer", "how far", true), "capped"}, // once
		{said("alert", "room", "robot", "load", false), "draft"},
	} {
		if got := task(it.rec); got != it.want {
			t.Errorf("%s is %q, not %q", it.rec.ID, got, it.want)
		}
	}
	if len(asked) != 3 {
		t.Errorf("asked %d times", len(asked))
	}
	p, e := h.vault.PersonalProgress(ctx, source())
	if got := p[source().Rules[0].ID]; e != nil || got.Calls != 2 || got.Passed != 1 || got.Drafts != 1 || got.Capped != 1 {
		t.Fatal(got, e)
	}
}
