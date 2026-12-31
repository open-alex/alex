package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/feishu"
)

// reads makes the group read like this from now on. Feishu tells nobody.
func (g *groupTown) reads(said ...map[string]any) {
	g.mock.mu.Lock()
	defer g.mock.mu.Unlock()
	g.mock.listMessagesItems = said
}

// asEdited is how Feishu lists a message, by now with the mention or without.
func asEdited(id, sender, text string, sent time.Time, mentions bool) map[string]any {
	content, _ := json.Marshal(map[string]string{"text": text})
	m := map[string]any{"message_id": id, "chat_id": "oc_release", "msg_type": "text", "updated": true, "body": map[string]any{"content": string(content)},
		"create_time": fmt.Sprint(sent.UnixMilli()), "sender": map[string]any{"id": "ou_colleague", "id_type": "open_id", "sender_type": sender}}
	if mentions {
		m["mentions"] = []any{map[string]any{"key": "@_user_1", "name": "bot", "id": "ou_bot_1", "id_type": "open_id"}}
	}
	return m
}

// looks counts how often the group was looked at again, and topics of it.
func (g *groupTown) looks(where string) (n int) {
	for _, c := range g.mock.snapshotCalls() {
		if c.Method == http.MethodGet && strings.HasSuffix(c.Path, "/im/v1/messages") && strings.Contains(c.Query, "page_size=50") && strings.Contains(c.Query, where) {
			n++
		}
	}
	return n
}

func (g *groupTown) looksOften() {
	g.h.feishuMgr.mu.Lock()
	defer g.h.feishuMgr.mu.Unlock()
	g.h.feishuMgr.lookEvery = 10 * time.Millisecond
}

func (g *groupTown) looksNoMore() {
	g.t.Helper()
	waitForCondition(g.t, 10*time.Second, func() bool {
		g.h.feishuMgr.mu.Lock()
		defer g.h.feishuMgr.mu.Unlock()
		return len(g.h.feishuMgr.unmentioned) == 0
	}, "no message to be looked at any more")
}

// Somebody forgets to mention the bot and adds it to the same message.
func TestAMentionAddedByEditingIsAnsweredOnce(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.looksOften()
	sent := time.Now()
	id := g.ask(saying{text: "怎么发布", silent: true, sent: sent.Add(-time.Second)})
	other := g.ask(saying{text: "中午吃什么", silent: true, sent: sent})
	g.reads(asEdited(other, "user", "中午吃什么呢", sent, false), asEdited(id, "user", "怎么发布呢", sent.Add(-time.Second), false)) // a slip of the pen, and still nobody is meant
	waitForCondition(t, 10*time.Second, func() bool { return g.looks("oc_release") > 2 }, "the group to be looked at")
	if n := g.count(id); n != 0 {
		t.Fatalf("%d answers to what mentions nobody", n)
	}
	g.reads(asEdited("om_card", "app", "@_user_1 一张卡", sent, true), asEdited(other, "user", "中午吃什么呢", sent, false), asEdited(id, "user", "@_user_1 怎么发布呢", sent.Add(-time.Second), true))
	g.hears(id, "答：怎么发布呢")
	before := g.looks("oc_release")
	waitForCondition(t, 10*time.Second, func() bool { return g.looks("oc_release") > before+2 }, "the other message to be looked at still")
	if n, card, rest := g.count(id), g.count("om_card"), g.count(other); n != 1 || card+rest != 0 {
		t.Fatalf("%d answers, %d to a card and %d to who asked nothing", n, card, rest)
	}
}

// What is said in a topic is not in the list of its group.
func TestAMentionAddedInATopic(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.looksOften()
	sent := time.Now()
	id := g.ask(saying{text: "怎么发布", silent: true, sent: sent, root: "om_first", topic: "omt_1"})
	m := asEdited(id, "user", "@_user_1 怎么发布呢", sent, true)
	m["thread_id"], m["root_id"], m["parent_id"] = "omt_1", "om_first", "om_first"
	g.reads(m)
	g.hears(id, "答：怎么发布呢")
	if a := g.states(id); a.Topic != "omt_1" || g.looks("omt_1") == 0 || g.looks("oc_release") != 0 {
		t.Fatalf("%+v, looked %d times in the topic, %d in the group", a, g.looks("omt_1"), g.looks("oc_release"))
	}
	g.looksNoMore()
}

func TestWhatIsNotLookedAtAgain(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.looksOften()
	g.hears(g.ask(saying{text: "谁负责网关"}), "答：谁负责网关")
	g.ask(saying{text: "刚才的话", silent: true, sent: time.Now().Add(-feishu.LookAgainFor)})
	g.posts("switch", map[string]any{"profile_id": g.id, "chat_id": "oc_release", "open": false})
	g.reads(asEdited(g.ask(saying{text: "怎么发布", silent: true}), "user", "@_user_1 怎么发布呢", time.Now(), true))
	g.looksNoMore()
	if n := g.looks(""); n != 0 {
		t.Errorf("%d looks for what is too old and for a group where the bot is switched off", n)
	}
}
