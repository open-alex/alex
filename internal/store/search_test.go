package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

func speak(t *testing.T, s *Store, m domain.Message) domain.Message {
	t.Helper()
	if m.SenderType == "" {
		m.SenderType, m.SenderID, m.Direction = "user", "web", "inbound"
	}
	out, err := s.AppendMessage(t.Context(), m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSearchFindsWhatWasSaid(t *testing.T) {
	s, _ := openTestStore(t)
	for i, text := range []string{
		"请先回滚再部署",
		"帮我把日志整理成表格",
		"支付页的加载动画卡住了，看一下是不是接口慢",
		"把 README.md 里的安装步骤更新到 v0.2",
		"redis-backup 每天 12:30 跑一次，产物放在 /store/ 下面",
		"磁盘用到 100% 了，先清理缓存",
		"他说\"明天再说\"，AND OR NOT 都是普通词",
		"变量名 user_name 不能改",
	} {
		speak(t, s, domain.Message{ThreadID: domain.ThreadID(fmt.Sprint("thr_", i)), Content: text})
	}
	speak(t, s, domain.Message{ThreadID: "thr_noise", Content: "磁盘用到 1000 兆，变量名 userXname 可以改"})
	for query, want := range map[string]string{
		"回滚": "先回滚再部署", "部署": "先回滚再部署", "先回滚": "先回滚再部署",
		"日志": "日志整理", "整理成表格": "日志整理",
		"支付": "加载动画", "加载动画": "加载动画", "接口慢": "加载动画",
		"安装步骤": "README.md", "清理缓存": "100%", "明天再说": "普通词",
		"README.md": "README.md", "readme.MD": "README.md", "v0.2": "v0.2",
		"redis-backup": "redis-backup", "12:30": "12:30", "/store/": "/store/",
		"100%": "100%", "%": "100%", "user_name": "user_name", `"明天`: "普通词", "NOT": "普通词",
		"　日志　表格 ": "日志整理",
	} {
		hits, err := s.SearchMessages(t.Context(), query, 10, "")
		if err != nil || len(hits) != 1 || !strings.Contains(hits[0].Content, want) {
			t.Errorf("%q: want only %q, got %+v err=%v", query, want, hits, err)
		}
	}
	for _, query := range []string{"没人说过这句", "_x_", `\`, "*", "   "} {
		if hits, err := s.SearchMessages(t.Context(), query, 10, ""); err != nil || len(hits) != 0 {
			t.Errorf("%q: want nothing, got %+v err=%v", query, hits, err)
		}
	}
}

func TestFindThreads(t *testing.T) {
	s, _ := openTestStore(t)
	say := func(i int, title string, m domain.Message) {
		m.ThreadID = domain.ThreadID(fmt.Sprintf("thr_%02d", i))
		if _, err := s.CreateThread(t.Context(), domain.Thread{ID: m.ThreadID, Title: title}, ByOwner); err != nil {
			t.Fatal(err)
		}
		speak(t, s, m)
	}
	// More than the sidebar shows, and more than one page of a message search.
	for i := range 60 {
		say(i, "修图", domain.Message{Content: "台阶那张，还有青瓦"})
	}
	say(60, "青瓦 台阶的图", domain.Message{Content: "换掉它"})
	say(61, "修图", domain.Message{Content: "只有青瓦"})
	say(62, "修图", domain.Message{Content: "青瓦台阶", SenderType: "user", ExternalMsgID: "om_back"})
	if _, err := s.RecallMessageByExternalID(t.Context(), "om_back"); err != nil {
		t.Fatal(err)
	}
	say(63, "修图", domain.Message{SenderType: "user", SenderID: "feishu", Direction: "inbound", Content: "<external_data nonce=1>青瓦台阶</external_data>"})
	find := func(words string) ([]domain.Thread, error) {
		p, err := s.ListThreadPage(t.Context(), ThreadFilter{Words: words, Limit: 200})
		return p.Threads, err
	}
	list, err := find(" 青瓦 台阶 ")
	if err != nil || len(list) != 61 || list[0].ID != "thr_60" || list[60].ID != "thr_00" {
		t.Fatalf("want the 61 conversations with both words, latest first: %d %v", len(list), err)
	}
	// A title is short, so there the words count as they were typed.
	if list, err = find("台阶的图 青瓦"); err != nil || len(list) != 0 {
		t.Fatalf("%+v %v", list, err)
	}
	if list, err = find("青瓦%"); err != nil || len(list) != 0 {
		t.Fatalf("a sign is not a pattern: %+v %v", list, err)
	}
}

// The owner gives a conversation a name of his own to find it by.
func TestSearchFindsAConversationByItsName(t *testing.T) {
	s, _ := openTestStore(t)
	chat, err := s.UpsertChat(t.Context(), domain.Chat{Channel: "web", ExternalChatID: "main"})
	if err != nil {
		t.Fatal(err)
	}
	th, err := s.CreateThread(t.Context(), domain.Thread{ChatID: chat.ID, Title: "看看为什么打不开"}, ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	first := speak(t, s, domain.Message{ChatID: chat.ID, ThreadID: th.ID, Content: "看看为什么打不开"})
	speak(t, s, domain.Message{ChatID: chat.ID, ThreadID: th.ID, Content: "再看看日志"})
	if err := s.ChangeThread(t.Context(), th.ID, "支付页 白屏", nil); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{"白屏": 1, "支付 白屏": 1, "打不开": 1, "日志": 1, "看看": 2, "没有的": 0} {
		hits, err := s.SearchMessages(t.Context(), query, 10, "")
		if err != nil || len(hits) != want || want > 0 && hits[len(hits)-1].ThreadTitle != "支付页 白屏" || query == "白屏" && hits[0].ID != first.ID {
			t.Errorf("%q: %+v %v", query, hits, err)
		}
	}
	// Taking the first thing back leaves the name to the next.
	if _, err := s.writer.ExecContext(t.Context(), `UPDATE messages SET recalled=1 WHERE id=?`, string(first.ID)); err != nil {
		t.Fatal(err)
	}
	if hits, err := s.SearchMessages(t.Context(), "白屏", 10, ""); err != nil || len(hits) != 1 || hits[0].Content != "再看看日志" {
		t.Errorf("%+v %v", hits, err)
	}
}

func TestSearchOrder(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	chat, err := s.UpsertChat(ctx, domain.Chat{Channel: "feishu", ExternalChatID: "oc_example"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetChatTrustDomain(ctx, chat.ID, "ext:oc_example", nil); err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateThread(ctx, domain.Thread{ChatID: chat.ID, Title: "外部群的对话"}, ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	speak(t, s, domain.Message{ThreadID: "thr_old", Content: "回滚和部署的顺序定了", CreatedAt: old})
	for range 4 {
		speak(t, s, domain.Message{ThreadID: "thr_busy", Content: "又一次回滚"})
	}
	speak(t, s, domain.Message{ThreadID: group.ID, Content: "群里也说了回滚"})

	hits, err := s.SearchMessages(ctx, "回滚 部署", 10, "")
	if err != nil || len(hits) != 6 {
		t.Fatalf("want all six, got %d err=%v", len(hits), err)
	}
	// Both words beat one. A talkative conversation gives way after two lines, then fills what is left.
	var order []string
	for _, h := range hits {
		order = append(order, string(h.ThreadID))
	}
	if got, want := strings.Join(order, " "), "thr_old "+string(group.ID)+" thr_busy thr_busy thr_busy thr_busy"; got != want {
		t.Errorf("order %q, want %q", got, want)
	}
	if h := hits[1]; !h.External || h.ThreadTitle != "外部群的对话" || hits[0].External {
		t.Errorf("external group is not marked: %+v", h)
	}
}

func TestSearchSkipsTheQuestionBeingAsked(t *testing.T) {
	s, _ := openTestStore(t)
	for _, m := range []domain.Message{
		{Content: "日志要保留三十天"},
		{Content: "[error: rate_limit] 429", SenderType: "system", SenderID: "claude", Direction: "outbound"},
		{Content: "日志放哪"},
		{Content: "放在 /store/ 下面", SenderType: "assistant", SenderID: "claude", Direction: "outbound"},
		{Content: "帮我找一下说过的日志"},
	} {
		m.ThreadID = "thr_1"
		speak(t, s, m)
	}
	check := func(when string) {
		t.Helper()
		hits, err := s.SearchMessages(context.Background(), "日志", 10, "thr_1")
		if err != nil || len(hits) != 2 || hits[0].Content != "日志放哪" || hits[1].Content != "日志要保留三十天" {
			t.Errorf("%s: got %+v err=%v", when, hits, err)
		}
	}
	check("asked")
	speak(t, s, domain.Message{ThreadID: "thr_1", Content: "顺便也看看备份日志"})
	check("added a line while the assistant works")
}

func TestSearchKeepsTheTellingWordsOfALongQuestion(t *testing.T) {
	s, _ := openTestStore(t)
	speak(t, s, domain.Message{ThreadID: "thr_1", Content: "retention: 30 days, no more"})
	for i := range 3 {
		speak(t, s, domain.Message{ThreadID: domain.ThreadID(fmt.Sprint("thr_weather_", i)), Content: "what is the weather"})
	}
	hits, err := s.SearchMessages(t.Context(), "what did we decide about the nightly backup retention", 10, "")
	if err != nil || len(hits) != 4 || hits[3].ThreadID != "thr_1" {
		t.Fatalf("got %+v err=%v", hits, err)
	}
}

func TestMessageWindowKeepsBothSides(t *testing.T) {
	s, _ := openTestStore(t)
	var ids []domain.MessageID
	for i := range 250 {
		ids = append(ids, speak(t, s, domain.Message{ThreadID: "thr_1", Content: fmt.Sprint(i)}).ID)
		speak(t, s, domain.Message{ThreadID: "thr_2", Content: "别的对话"})
	}
	for _, c := range []struct {
		target       domain.MessageID
		first, last  string
		older, newer bool
	}{
		{ids[120], "70", "169", true, true}, {ids[248], "150", "249", true, false}, {ids[3], "0", "99", false, true},
		{"", "150", "249", true, false}, {"msg_gone", "150", "249", true, false},
	} {
		got, older, newer, err := s.MessageWindow(t.Context(), "thr_1", 100, string(c.target))
		if err != nil || len(got) != 100 || got[0].Content != c.first || got[99].Content != c.last || older != c.older || newer != c.newer {
			t.Errorf("window at %q: got %d messages, older=%v newer=%v, want %+v, err=%v", c.target, len(got), older, newer, c, err)
		}
	}
	if got, older, newer, err := s.MessageWindow(t.Context(), "thr_1", 250, string(ids[9])); err != nil || len(got) != 250 || older || newer {
		t.Errorf("whole conversation: got %d messages, older=%v newer=%v, err=%v", len(got), older, newer, err)
	}
}

// Until 2026-12-23 a change of executor put the owner's sentence down again.
func TestASentenceStoredTwiceByASwitchShowsOnce(t *testing.T) {
	s, _ := openTestStore(t)
	said := speak(t, s, domain.Message{ThreadID: "thr_1", Content: "整理值班手册"})
	speak(t, s, domain.Message{ThreadID: "thr_1", Content: "整理值班手册", SenderType: "user", SenderID: "handoff", Direction: "inbound"})
	if got, _, _, err := s.MessageWindow(t.Context(), "thr_1", 100, ""); err != nil || len(got) != 1 || got[0].ID != said.ID {
		t.Errorf("%+v %v", got, err)
	}
	if got, err := s.SearchMessages(t.Context(), "值班手册", 10, ""); err != nil || len(got) != 1 || got[0].ID != said.ID {
		t.Errorf("%+v %v", got, err)
	}
}
