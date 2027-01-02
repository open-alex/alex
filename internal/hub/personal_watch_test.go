package hub

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// He wants three things out of Feishu: who calls him in a group, who writes to him
// alone, and what matters in the groups he picked. Each becomes a matter with an
// answer to send, and goes once he answered there.
func TestWatchedMessagesBecomeMatters(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	if h.vault == nil {
		h.vault, _ = store.NewVault(h.store, make([]byte, 32))
	}
	now := clockAt(time.Now().Truncate(time.Second))
	h.SetClock(now.Now)
	var prompts []string
	answer := func(string) string { return `{"matters":[]}` }
	newStopDevice(t, h, "reader", func(d *stopDevice, _ *domain.Node) {
		d.version, d.runs = "test", []domain.HarnessKind{domain.HarnessCC}
		d.answer = func(m protocol.WireMessage) any {
			if m.Method != protocol.MethodAskOnce {
				return nil
			}
			var q protocol.AskOnceParams
			_ = json.Unmarshal(m.Params, &q)
			prompts = append(prompts, q.Prompt)
			return protocol.AskOnceResult{Text: answer(q.Prompt)}
		}
	})
	source := func() store.PersonalSource {
		t.Helper()
		l, e := h.vault.PersonalSources(ctx)
		if e != nil || len(l) != 1 {
			t.Fatal(l, e)
		}
		return l[0]
	}
	s := store.PersonalSource{ID: "s", Epoch: "e", Enabled: true, Days: 7, Updated: now.Now().UnixMilli(), Binding: larkarchive.Binding{Provider: "larkagentx", Pin: "pin", Account: "me", LiveOnly: true}}
	n := 0
	say := func(chat, sender, text string, more ...func(*larkarchive.Record)) string {
		t.Helper()
		n++
		r := larkarchive.Record{ID: string(rune('a' + n)), At: now.Now().UnixMilli(), Kind: "message", Chat: chat, Sender: sender, Text: text, Incoming: sender != "me" && sender != "robot", Private: strings.HasPrefix(chat, "dm")}
		for _, f := range more {
			f(&r)
		}
		of := s
		if n > 1 {
			of = source()
		}
		if e := h.vault.SavePersonal(ctx, of, []larkarchive.Record{r}, now.Now()); e != nil {
			t.Fatal(e)
		}
		return r.ID
	}
	toMe := func(r *larkarchive.Record) { r.ToMe = true }
	say("group", "zhou", "before he turned it on", toMe)
	say("room", "robot", "from before")
	say("dm1", "zhou", "from before")
	names := []larkarchive.Name{{Kind: "chat", ID: "group", Name: "推进群"}, {Kind: "chat", ID: "room", Name: "巡检群"}, {Kind: "chat", ID: "dm1", Name: "小周", Direct: true}, {Kind: "person", ID: "me", Name: "李本人", Is: "user"}, {Kind: "person", ID: "zhou", Name: "小周", Is: "user"}, {Kind: "person", ID: "robot", Name: "巡检", Is: "bot"}}
	if e := h.vault.SeedPersonalNames(ctx, source()); e != nil { // asks for his own name too
		t.Fatal(e)
	}
	if e := h.vault.SavePersonalNames(ctx, source(), names, names, now.Now()); e != nil {
		t.Fatal(e)
	}
	watch := func(w store.PersonalWatch) error {
		_, e := personalAction(ctx, h, archiveRequest{Action: "watch", ID: "s", Watch: w})
		return e
	}
	read := func(after time.Duration) int {
		t.Helper()
		now.move(after)
		was := len(prompts)
		for readWatched(ctx, h, source()) {
		}
		return len(prompts) - was
	}
	matters := func() []store.PersonalMatter {
		t.Helper()
		v, e := personalAction(ctx, h, archiveRequest{Action: "matters"})
		if e != nil {
			t.Fatal(e)
		}
		out := []store.PersonalMatter{}
		for _, m := range v.Matters {
			if m.App.ID != "feishu" {
				t.Fatal("not said where it is from", m.App)
			}
			out = append(out, m.PersonalMatter)
		}
		return out
	}
	if read(time.Hour) != 0 {
		t.Fatal("asked though he wanted nothing")
	}
	for name, w := range map[string]store.PersonalWatch{"an unknown group": {Rooms: []store.WatchedRoom{{Chat: "nowhere"}}}, "one person as a group": {Rooms: []store.WatchedRoom{{Chat: "dm1"}}}, "one twice": {Rooms: []store.WatchedRoom{{Chat: "room"}, {Chat: "room"}}}} {
		if watch(w) == nil {
			t.Error("took", name)
		}
	}
	if e := watch(store.PersonalWatch{At: true, Direct: true, Rooms: []store.WatchedRoom{{Chat: "room", Want: "没自动恢复的"}}}); e != nil {
		t.Fatal(e)
	}

	// Somebody calls him. What was said around it goes along, other groups do not.
	say("group", "zhou", "the test went well")
	say("elsewhere", "zhou", "a secret of others")
	asked := say("group", "zhou", "can we switch tonight", toMe)
	if read(10*time.Second) != 0 {
		t.Fatal("did not wait until he had finished")
	}
	answer = func(string) string {
		return "好的\n" + `{"matters":[{"title":"问今晚能不能切流","need":true,"messages":[2],"replies":[{"when":"能切","text":"可以"},{"when":"先不切","text":"再等等"}]}]}`
	}
	if read(15*time.Second) != 1 || !strings.Contains(prompts[0], "the test went well") || strings.Contains(prompts[0], "a secret of others") || strings.Contains(prompts[0], "before he turned it on") || !strings.Contains(prompts[0], "推进群") {
		t.Fatal(prompts)
	}
	got := matters()
	if len(got) != 1 || !got[0].Need || got[0].Kind != store.WatchAt || len(got[0].Replies) != 2 || got[0].Messages[0].ID != asked || got[0].Messages[0].SenderName != "小周" {
		t.Fatalf("%+v", got)
	}
	first := got[0].ID

	// He is told once, a while later, and not in the clear in the database.
	since := now.Now().Add(-time.Hour)
	if list, e := waitingMessages(ctx, h, since); e != nil || len(list) != 0 {
		t.Fatal("told at once", list, e)
	}
	now.move(noticeDelay)
	list, e := waitingMessages(ctx, h, since)
	if e != nil || len(list) != 1 || list[0].title != "问今晚能不能切流" || list[0].why != "推进群" || list[0].path() != "/messages?at="+first {
		t.Fatal(list, e)
	}
	var clear int
	if e := h.store.Reader().QueryRowContext(ctx, "SELECT count(*) FROM personal_matters WHERE instr(data,?) OR instr(lane,'group')", "切流").Scan(&clear); e != nil || clear != 0 {
		t.Fatal("in the clear", clear, e)
	}

	// He answers there, by quoting it. It goes, and nobody is asked for that.
	say("group", "me", "yes", func(r *larkarchive.Record) { r.Parent = asked })
	if read(time.Minute) != 0 || len(matters()) != 0 {
		t.Fatal("still waits after he answered")
	}

	// Alone with him, several in a row are one matter. A notice of a bot is none.
	say("dm1", "zhou", "are you there")
	say("dm1", "zhou", "please approve it")
	say("dm2", "robot", "a notice")
	answer = func(p string) string {
		if strings.Contains(p, "a notice") {
			t.Error("a notice of a bot was read")
		}
		return `{"matters":[{"title":"催审批","need":true,"messages":[1,2],"replies":[{"text":"我去批"}]}]}`
	}
	read(time.Minute)
	if len(matters()) != 1 || len(matters()[0].Messages) != 2 {
		t.Fatalf("%+v", matters())
	}
	direct := matters()[0].ID
	say("dm1", "zhou", "it is urgent")
	answer = func(p string) string {
		return `{"matters":[{"id":"` + direct + `","title":"催审批，很急","need":true,"messages":[3]},{"id":"made-up","title":"x","need":false,"messages":[99]}]}`
	}
	if read(time.Minute) != 1 || matters()[0].Title != "催审批" {
		t.Fatal("took an answer about a message that is not there")
	}
	answer = func(string) string {
		return `{"matters":[{"id":"` + direct + `","title":"催审批，很急","need":true,"messages":[3]}]}`
	}
	if read(2*time.Minute) != 1 || len(matters()) != 1 || matters()[0].ID != direct || len(matters()[0].Messages) != 3 {
		t.Fatalf("%+v", matters())
	}

	// A group he picked is read in one go now and then, for what he wants of it.
	say("room", "robot", "load is up")
	say("room", "zhou", "lunch?")
	if read(time.Minute) != 0 {
		t.Fatal("a group is read message by message")
	}
	answer = func(p string) string {
		if !strings.Contains(p, "没自动恢复的") || !strings.Contains(p, `"bot":true`) {
			t.Error("what he wants of the group is not said", p)
		}
		return `{"matters":[{"title":"负载涨了","need":false,"messages":[1]}]}`
	}
	if read(15*time.Minute) != 1 || len(matters()) != 2 || matters()[0].ID != direct || matters()[1].Need {
		t.Fatalf("%+v", matters())
	}

	// Somebody else is called there. That is not him, whatever the model takes it for.
	// Quoting him is.
	room := func(text, title string, more ...func(*larkarchive.Record)) store.PersonalMatter {
		t.Helper()
		said := say("room", "zhou", text, more...)
		answer = func(p string) string {
			var in struct {
				Me       string
				Messages []struct {
					N    int
					Text string
				}
			}
			if e := json.Unmarshal([]byte(p[strings.LastIndexByte(p, '\n')+1:]), &in); e != nil || in.Me != "李本人" {
				t.Error("the model is not told who he is", in.Me, e)
			}
			for _, m := range in.Messages {
				if m.Text == text {
					return fmt.Sprintf(`{"matters":[{"title":%q,"need":true,"messages":[%d],"replies":[{"text":"好"}]}]}`, title, m.N)
				}
			}
			return `{"matters":[]}`
		}
		if read(16*time.Minute) != 1 {
			t.Fatal("not read")
		}
		for _, m := range matters() {
			if m.Messages[0].ID == said {
				return m
			}
		}
		t.Fatal("it is gone", text)
		return store.PersonalMatter{}
	}
	if m := room("@贺某某 get one", "有人 @ 我"); m.Need || len(m.Replies) != 0 {
		t.Fatalf("took somebody else for him: %+v", m)
	} else if _, e := personalAction(ctx, h, archiveRequest{Action: "matter-done", ID: "s", MatterID: m.ID}); e != nil {
		t.Fatal(e)
	}
	// Who calls him there stays, whatever else is read of the group.
	say("room", "zhou", "please look at this one", toMe)
	answer = func(string) string { return `{"matters":[{"title":"请他看一下","need":true,"messages":[1]}]}` }
	if read(time.Minute) != 1 {
		t.Fatal("who calls him in a group he watches is not read at once")
	}
	var called string
	for _, m := range matters() {
		if m.Kind == store.WatchAt {
			called = m.ID
		}
	}
	room("something else", "别的事")
	if called == "" || strings.Contains(prompts[len(prompts)-1], called) || !slices.ContainsFunc(matters(), func(m store.PersonalMatter) bool {
		return m.ID == called && m.Kind == store.WatchAt && m.Need
	}) {
		t.Fatalf("the group took the place of who called him: %+v", matters())
	}
	for _, m := range matters() {
		if m.ID == called || m.Title == "别的事" {
			if _, e := personalAction(ctx, h, archiveRequest{Action: "matter-done", ID: "s", MatterID: m.ID}); e != nil {
				t.Fatal(e)
			}
		}
	}
	mine := say("room", "me", "I will look")
	if m := room("how is it going", "问进展", func(r *larkarchive.Record) { r.Parent = mine }); !m.Need || len(m.Replies) != 1 {
		t.Fatalf("an answer to him waits for him: %+v", m)
	} else if _, e := personalAction(ctx, h, archiveRequest{Action: "matter-done", ID: "s", MatterID: m.ID}); e != nil {
		t.Fatal(e)
	}

	// He puts one away, and takes it back.
	act := func(action, id string) {
		t.Helper()
		if _, e := personalAction(ctx, h, archiveRequest{Action: action, ID: "s", MatterID: id}); e != nil {
			t.Fatal(e)
		}
	}
	act("matter-done", direct)
	if len(matters()) != 1 {
		t.Fatal("not put away")
	}
	act("matter-back", direct)
	// An answer to him alone settles it whatever he says.
	say("dm1", "me", "done")
	if l := matters(); len(l) != 1 || l[0].Need {
		t.Fatalf("%+v", l)
	}

	// Nobody can make anything of it: it is not dropped, he reads it himself.
	say("dm1", "zhou", "and another thing")
	answer = func(string) string { return "I cannot do that" }
	if read(time.Minute) != 1 || read(2*time.Minute) != 1 || read(10*time.Minute) != 1 || read(time.Hour) != 0 {
		t.Fatal("asked again and again", len(prompts))
	}
	if l := matters(); len(l) != 2 || !l[0].Failed || !l[0].Need || l[0].Messages[0].Text != "and another thing" {
		t.Fatalf("%+v", l)
	}

	// What he turns off is not handed on, nor what comes back of it kept.
	say("dm1", "zhou", "the last one")
	answer = func(string) string {
		if e := watch(store.PersonalWatch{At: true}); e != nil {
			t.Error(e)
		}
		return `{"matters":[{"title":"late","need":true,"messages":[1]}]}`
	}
	read(time.Minute)
	for _, m := range matters() {
		if m.Title == "late" {
			t.Fatal("kept what came after he had turned it off")
		}
	}
	say("dm1", "zhou", "not wanted")
	say("room", "zhou", "not wanted either")
	if read(time.Hour) != 0 {
		t.Fatal("asked about what he turned off")
	}
}
