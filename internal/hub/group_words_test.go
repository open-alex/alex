package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// givenBack is a message as Feishu gives it back. who with cli_ is a bot.
func givenBack(id, who, kind, content string, ago time.Duration, mentions ...map[string]any) map[string]any {
	return map[string]any{"message_id": id, "chat_id": "oc_release", "msg_type": kind, "create_time": fmt.Sprint(time.Now().Add(-ago).UnixMilli()),
		"sender": map[string]any{"id": who}, "body": map[string]any{"content": content}, "mentions": mentions}
}

func inOrder(text string, parts ...string) bool {
	for _, p := range parts {
		_, rest, ok := strings.Cut(text, p)
		if !ok {
			return false
		}
		text = rest
	}
	return true
}

// Somebody goes on without quoting: a new message with a mention. Feishu gives
// the bot's own cards back without a word of them.
func TestTheBotKnowsWhatItSaidLast(t *testing.T) {
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "分三步：一停灰度，二回退包，三重发。", Ref: "ref_" + string(q.Turn.SessionID)}
	})
	first := g.ask(saying{text: "发布卡住了怎么办"})
	g.under(first)
	posted := g.comesTo(first, domain.AskAnswered).Posted
	blank := `{"title":null,"elements":[[{"tag":"text","text":"请升级至最新版本客户端，以查看内容"}]]}`
	g.mock.listMessagesItems = []map[string]any{ // the newest first
		givenBack("om_after", "ou_b", "text", `{"text":"我这边也卡住了"}`, -time.Second),
		givenBack(posted, g.app, "interactive", blank, 0),
		givenBack(first, "ou_colleague", "text", `{"text":"@_user_1 发布卡住了怎么办"}`, time.Second, map[string]any{"key": "@_user_1", "id": "ou_bot_1", "name": "发布答疑"}),
		givenBack("om_a", "ou_a", "text", `{"text":"最早的一句"}`, time.Minute),
	}
	g.under(g.ask(saying{text: "那第二步具体怎么做"}))
	q := g.question(2)
	if q.Turn.ThreadID == g.question(1).Turn.ThreadID || q.Turn.ResumeRef != "" {
		t.Fatalf("it is taken for the same topic: %+v", q.Turn)
	}
	if told := q.Turn.LedgerBlock; !inOrder(told, "[同事1]: 最早的一句", "[提问的人]: @发布答疑 发布卡住了怎么办", "[你]: 分三步：一停灰度，二回退包，三重发。", "[同事2]: 我这边也卡住了") || strings.Count(told, "发布卡住了怎么办") != 1 {
		t.Errorf("it is told %s", told)
	}

	// Under the answer itself, and in a topic that somebody opened on it.
	for what, said := range map[string]saying{
		"a reply":            {text: "第一步呢", root: first, quotes: posted},
		"a topic":            {text: "第三步呢", root: first, quotes: posted, topic: "omt_1"},
		"a topic on nothing": {text: "第三步呢", root: posted, quotes: posted, topic: "omt_2"},
		"further in it":      {text: "再说一遍", root: posted, quotes: "om_else", topic: "omt_2"},
	} {
		g.under(g.ask(said))
		q := g.lastQuestion()
		if q.Turn.ThreadID != g.question(1).Turn.ThreadID || q.Turn.ResumeRef == "" {
			t.Errorf("%s does not go on: %+v", what, q.Turn)
		}
		if quoted := strings.Contains(q.Turn.LedgerBlock, "[他引用的这句，你说的]: 分三步"); quoted != (said.quotes == posted) {
			t.Errorf("%s: it is told %s", what, q.Turn.LedgerBlock)
		}
	}
}

// A question that nothing stands under looks open, and a model answered that one
// instead of the one it was asked.
func TestAQuestionLeftToTheOwnerDoesNotLookOpen(t *testing.T) {
	g := newGroupTown(t, func(q protocol.OutsiderParams) protocol.OutsiderResult {
		switch wordsOf(q) {
		case "秦悠呢":
			return protocol.OutsiderResult{Text: "秦悠住院了"}
		case "没登录":
			return protocol.OutsiderResult{Failed: "not signed in", Class: domain.ErrAuthInvalid}
		}
		return repeats(q)
	})
	g.comesTo(g.ask(saying{text: "没登录", who: "ou_b"}), domain.AskFailed)
	g.comesTo(g.ask(saying{text: "秦悠呢"}), domain.AskUnsure)
	g.under(g.ask(saying{text: "怎么发版"}))
	told := g.lastQuestion().Turn.LedgerBlock
	if !inOrder(told, "不要在这里答", "[同事1]: 没登录", "[你]: "+decide.CannotNow().In(""), "[提问的人]: 秦悠呢", "[你]: "+decide.NotSure().In("")) {
		t.Errorf("it is told %s", told)
	}
	if strings.Contains(told, "住院") {
		t.Errorf("it is told what was kept back: %s", told)
	}
}

// What was said yesterday, in another group or to another bot is none of it.
func TestTheBotRecallsThisGroupAlone(t *testing.T) {
	g := newGroupTown(t, repeats)
	g.under(g.ask(saying{text: "MARK-ELSEWHERE", chat: "oc_other"}))
	main := sayInGroup(t, g.h, "ou_colleague", "MARK-MAIN", func(ev *FeishuInboundEvent) { ev.ChatID = "oc_release" })
	untilSettled(t, g.h, main)
	old := g.ask(saying{text: "MARK-OLD"})
	g.comesTo(old, domain.AskAnswered)
	g.h.SetClock(func() time.Time { return time.Now().Add(asksRecall + time.Minute) })
	g.under(g.ask(saying{text: "怎么继续发布"}))
	if q := g.lastQuestion(); strings.Contains(q.Turn.LedgerBlock, "MARK-") {
		t.Errorf("it is told %s", q.Turn.LedgerBlock)
	}
}

func TestTheExecutorReadsWordsNotCodes(t *testing.T) {
	g := newGroupTown(t, repeats)
	said := func(id, kind, content string, more map[string]any) domain.GroupAsk {
		t.Helper()
		msg := map[string]any{"message_id": id, "chat_id": "oc_release", "chat_type": "group", "message_type": kind, "content": content,
			"mentions": []any{map[string]any{"key": "@_user_1", "name": "发布答疑", "id": map[string]any{"open_id": "ou_bot_1"}}, map[string]any{"key": "@_user_12", "name": "张三", "id": map[string]any{"open_id": "ou_z"}}}}
		for k, v := range more {
			msg[k] = v
		}
		g.town.happens(t, g.app, id, "im.message.receive_v1", map[string]any{"sender": map[string]any{"sender_type": "user", "sender_id": map[string]any{"open_id": "ou_c"}}, "message": msg})
		g.under(id)
		return g.states(id)
	}
	text := func(s string) string { raw, _ := json.Marshal(map[string]string{"text": s}); return string(raw) }
	for i, c := range []struct{ kind, content, want string }{
		{"text", text("发布卡住了怎么办 @_user_1"), "发布卡住了怎么办"},
		{"text", text("@_user_1 网关是不是 @_user_12 负责"), "网关是不是 @张三 负责"},
		{"text", text("@_all 你们 @_user_1 都看一下"), "@所有人 你们 都看一下"},
		{"text", text("@_user_1"), ""},
		{"post", `{"title":"","content":[[{"tag":"at","user_id":"@_user_1","user_name":"发布答疑"},{"tag":"text","text":"报错见 "},{"tag":"a","href":"https://ci.example.com/9","text":"这次构建"}],[{"tag":"img","image_key":"img_v3_0abc"},{"tag":"img","image_key":"img_v3_0abd"}],[{"tag":"at","user_id":"@_user_12","user_name":"张三"},{"tag":"text","text":"也看看"}]]}`,
			"报错见 这次构建\n\n@张三 也看看\n（2 张图片，这里看不到）"},
		{"post", `{"title":"","content":[[{"tag":"img","image_key":"img_v3_0abc"}]]}`, "（一张图片，这里看不到）"},
		{"image", `{"image_key":"img_v3_0abc"}`, "（一张图片，这里看不到）"},
		{"file", `{"file_key":"file_v3_0abc","file_name":"发布日志.txt"}`, "（文件：发布日志.txt，没有打开）"},
		{"audio", `{"file_key":"file_v3_0abc","duration":2000}`, "（一段语音，这里听不到）"},
	} {
		if got := said(fmt.Sprint("om_w", i), c.kind, c.content, nil).Question; got != c.want {
			t.Errorf("%s %s\nis kept as %q", c.kind, c.content, got)
		}
	}

	g.mock.listMessagesItems = []map[string]any{
		givenBack("om_f", "ou_b", "file", `{"file_key":"file_v3_0abc","file_name":"发布日志.txt"}`, time.Second),
		givenBack("om_sys", "", "system", `{"template":"{from_user} invited"}`, 2*time.Second),
		givenBack("om_pic", "ou_a", "image", `{"image_key":"img_v3_0abc"}`, 3*time.Second),
		givenBack("om_card", "cli_ci", "interactive", `{"title":"构建失败","elements":[]}`, 4*time.Second),
	}
	g.mock.byID = map[string]map[string]any{"om_pic": g.mock.listMessagesItems[2]}
	said("om_q", "text", text("@_user_1 这个报错怎么办"), map[string]any{"root_id": "om_pic", "parent_id": "om_pic"})
	if told := g.lastQuestion().Turn.LedgerBlock; !inOrder(told, "[他引用的这句，同事1说的]: （一张图片，这里看不到）", "[一个机器人]: 构建失败", "[同事2]: （文件：发布日志.txt，没有打开）") || strings.Contains(told, "_key") || strings.Contains(told, "ou_") || strings.Contains(told, "template") {
		t.Errorf("it is told %s", told)
	}
	g.mock.listMessagesItems = nil
	said("om_gone", "text", text("@_user_1 这个呢"), map[string]any{"root_id": "om_lost", "parent_id": "om_lost"})
	if told := g.lastQuestion().Turn.LedgerBlock; !strings.HasPrefix(told, "他引用了一条消息，你读不到") {
		t.Errorf("it is told %s", told)
	}
	if told := g.lastQuestion().Turn.PrefixBlock; !strings.Contains(told, "图片、文件和卡片你都看不到") {
		t.Errorf("it is told %s", told)
	}
}
