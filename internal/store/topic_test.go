package store

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
)

// matters is a store with conversations that go by their titles.
type matters struct {
	*Store
	t   *testing.T
	ids map[string]domain.ThreadID
}

func newMatters(t *testing.T) *matters {
	s, _ := openTestStore(t)
	return &matters{Store: s, t: t, ids: map[string]domain.ThreadID{}}
}

func (m *matters) chat(channel, id, trust string) domain.ChatID {
	m.t.Helper()
	c, err := m.UpsertChat(m.t.Context(), domain.Chat{Channel: channel, ExternalChatID: id, AgentID: "agt"})
	if err == nil && trust != "owner" {
		err = m.SetChatTrustDomain(m.t.Context(), c.ID, trust, nil)
	}
	if err != nil {
		m.t.Fatal(err)
	}
	return c.ID
}

func (m *matters) goal(title string) domain.MissionID {
	m.t.Helper()
	g, _, err := m.CreateMission(m.t.Context(), domain.Mission{AgentID: "agt", Title: title}, title, nil, nil, "owner")
	if err != nil {
		m.t.Fatal(err)
	}
	return g.ID
}

func (m *matters) opens(title, from string) *matters {
	return m.begins(title, domain.Thread{}, from)
}

func (m *matters) begins(title string, th domain.Thread, from string) *matters {
	m.t.Helper()
	if th.ChatID == "" {
		th.ChatID = m.chat("web", "main", "owner")
	}
	th.Title, th.AgentID = title, "agt"
	th, err := m.CreateThread(m.t.Context(), th, Origin{By: "owner", From: m.ids[from]})
	if err != nil {
		m.t.Fatal(err)
	}
	m.ids[title] = th.ID
	return m
}

// asks begins one with a sentence that was sorted, or that he sorted himself.
func (m *matters) asks(title, choice, picked string) {
	m.t.Helper()
	m.opens(title, "")
	if err := m.SaveRoute(m.t.Context(), Route{ID: domain.NewID("rte"), Channel: "web", Message: title, By: "model", Choice: choice, Picked: picked, ThreadID: m.ids[title]}); err != nil {
		m.t.Fatal(err)
	}
}

// are checks which conversations belong together, each topic by its name first.
func (m *matters) are(want ...string) {
	m.t.Helper()
	if got := m.now(); !slices.Equal(got, want) {
		m.t.Fatalf("%q, not %q", got, want)
	}
}

func (m *matters) now() (out []string) {
	m.t.Helper()
	list, err := m.queryThreads(m.t.Context(), `SELECT `+threadColumns+` FROM threads ORDER BY rowid`)
	if err != nil {
		m.t.Fatal(err)
	}
	title, ids := map[domain.ThreadID]string{}, []domain.ThreadID{}
	for _, th := range list {
		title[th.ID], ids = th.Title, append(ids, th.ID)
	}
	topics, err := m.Topics(m.t.Context(), ids)
	if err != nil {
		m.t.Fatal(err)
	}
	seen := map[domain.ThreadID]bool{}
	for _, id := range ids {
		in := topics[id]
		if in == nil || seen[in.ID] {
			continue
		}
		seen[in.ID] = true
		members, err := m.SameTopic(m.t.Context(), id)
		same := members.Threads
		if err != nil || len(same) != in.N {
			m.t.Fatalf("%v %+v %v", same, in, err)
		}
		names := []string{in.Title + "："}
		for _, one := range same {
			if topics[one] == nil || *topics[one] != *in {
				m.t.Fatalf("%s is in %+v, not in %+v", title[one], topics[one], in)
			}
			names = append(names, title[one])
		}
		out = append(out, strings.Join(names, " "))
	}
	return out
}

func (m *matters) did(c TopicChange, err error) TopicChange {
	m.t.Helper()
	if err != nil || c.ID == "" {
		m.t.Fatalf("%+v %v", c, err)
	}
	return c
}

// undoes takes a change back and checks that everything is as it was, also by whose
// say.
func (m *matters) undoes(was map[domain.ThreadID][2]string, c TopicChange) {
	m.t.Helper()
	if _, err := m.UndoTopicChange(m.t.Context(), c.ID); err != nil {
		m.t.Fatal(err)
	}
	for id, at := range m.places() {
		if at != was[id] {
			m.t.Fatalf("%s is at %v, not at %v", id, at, was[id])
		}
	}
	if _, err := m.UndoTopicChange(m.t.Context(), c.ID); err != nil {
		m.t.Fatalf("the click came twice: %v", err)
	}
}

func (m *matters) places() map[domain.ThreadID][2]string {
	m.t.Helper()
	rows, err := m.Reader().QueryContext(m.t.Context(), `SELECT id, topic_id, topic_by FROM threads`)
	if err != nil {
		m.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[domain.ThreadID][2]string{}
	for rows.Next() {
		var id domain.ThreadID
		var at [2]string
		if err := rows.Scan(&id, &at[0], &at[1]); err != nil {
			m.t.Fatal(err)
		}
		out[id] = at
	}
	if err := rows.Err(); err != nil {
		m.t.Fatal(err)
	}
	return out
}

func TestWhatWasOpenedFromAConversationStaysWithIt(t *testing.T) {
	m := newMatters(t).opens("整理手册", "").opens("核对联系人", "整理手册").opens("补上电话", "核对联系人").opens("写周报", "")
	m.are("整理手册： 整理手册 核对联系人 补上电话")
	ctx := t.Context()

	// It takes along what was opened from it.
	c := m.did(m.SplitThread(ctx, m.ids["核对联系人"]))
	m.are("核对联系人： 核对联系人 补上电话")
	m.opens("问一下物业", "补上电话").opens("排版", "整理手册")
	m.are("整理手册： 整理手册 排版", "核对联系人： 核对联系人 补上电话 问一下物业")
	if _, err := m.UndoTopicChange(ctx, c.ID); !errors.Is(err, ErrChangedSince) { // 问一下物业 goes by its number
		t.Fatal(err)
	}
	m.are("整理手册： 整理手册 排版", "核对联系人： 核对联系人 补上电话 问一下物业")

	m = newMatters(t).opens("整理手册", "").opens("核对联系人", "整理手册").opens("补上电话", "核对联系人")
	was := m.places()
	c = m.did(m.SplitThread(ctx, m.ids["核对联系人"]))
	m.undoes(was, c)
	m.are("整理手册： 整理手册 核对联系人 补上电话")

	// The first one leaves: the others go by the next one, also when all came from it.
	c = m.did(m.SplitThread(ctx, m.ids["整理手册"]))
	m.are("核对联系人： 核对联系人 补上电话")
	if !slices.Equal(c.Moved, []domain.ThreadID{m.ids["整理手册"]}) {
		t.Fatalf("%+v", c)
	}
	m.undoes(was, c)
	m.are("整理手册： 整理手册 核对联系人 补上电话")
	m.opens("写周报", "")
	if _, err := m.SplitThread(ctx, m.ids["写周报"]); !errors.Is(err, ErrTogether) {
		t.Fatal(err)
	}
}

func TestTheOwnerPutsConversationsTogether(t *testing.T) {
	ctx := t.Context()
	m := newMatters(t).opens("找酒店", "").opens("订机票", "").opens("比价", "订机票").opens("整理手册", "").opens("核对联系人", "整理手册")
	was := m.places()
	m.are("订机票： 订机票 比价", "整理手册： 整理手册 核对联系人")

	// What he chose keeps its name, also with an older one.
	c := m.did(m.FileThread(ctx, m.ids["找酒店"], m.ids["比价"]))
	m.are("订机票： 找酒店 订机票 比价", "整理手册： 整理手册 核对联系人")
	if c.Topic != m.ids["订机票"] {
		t.Fatalf("%+v", c)
	}
	m.undoes(was, c)

	// Two that are alone.
	m.opens("写周报", "").opens("写月报", "")
	was = m.places()
	c = m.did(m.FileThread(ctx, m.ids["写月报"], m.ids["写周报"]))
	m.are("订机票： 订机票 比价", "整理手册： 整理手册 核对联系人", "写周报： 写周报 写月报")
	m.undoes(was, c)

	// Two topics.
	c = m.did(m.MergeTopics(ctx, m.ids["核对联系人"], m.ids["订机票"]))
	m.are("订机票： 订机票 比价 整理手册 核对联系人")
	if len(c.Moved) != 2 {
		t.Fatalf("%+v", c)
	}
	if _, err := m.FileThread(ctx, m.ids["整理手册"], m.ids["比价"]); !errors.Is(err, ErrTogether) {
		t.Fatal(err)
	}
	m.undoes(was, c)
	m.are("订机票： 订机票 比价", "整理手册： 整理手册 核对联系人")
	if _, err := m.FileThread(ctx, m.ids["整理手册"], "thr_gone"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if _, err := m.UndoTopicChange(ctx, "top_gone"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}

	// What he put elsewhere since then stays there, and so does the rest.
	c = m.did(m.MergeTopics(ctx, m.ids["整理手册"], m.ids["订机票"]))
	m.did(m.SplitThread(ctx, m.ids["核对联系人"]))
	if _, err := m.UndoTopicChange(ctx, c.ID); !errors.Is(err, ErrChangedSince) {
		t.Fatal(err)
	}
	m.are("订机票： 订机票 比价 整理手册")
}

func TestConversationsAboutOneGoalStayTogether(t *testing.T) {
	ctx := t.Context()
	m := newMatters(t)
	move, garden := m.goal("搬家"), m.goal("种菜")
	m.begins("找车", domain.Thread{MissionID: move}, "").begins("打包", domain.Thread{MissionID: move}, "").begins("买种子", domain.Thread{MissionID: garden}, "")
	m.are("找车： 找车 打包")

	// A conversation that takes the goal on goes there with what was opened from it.
	link := func(goal domain.MissionID, title string) {
		t.Helper()
		if ok, err := m.LinkMissionThread(ctx, goal, m.ids[title]); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	m.opens("量尺寸", "").opens("画草图", "量尺寸")
	link(move, "量尺寸")
	m.are("找车： 找车 打包 量尺寸 画草图")
	m.opens("松土", "") // the owner says so while it is at work there
	if err := m.LinkRunningTurn(ctx, garden, m.ids["松土"], "", ""); err != nil {
		t.Fatal(err)
	}
	m.are("找车： 找车 打包 量尺寸 画草图", "买种子： 买种子 松土")

	// One the owner has taken out stays out, whatever goal it gets, and the others do
	// not follow it.
	m.did(m.SplitThread(ctx, m.ids["打包"]))
	link(move, "打包")
	link(move, "找车")
	m.are("找车： 找车 量尺寸 画草图", "买种子： 买种子 松土")
	m.opens("借工具", "")
	m.did(m.FileThread(ctx, m.ids["借工具"], m.ids["买种子"]))
	link(move, "借工具")
	m.are("找车： 找车 量尺寸 画草图", "买种子： 买种子 松土 借工具")
	m.begins("退租", domain.Thread{MissionID: move}, "")
	m.are("找车： 找车 量尺寸 画草图 退租", "买种子： 买种子 松土 借工具")

	// Nor does one that he has put apart, or put something with, before it got the goal.
	m.did(m.SplitThread(ctx, m.ids["画草图"]))
	link(move, "画草图")
	m.opens("列清单", "").opens("找仓库", "")
	m.did(m.FileThread(ctx, m.ids["找仓库"], m.ids["列清单"]))
	link(move, "列清单")
	m.are("找车： 找车 量尺寸 退租", "买种子： 买种子 松土 借工具", "列清单： 列清单 找仓库")

	// With one apart from one, the next goes to the one he has not touched.
	m = newMatters(t)
	move = m.goal("搬家")
	m.begins("找车", domain.Thread{MissionID: move}, "").begins("打包", domain.Thread{MissionID: move}, "")
	c := m.did(m.SplitThread(ctx, m.ids["打包"]))
	link(move, "找车")
	m.are()
	if _, err := m.UndoTopicChange(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	m.did(m.SplitThread(ctx, m.ids["找车"]))
	link(move, "打包")
	m.are()
	m.begins("退租", domain.Thread{MissionID: move}, "")
	m.are("打包： 打包 退租")

	// Where it was opened comes first.
	m.opens("整理手册", "").begins("贴标签", domain.Thread{MissionID: move}, "整理手册")
	m.are("打包： 打包 退租", "整理手册： 整理手册 贴标签")
}

func TestRunsOfAScheduleStayTogether(t *testing.T) {
	m := newMatters(t)
	morning, evening := m.chat("trigger", "trigger:trg_1", "owner"), m.chat("trigger", "trigger:trg_2", "owner")
	reading := m.chat("trigger", "main", "owner") // not of a schedule
	for i, chat := range []domain.ChatID{morning, evening, morning, reading, evening, morning, reading} {
		m.begins(fmt.Sprint(i), domain.Thread{ChatID: chat}, "")
	}
	m.are("0： 0 2 5", "1： 1 4")
	m.did(m.SplitThread(t.Context(), m.ids["2"]))
	m.begins("7", domain.Thread{ChatID: morning}, "")
	m.are("0： 0 5 7", "1： 1 4")
	m.did(m.MergeTopics(t.Context(), m.ids["0"], m.ids["1"]))
	m.begins("8", domain.Thread{ChatID: morning}, "")
	m.are("1： 0 1 4 5 7 8")
}

// Small talk, a look back, the overall progress and a list of work that was handed
// over have nothing in common with what is opened from them.
func TestSomeConversationsAreAboutNothingInParticular(t *testing.T) {
	ctx := t.Context()
	m := newMatters(t)
	m.asks("聊聊天气", decide.Chat, "")
	m.asks("今天做了什么", decide.Recap, "")
	m.asks("猜错了", decide.New, decide.Chat)
	m.begins("进度怎么样", domain.Thread{ChatID: m.chat("web", ProgressChat, "owner")}, "")
	m.asks("没完成的都做掉", decide.New, "")
	if err := m.SetCoverage(ctx, m.ids["没完成的都做掉"], []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	m.asks("整理手册", decide.New, "")
	for _, from := range []string{"聊聊天气", "今天做了什么", "猜错了", "进度怎么样", "没完成的都做掉"} {
		for i := range 3 {
			m.opens(fmt.Sprintf("%s %d", from, i), from)
		}
	}
	m.opens("核对联系人", "整理手册")
	m.are("整理手册： 整理手册 核对联系人")
	loose, err := m.OfNoMatter(ctx, slices.Collect(maps.Values(m.ids)))
	if err != nil || len(loose) != 4 {
		t.Fatal(loose, err)
	}
	for _, title := range []string{"聊聊天气", "今天做了什么", "猜错了", "进度怎么样"} {
		if !loose[m.ids[title]] {
			t.Error("not told of", title)
		}
		if _, err := m.FileThread(ctx, m.ids[title], m.ids["整理手册"]); !errors.Is(err, ErrNoMatter) {
			t.Fatal(title, err)
		}
		if _, err := m.FileThread(ctx, m.ids["整理手册"], m.ids[title]); !errors.Is(err, ErrNoMatter) {
			t.Fatal(title, err)
		}
	}

	// Once it has a goal it is about that.
	if ok, err := m.LinkMissionThread(ctx, m.goal("看天气"), m.ids["聊聊天气"]); err != nil || !ok {
		t.Fatal(ok, err)
	}
	m.opens("买伞", "聊聊天气")
	m.are("聊聊天气： 聊聊天气 买伞", "整理手册： 整理手册 核对联系人")
}

func TestGroupsHaveNoTopics(t *testing.T) {
	ctx := t.Context()
	m := newMatters(t)
	group, goal := m.chat("feishu", "ext:oc_1", "ext:oc_1"), m.goal("发布")
	m.begins("整理手册", domain.Thread{MissionID: goal}, "").begins("群里的事", domain.Thread{ChatID: group, MissionID: goal}, "").
		begins("群里又一件", domain.Thread{ChatID: group}, "整理手册").opens("从群里来", "群里的事").begins("发版", domain.Thread{MissionID: goal}, "")
	m.are("整理手册： 整理手册 发版")
	for _, two := range [][2]string{{"群里的事", "整理手册"}, {"整理手册", "群里的事"}} {
		if _, err := m.FileThread(ctx, m.ids[two[0]], m.ids[two[1]]); !errors.Is(err, ErrNoMatter) {
			t.Fatal(two, err)
		}
		if _, err := m.MergeTopics(ctx, m.ids[two[0]], m.ids[two[1]]); !errors.Is(err, ErrNoMatter) {
			t.Fatal(two, err)
		}
	}
	if _, err := m.SplitThread(ctx, m.ids["群里的事"]); !errors.Is(err, ErrNoMatter) {
		t.Fatal(err)
	}
	later := m.goal("上线")
	m.begins("群里先说的", domain.Thread{ChatID: group, MissionID: later}, "").begins("自己接着做", domain.Thread{MissionID: later}, "")
	m.are("整理手册： 整理手册 发版")
}

func TestATopicKeepsItsNameWhenItsFirstConversationIsPutAway(t *testing.T) {
	ctx := t.Context()
	m := newMatters(t).opens("整理手册", "").opens("核对联系人", "整理手册")
	yes := true
	if err := m.ChangeThread(ctx, m.ids["整理手册"], "值班手册", &yes); err != nil {
		t.Fatal(err)
	}
	m.are("值班手册： 值班手册 核对联系人")
}

// An old database gets its topics by the same rules, and loses nothing.
func TestOldConversationsGetTheirTopics(t *testing.T) {
	t.Run("the one before", func(t *testing.T) { oldConversations(t, "") })
	t.Run("the first ones", func(t *testing.T) { oldConversations(t, "ALTER TABLE chats DROP COLUMN trust_domain") })
}

func oldConversations(t *testing.T, older string) {
	ctx := t.Context()
	script, err := os.ReadFile("testdata/main-a31cf6e1.sql")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "alex.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	fill := []string{string(script)}
	add := func(format string, args ...any) { fill = append(fill, fmt.Sprintf(format, args...)) }
	const at = "'2026-12-20T08:00:00Z'"
	for id, chat := range map[string]string{"web": "'web','main','owner'", "run": "'trigger','trigger:trg_1','owner'", "grp": "'feishu','ext:oc_1','ext:oc_1'"} {
		add(`INSERT INTO chats(id,channel,external_chat_id,trust_domain,agent_id,created_at) VALUES('%s',%s,'agt',%s)`, id, chat, at)
	}
	for i, th := range [][3]string{{"web", "找车", "mis_1"}, {"web", "写周报", ""}, {"run", "晨报一", ""}, {"web", "打包", "mis_1"}, {"grp", "群里一", "mis_1"}, {"grp", "群里二", ""}, {"run", "晨报二", ""}, {"web", "写周报", ""}} {
		add(`INSERT INTO threads(id,chat_id,agent_id,title,mission_id,status,created_at,updated_at) VALUES('thr_%d','%s','agt','%s','%s','completed',%s,%s)`, i, th[0], th[1], th[2], at, at)
		for k := range i + 1 {
			add(`INSERT INTO messages(id,chat_id,thread_id,sender_type,direction,content,created_at) VALUES('msg_%d_%d','%s','thr_%d','user','inbound','第 %d 句',%s)`, i, k, th[0], i, k, at)
		}
	}
	if _, err = db.ExecContext(ctx, strings.Join(append(fill, older), ";\n")); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	want := []string{"找车： 找车 打包", "晨报一： 晨报一 晨报二"}
	for range 2 {
		s, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		m := &matters{Store: s, t: t}
		m.are(want...)
		var threads, messages, moves int
		if err := s.Reader().QueryRowContext(ctx, `SELECT (SELECT count(*) FROM threads),(SELECT count(*) FROM messages),(SELECT count(*) FROM topic_moves)`).Scan(&threads, &messages, &moves); err != nil {
			t.Fatal(err)
		}
		if threads < 8 || messages != 36 || moves != 0 {
			t.Fatalf("%d conversations, %d messages, %d moves", threads, messages, moves)
		}
		// The program before it knows of no topics when it opens one.
		if _, err := s.Writer().ExecContext(ctx, `INSERT OR IGNORE INTO threads(id,chat_id,agent_id,title,mission_id,status,created_at,updated_at,came_from) VALUES('thr_8','web','agt','退租','mis_1','completed',`+at+`,`+at+`,''),('thr_9','web','agt','比价','','completed',`+at+`,`+at+`,'thr_1')`); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		want = []string{"找车： 找车 打包 退租", "写周报： 写周报 比价", "晨报一： 晨报一 晨报二"}
	}
}
