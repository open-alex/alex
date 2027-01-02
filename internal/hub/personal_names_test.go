package hub

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// He finds a conversation by what Feishu shows him, also in what was archived
// before names were kept. The numbers of Feishu stay what everything hangs on.
func TestAnArchiveIsReadByTheNamesFeishuShows(t *testing.T) {
	h, ctx := newTestHub(t), t.Context()
	if h.vault == nil {
		var err error
		if h.vault, err = store.NewVault(h.store, make([]byte, 32)); err != nil {
			t.Fatal(err)
		}
	}
	binding := larkarchive.Binding{Name: "LarkAgentX", Tenant: "tenant", Account: "1", Provider: "larkagentx", LiveOnly: true, Pin: "bound"}
	old, says := true, false
	var asked []larkarchive.Request
	d := newStopDevice(t, h, "collect", func(d *stopDevice, _ *domain.Node) {
		d.version = "test"
		d.answer = func(m protocol.WireMessage) any {
			if m.Method != larkarchive.Method {
				return nil
			}
			var q larkarchive.Request
			if json.Unmarshal(m.Params, &q) != nil || q.Part != larkarchive.Names || q.Pin != "bound" {
				t.Error("request", q)
			}
			if old {
				return &protocol.WireError{Code: -32002, Message: "a device of before"}
			}
			asked = append(asked, q)
			p := larkarchive.Page{Binding: binding, Part: q.Part}
			for _, c := range q.Chats {
				if c == "700" {
					p.Names = append(p.Names, larkarchive.Name{Kind: larkarchive.NameChat, ID: c, Name: "彩排群", Open: "oc_0500ceb6"})
				}
			}
			for _, c := range q.People {
				if c == "42" {
					p.Names = append(p.Names, larkarchive.Name{Kind: larkarchive.NamePerson, ID: c, Name: "小周"})
					if says {
						p.Names[len(p.Names)-1].Is, p.Names[len(p.Names)-1].Mail = "user", "zhouyi.x"
					}
				}
			}
			for _, c := range q.Apps {
				p.Names = append(p.Names, larkarchive.Name{Kind: larkarchive.NameApp, ID: c, Name: "日报助手"})
			}
			return p
		}
	})
	at := h.now().UnixMilli()
	s := store.PersonalSource{ID: "s", Node: d.id, Enabled: true, Agent: true, Binding: binding, Days: 30, Updated: at,
		Rules: []store.PersonalRule{{ID: "r", Chat: "700", Sender: "42", Executor: d.id, Harness: domain.HarnessCC}}}
	message := func(id, chat, sender string) larkarchive.Record {
		return larkarchive.Record{Kind: "message", ID: id, Chat: chat, Sender: sender, Text: "text of " + id, At: at}
	}
	if e := h.vault.SavePersonal(ctx, s, []larkarchive.Record{message("a", "700", "42"), message("b", "700", "43"), message("c", "800", "42"), message("d", "800", "1")}, h.now()); e != nil {
		t.Fatal(e)
	}
	source := func() store.PersonalSource {
		t.Helper()
		l, e := h.vault.PersonalSources(ctx)
		if e != nil || len(l) != 1 {
			t.Fatal(l, e)
		}
		return l[0]
	}
	find := func(query string) string {
		t.Helper()
		w := webCall(t, h, "POST", "/api/v1/channels/feishu/personal", archiveRequest{Action: "search", ID: "s", Query: query}, viaLocal)
		var view archiveView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		var ids []string
		for _, r := range view.Records {
			ids = append(ids, r.ID)
		}
		return strings.Join(ids, "")
	}

	// As it is after an update: nothing was noted down when those came in.
	if _, e := h.store.Writer().ExecContext(ctx, "DELETE FROM personal_names"); e != nil {
		t.Fatal(e)
	}
	if e := h.vault.SeedPersonalNames(ctx, source()); e != nil {
		t.Fatal(e)
	}
	if askNames(ctx, h, source()) == nil || len(find("")) != 4 || find("小周") != "" {
		t.Fatal("an old device must only leave the names out")
	}
	old = false
	for range 2 {
		if e := askNames(ctx, h, source()); e != nil {
			t.Fatal(e)
		}
	}
	if len(asked) != 1 || len(asked[0].Chats) != 2 || len(asked[0].People) != 3 {
		t.Fatal("asked again, or about something else", asked)
	}
	for query, want := range map[string]string{"彩排": "ab", "OC_0500": "ab", "小周": "ac", "700": "ab", "text of d": "d", "没有的群": ""} {
		got := strings.Split(find(query), "")
		slices.Sort(got)
		if strings.Join(got, "") != want {
			t.Errorf("%q found %q, not %q", query, got, want)
		}
	}
	rows, e := h.vault.SearchPersonalChat(ctx, source(), "", "oc_0500ceb6", h.now())
	if e != nil || len(rows) != 2 || rows[0].ChatName != "彩排群" || rows[0].Chat != "700" {
		t.Fatal(rows, e)
	}

	// The plugin is updated later than Alex: who is a person and who a bot is asked again before long.
	says = true
	sent := message("e", "700", "42")
	sent.App = "77"
	if e := h.vault.SavePersonal(ctx, source(), []larkarchive.Record{sent}, h.now()); e != nil {
		t.Fatal(e)
	}
	due, e := h.vault.PersonalNamesDue(ctx, source(), larkarchive.NamesMost, h.now().Add(11*time.Minute))
	if e != nil || len(due) != 2 { // that person, and the app
		t.Fatal(due, e)
	}
	if e := h.vault.SeedPersonalNames(ctx, source()); e != nil { // as when Alex starts
		t.Fatal(e)
	}
	if e := askNames(ctx, h, source()); e != nil {
		t.Fatal(e)
	}
	rows, e = h.vault.SearchPersonalChat(ctx, source(), "zhouyi", "700", h.now())
	if e != nil || len(rows) != 2 || rows[0].SenderIs != "user" || rows[0].SenderMail != "zhouyi.x" || rows[0].AppName+rows[1].AppName != "日报助手" {
		t.Fatal(rows, e)
	}
	w := webCall(t, h, "POST", "/api/v1/channels/feishu/personal", archiveRequest{Action: "list"}, viaLocal)
	var view archiveView
	if json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Sources[0].Called["700"] != "彩排群" || view.Sources[0].Called["42"] != "小周" {
		t.Fatal(w.Body)
	}

	// Sealed like the messages, and gone with them.
	var n int
	if e := h.store.Reader().QueryRowContext(ctx, "SELECT count(*) FROM personal_names WHERE instr(data,?) OR instr(data,?) OR instr(object,'700')", "彩排群", "小周").Scan(&n); e != nil || n != 0 {
		t.Fatal("in the clear", n, e)
	}
	if e := h.vault.ForgetPersonal(ctx, source()); e != nil {
		t.Fatal(e)
	}
	if e := h.store.Reader().QueryRowContext(ctx, "SELECT count(*) FROM personal_names").Scan(&n); e != nil || n != 0 {
		t.Fatal("outlived the archive", n, e)
	}
}
