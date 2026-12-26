package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// knownDesk is the owner's desk once he has said who he is and how he wants it.
func knownDesk(t *testing.T) (*Hub, *stopDevice) {
	t.Helper()
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	setTestNow(h, evening(-30))
	for path, body := range map[string]map[string]any{
		"":              {"revision": "new", "name": "林舟", "style": "先给结论", "web_enabled": true},
		"/instructions": {"revision": 0, "markdown": "回答一律用中文", "web": true, "feishu": true},
	} {
		if w := webCall(t, h, "PUT", "/api/v1/settings"+path, body, nil); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	for _, add := range []struct {
		path string
		body map[string]any
	}{
		{"memories", map[string]any{"title": "巡检", "content": "巡检服务时先看蓝鸟"}},
		{"skills", map[string]any{"name": "day-log", "action": "import", "markdown": "---\nname: day-log\ndescription: 生成日报\n---\n核对产物与回复", "revision": 0}},
		{"skills", map[string]any{"name": "day-log", "action": "enable", "revision": 1}},
	} {
		if w := webCall(t, h, "POST", "/api/v1/settings/"+add.path, add.body, nil); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	if err := h.store.SetSystemState(t.Context(), extensionsKey, `{"revision":3}`); err != nil {
		t.Fatal(err)
	}
	return h, mac
}

// A task of the owner's knows who he is and keeps to his instructions, as his own
// sentences do. Still he has said nothing: the run is no word of his, and what he
// connected is not for it. What he then says there goes on with what the run knows,
// and the next run after him.
func TestATaskKnowsWhoseItIs(t *testing.T) {
	h, mac := knownDesk(t)
	newTask(t, h, map[string]any{"mode": "enqueue"})
	if n := clocked(t, h, evening(0)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	first := mac.dispatched(1)
	has(t, first.PrefixBlock, "回答一律用中文", "核对产物与回复")
	has(t, first.LedgerBlock, "林舟", "先给结论", "先看蓝鸟")
	if turn, err := h.store.SpokenTurn(t.Context(), first.SessionID); err != nil || turn.Entry != "" {
		t.Errorf("taken for his word: %+v %v", turn, err)
	}
	if by := worksFor(t.Context(), h, domain.Session{ID: first.SessionID}); by.Name != itself {
		t.Errorf("works for %+v", by)
	}
	if _, refused := calls(t, h, first, "alex_extension_list", map[string]any{}); refused == "" {
		t.Error("a run that nobody watches can use what he connected")
	}
	mac.done(first)
	settled(t, h, first.ThreadID)
	sayOnWeb(viaLocal)(t, h, first.ThreadID, "刚才看了哪些服务")
	asked := mac.dispatched(2)
	mac.done(asked)
	settled(t, h, first.ThreadID)
	if n := clocked(t, h, evening(15)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	if again := mac.dispatched(3); asked.SessionID != first.SessionID || again.SessionID != first.SessionID || again.PrefixBlock != first.PrefixBlock {
		t.Errorf("%s goes on in %s and then in %s: %q", first.SessionID, asked.SessionID, again.SessionID, again.PrefixBlock)
	}
}

// So does whoever takes a run over.
func TestWhoeverTakesATaskOverKnowsWhoseItIs(t *testing.T) {
	h, mac := knownDesk(t)
	twoExecutors(t, h)
	newTask(t, h, nil)
	if n := clocked(t, h, evening(0)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	mac.failed(mac.dispatched(1), domain.ErrRateLimit)
	second := mac.dispatched(2)
	if second.Harness != domain.HarnessFake {
		t.Fatalf("taken over by %s", second.Harness)
	}
	has(t, second.PrefixBlock, "回答一律用中文")
	has(t, second.LedgerBlock, "林舟", "先看蓝鸟")
}

// One he asked for in Feishu knows what he lets Feishu know.
func TestATaskKnowsWhatItsEntryKnows(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			setTestNow(h, evening(0))
			if w := webCall(t, h, "PUT", "/api/v1/settings", map[string]any{"revision": "new", "name": "林舟", "web_enabled": true}, nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			tell(t, h, "", "每天早上8点看看有没有新提交")
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "schedule", "what": "do", "name": "看新提交", "then": "看有没有新提交", "cron": "0 8 * * *"})
			finishReply(t, h, cmd)
			if n := clocked(t, h, evening(12*60)); n != 1 {
				t.Fatalf("%d runs", n)
			}
			if told := nextDispatch(t, cmds).LedgerBlock; strings.Contains(told, "林舟") != (name != "飞书") {
				t.Errorf("%q", told)
			}
		})
	}
}

// Alex is updated while a run that knows him stands in line at its device. What it knows is
// not written down anywhere, so it is told again.
func TestARunThatKnowsHimOutlivesARestart(t *testing.T) {
	h, mac := knownDesk(t)
	id := newTask(t, h, nil)
	oneAtATime(t, h)
	chat(t, h, "先跑这个", nil)
	busy := mac.dispatched(1)
	if n := clocked(t, h, evening(0)); n != 1 {
		t.Fatalf("%d runs", n)
	}
	thread := listed(t, h, id).LastRun.Thread
	h = rebootHub(t, h, mac, busy.SessionID)
	setTestNow(h, evening(1))
	oneAtATime(t, h)
	mac.done(busy)
	settled(t, h, busy.ThreadID)
	sendWaiting(t.Context(), h)
	run := mac.dispatched(2)
	if run.ThreadID != thread || run.UserPrompt != "巡检服务" {
		t.Errorf("%q went out in %s, not %s", run.UserPrompt, run.ThreadID, thread)
	}
	has(t, run.PrefixBlock, "回答一律用中文", "核对产物与回复")
	has(t, run.LedgerBlock, "林舟", "先看蓝鸟")
	mac.done(run)
	settled(t, h, thread)
	if got := listed(t, h, id); got.RunCount != 1 || got.LastRun.Status != "done" {
		t.Errorf("%d runs, the last one is %+v", got.RunCount, got.LastRun)
	}
	if off := board(t, h).Interrupted; len(off) != 0 {
		t.Errorf("counts as cut off: %+v", off)
	}
}

// On a device that Alex gives the skills to, a run gets those of the entry it goes by. It
// is not held back over one that is for the other entry.
func TestATaskHasTheSkillsOfItsEntry(t *testing.T) {
	for scope, want := range map[string]string{"web": "chat-kit day-log", "feishu": "day-log"} {
		t.Run(scope, func(t *testing.T) {
			h, mac := knownDesk(t)
			h.nodes.mu.Lock()
			c := h.nodes.conns[mac.id]
			c.registered, c.managedCodex, c.managedVersion = true, true, 2
			h.nodes.mu.Unlock()
			for _, body := range []map[string]any{
				{"name": "chat-kit", "action": "import", "markdown": "---\nname: chat-kit\ndescription: 只在一处用\n---\n只在一处用", "revision": 2},
				{"name": "chat-kit", "action": "enable", "revision": 3, "scope": scope},
			} {
				if w := webCall(t, h, "POST", "/api/v1/settings/skills", body, nil); w.Code != 200 {
					t.Fatal(w.Code, w.Body)
				}
			}
			newTask(t, h, nil)
			if n := clocked(t, h, evening(0)); n != 1 {
				t.Fatalf("%d runs", n)
			}
			var got []string
			for _, s := range mac.dispatched(1).Skills {
				got = append(got, s.Name)
			}
			if strings.Join(got, " ") != want {
				t.Errorf("it has %q", got)
			}
		})
	}
}

// He set the task up on the page and has it report to Feishu, where Alex may not say who he
// is. The run does not know it either, so what he asks there goes on from what it found.
func TestATaskThatReportsToFeishuGoesByThat(t *testing.T) {
	for name, told := range map[string]bool{"both know him": true, "only the page does": false} {
		t.Run(name, func(t *testing.T) {
			r := started(t)
			r.h.cfg.HomeDir = t.TempDir()
			if w := webCall(t, r.h, "PUT", "/api/v1/settings", map[string]any{"revision": "new", "name": "林舟", "web_enabled": true, "bind_feishu": told}, nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			r.task(map[string]any{"report": "feishu"})
			run := r.run()
			if knows, _ := r.h.store.GetSystemState(t.Context(), "personalized:"+string(run.SessionID)); (knows != "") != told {
				t.Errorf("the run knows him: %q", knows)
			}
			if err := r.h.store.SessionOpened(t.Context(), run.SessionID, "native-1", "", ""); err != nil {
				t.Fatal(err)
			}
			r.answers(run, "三个服务都正常，蓝鸟慢了一点")
			r.wait(time.Second)
			var card noticeState
			if rows := r.rows(); len(rows) != 1 || json.Unmarshal([]byte(rows[0].PayloadJSON), &card) != nil {
				t.Fatalf("%+v", rows)
			}
			res, err := r.h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_more", ParentID: card.Message, ChatID: "oc_owner", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text",
				Text: "慢的那个展开说说", ownerBinding: feishuOwnerBinding(r.h.GetFeishuConfig(t.Context()))})
			if err != nil || res.ThreadID != run.ThreadID {
				t.Fatalf("%+v %v", res, err)
			}
			if strings.Contains(res.Notice, "没有带过去") {
				t.Errorf("the answer to him begins with %q", res.Notice)
			}
		})
	}
}
