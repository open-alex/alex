package hub

import (
	"strings"
	"testing"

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
