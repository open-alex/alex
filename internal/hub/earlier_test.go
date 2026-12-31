package hub

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// Devices in these tests report no end by themselves.
func init() { stopSoon = 0 }

// The receipt on the home page and in Feishu is not changed afterwards. It waits
// a moment to say that it has stopped, and what waits for a yes does not run.
func TestAStopReceiptSaysHowItEnded(t *testing.T) {
	stopSoon = 10 * time.Second // nothing here takes that long, except to wait for it
	t.Cleanup(func() { stopSoon = 0 })
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			d.says(decide.New, "", 1)
			waits := tell(t, h, "", "改记账脚本的报错").ThreadID
			mac.dispatched(1)
			tell(t, h, "", "跑全量备份")
			mac.dispatched(2)
			tell(t, h, "", "每个星座写一段")
			cmd := mac.dispatched(3)
			if _, err := h.store.Writer().Exec(`UPDATE threads SET status='waiting_approval' WHERE id=?`, waits); err != nil {
				t.Fatal(err)
			}
			d.says(decide.Stop, "每个星座写一段", 0.99)
			var ends sync.WaitGroup
			ends.Go(func() {
				mac.stopped(1)
				mac.killed(cmd)
			})
			defer ends.Wait()
			if res := tell(t, h, "", "星座那个停掉吧"); res.StatusText != "停的是「每个星座写一段」。已停止。另外还有 1 件在跑、1 件在等你批准，没有动。" {
				t.Errorf("%q", res.StatusText)
			}
		})
	}
	// Told to stop everything, all are told at once and none waits for another.
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	chat(t, h, "整理值班手册", map[string]string{"harness": "cc"})
	chat(t, h, "核对发布清单", map[string]string{"harness": "cc"})
	a, b := mac.dispatched(1), mac.dispatched(2)
	d.says(decide.StopAll, "", 0.99)
	var ends sync.WaitGroup
	ends.Go(func() {
		mac.stopped(2)
		mac.killed(b)
		mac.killed(a)
	})
	defer ends.Wait()
	if res := sayInFeishu(t, h, "", "都先停了吧"); strings.Count(res.StatusText, "已停止。") != 2 {
		t.Errorf("%q", res.StatusText)
	}
	// A device that is away says nothing for a long time, so nobody waits for it.
	ends.Wait()
	chat(t, h, "翻译说明书", map[string]string{"harness": "cc"})
	mac.dispatched(3)
	mac.drop()
	d.says(decide.Stop, "翻译说明书", 0.99)
	from := time.Now()
	if res := sayInFeishu(t, h, "", "翻译那个停掉"); res.RouteAction != "stopped" || strings.Contains(res.StatusText, "已停止。") || time.Since(from) >= stopSoon {
		t.Errorf("after %s: %q", time.Since(from), res.StatusText)
	}
}

// A sentence that was moved is done where it went to. The executor it was taken
// from has heard it, and would do it there as well with the next words.
func TestAMovedSentenceIsNotDoneTwice(t *testing.T) {
	const letter, one, next = "给楼上写封信，说装修太吵", "再来个发给物业的 硬气点", "门牌号先空着"
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	from := chat(t, h, letter, map[string]string{"harness": "cc"}).ThreadID
	first := mac.dispatched(1)
	mac.works(first, "native")
	mac.answers(first, "楼上的邻居，您好：最近装修的声音……")
	th, err := h.store.GetThread(t.Context(), from)
	if err == nil { // what he took back meanwhile was never said
		_, err = h.store.AppendMessage(t.Context(), domain.Message{ChatID: th.ChatID, ThreadID: from, SenderType: "user", SenderID: "web", Direction: "inbound", Recalled: true})
	}
	if err != nil {
		t.Fatal(err)
	}
	d.says(decide.Say, letter, 0.95)
	sayOnWeb(viaDomain)(t, h, "", one)
	cmd := mac.dispatched(2)
	mac.event(cmd.SessionID, protocol.EventAssistantDelta, ending(cmd, map[string]any{"text": strings.Repeat("物业负责人，关于五楼施工扰民一事，", 4), "part": "1"}))
	code, res, body := move(t, h, routeOf(t, h, from, one), "")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	// Where it went, it can be understood.
	if got := mac.dispatched(3); got.ThreadID != res.ThreadID || !strings.HasPrefix(got.UserPrompt, one) || !strings.Contains(got.UserPrompt, letter) || !strings.Contains(got.UserPrompt, "楼上的邻居") {
		t.Fatalf("%s", got.UserPrompt)
	}
	if said := openThread(t, h, res.ThreadID).said(); strings.Contains(said, letter) {
		t.Fatalf("the page shows\n%s", said)
	}
	mac.stopped(1)
	mac.killed(cmd)
	for i, words := range []string{next, "署名也空着"} {
		tell(t, h, from, words, nil)
		got := mac.dispatched(4 + i)
		if told := strings.Contains(got.LedgerBlock, "已经挪走") && strings.Contains(got.LedgerBlock, one); told != (i == 0) || strings.Contains(got.LedgerBlock, "没写完的回答") {
			t.Errorf("%s: %s", words, got.LedgerBlock)
		}
		mac.answers(got, "好的")
	}
	// Nor does another executor that takes over hear of it.
	tell(t, h, from, "换你来", map[string]any{"harness": "fake"})
	if got := mac.dispatched(6); !strings.Contains(got.LedgerBlock, "署名也空着") || strings.Contains(got.LedgerBlock, one) {
		t.Errorf("%s", got.LedgerBlock)
	}
}

// What was just stopped is settled. "Never mind, drop it" right after it is about
// what is left, and "go on" is, too.
func TestAStopIsNotWhatTheNextSentenceIsAbout(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			d.says(decide.New, "", 1)
			left := tell(t, h, "", "改记账脚本的报错").ThreadID
			mac.dispatched(1)
			stars := tell(t, h, "", "每个星座写一段").ThreadID
			cmd := mac.dispatched(2)
			d.says(decide.Stop, "每个星座写一段", 0.99)
			if res := tell(t, h, "", "星座那个停掉吧"); res.RouteAction != "stopped" || res.ThreadID != stars {
				t.Fatalf("%+v", res)
			}
			for _, reported := range []bool{false, true} { // its device may take a moment
				if reported {
					mac.killed(cmd)
				}
				d.says(decide.Which, "", 1)
				res := tell(t, h, "", "算了 不改了")
				if res.Asking == nil {
					t.Fatalf("%+v", res)
				}
				talks, just, _ := d.shown()
				d.mu.Lock()
				means := d.asked[len(d.asked)-1]
				d.mu.Unlock()
				stops := 0
				for _, talk := range talks {
					about := means[decide.Say+"_"+talk.ID]
					if _, may := means[decide.Stop+"_"+talk.ID]; may {
						stops++
					}
					if talk.Title != "每个星座写一段" {
						continue
					}
					if just["conversation"] != talk.ID || just["user"] != "星座那个停掉吧" || !strings.Contains(just["assistant"], "stopped") || !strings.Contains(about, "just stopped") || strings.Contains(about, "here just now") || talk.Status != "刚刚被本人停下" {
						t.Errorf("reported %v: %v %s %s", reported, just, talk.Status, about)
					}
				}
				if code, body := pick(t, h, res.Asking.ID, "", viaLocal); code != 200 { // or it would be what came last
					t.Fatal(body)
				}
				if alone := means[option(means, decide.Stop, "改记账脚本的报错")]; stops != 1 || !strings.Contains(alone, "Nothing else runs") {
					t.Errorf("reported %v: %v", reported, means)
				}
			}
			// Another word to it, and that is what was said last.
			d.says(decide.Say, "每个星座写一段", 1)
			if res := tell(t, h, "", "还是写完吧"); res.ThreadID != stars {
				t.Fatalf("%+v", res)
			}
			mac.answers(mac.dispatched(3), "写完了")
			d.says(decide.Which, "", 1)
			tell(t, h, "", "再短一点")
			if _, just, _ := d.shown(); just["user"] != "还是写完吧" || strings.Contains(just["assistant"], "stopped") {
				t.Errorf("%v", just)
			}
			if !running(t, h, left) {
				t.Error("the other one was stopped")
			}
		})
	}
}

// The classifier gets to see the latest conversations only. One further back is
// looked up by the words of the sentence before a new one is begun.
func TestAConversationFromFurtherBackIsFound(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			d.says(decide.New, "", 1)
			old := []struct{ first, answer, then, meant string }{
				{"写个悬疑小说开头，主角是修空调的", "老周说，空调不会撒谎。", "修空调那小说 女主给起个名", decide.New},
				{"看看这张超市小票", "鸡蛋算了两遍，多收了 12 块。", "那张小票到底多收我多少来着", decide.Chat},
				{"弄个一周健身计划，在家练，要表格", "周一练腿……", "健身计滑里周日也去掉吧 太类了", decide.Which},
			}
			var ids []domain.ThreadID
			for i, one := range old {
				ids = append(ids, tell(t, h, "", one.first).ThreadID)
				mac.answers(mac.dispatched(i+1), one.answer)
			}
			for i := range 24 { // more than any list shows, all of them with a word in common
				tell(t, h, "", fmt.Sprintf("帮我查一下第 %d 件", i))
				mac.rest(len(old) + i + 1)
			}
			d.mu.Lock()
			d.where = map[string]string{}
			for _, one := range old {
				d.where[one.then] = plainLabel(titleFrom(one.first), 30)
			}
			d.mu.Unlock()
			for i, one := range old {
				d.says(one.meant, "", 0.97)
				if res := tell(t, h, "", one.then); res.ThreadID != ids[i] || res.RouteAction != "append_warm" || res.RouteConfidence != 0.9 {
					t.Fatalf("%s: %+v", one.then, res)
				}
				mac.rest(len(old) + 24 + i + 1)
			}
			// It is asked about nothing that shares only a common word with the
			// sentence, and an unsure answer changes nothing.
			d.mu.Lock()
			d.back, d.where, d.sure = nil, map[string]string{"空调的滤网多久换一次": "悬疑小说开头"}, 0.6
			d.mu.Unlock()
			d.says(decide.New, "", 0.97)
			if res := tell(t, h, "", "帮我查一下天气"); res.RouteAction != "new_session" || len(d.back) != 0 {
				t.Fatalf("%+v %v", res, d.back)
			}
			for i := range 9 { // they are too far back again
				mac.rest(len(old) + 24 + len(old) + i + 1)
				tell(t, h, "", fmt.Sprintf("帮我查一下另外第 %d 件", i))
			}
			if res := tell(t, h, "", "空调的滤网多久换一次"); res.RouteAction != "new_session" || len(d.back) != 1 {
				t.Fatalf("%+v %v", res, d.back)
			}
			// Nor is one looked for when he asks for a new one.
			own := "新开一个对话，修空调那小说换个写法"
			d.mu.Lock()
			d.back, d.where, d.sure = nil, map[string]string{own: "into a conversation of its own"}, 0.97
			d.mu.Unlock()
			if res := tell(t, h, "", own); res.RouteAction != "new_session" || len(d.back) != 0 {
				t.Fatalf("%+v %v", res, d.back)
			}
		})
	}
}

// "Open a new conversation: ..." is taken at its word, however much an earlier one
// is like it, and is not looked for further back either.
func TestAConversationOfItsOwnWhenHeAsksForOne(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			d.says(decide.New, "", 1)
			before := "新开一个对话：加一个 total 命令，要有测试"
			first := tell(t, h, "", before).ThreadID
			mac.answers(mac.dispatched(1), "加好了")
			again := "新开一个对话：加一个 del 命令，要有测试"
			d.mu.Lock()
			d.where, d.sure = map[string]string{again: "into a conversation of its own"}, 0.94
			d.mu.Unlock()
			d.says(decide.Say, plainLabel(titleFrom(before), 30), 0.99)
			if res := tell(t, h, "", again); res.ThreadID != first {
				t.Fatalf("not sure enough: %+v", res)
			}
			mac.answers(mac.dispatched(2), "也加好了")
			d.mu.Lock()
			d.sure, d.back = 0.99, nil
			d.mu.Unlock()
			for _, choice := range []string{decide.Say, decide.New} { // and when the choice itself says so
				d.says(choice, map[string]string{decide.Say: plainLabel(titleFrom(before), 30)}[choice], 0.99)
				res := tell(t, h, "", again)
				if res.ThreadID == first || res.RouteAction != "new_session" || len(d.back) != 0 {
					t.Fatalf("%s: %+v %v", choice, res, d.back)
				}
			}
		})
	}
}

// What others wrote, or can read, is neither looked through nor offered.
func TestLookingFurtherBackLeavesGroupsOut(t *testing.T) {
	h, _ := ownerDesk(t)
	d := sorted(t, h)
	now := time.Now().Add(-48 * time.Hour)
	chat, err := h.store.UpsertChat(t.Context(), domain.Chat{ID: domain.ChatID(domain.NewID("cht")), AgentID: "agt", Channel: "feishu", ExternalChatID: domain.ExternalTrustDomain("oc_group"), TrustDomain: domain.ExternalTrustDomain("oc_group"), CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	th, err := h.store.CreateThread(t.Context(), domain.Thread{ID: domain.ThreadID(domain.NewID("thr")), ChatID: chat.ID, Title: "修空调的小说", Status: "completed", CreatedAt: now, UpdatedAt: now}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.AppendMessage(t.Context(), domain.Message{ChatID: chat.ID, ThreadID: th.ID, SenderType: "user", SenderID: "feishu", Content: "修空调的小说写好了"}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.store.CreateSession(t.Context(), domain.Session{ID: domain.SessionID(domain.NewID("ses")), ThreadID: th.ID, NodeID: "nod_test", Harness: domain.HarnessCC, Status: domain.SessionCompleted, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	d.says(decide.New, "", 1)
	if res := sayOnWeb(viaDomain)(t, h, "", "修空调那小说 女主给起个名"); res.RouteAction != "new_session" || len(d.back) != 0 {
		t.Fatalf("%+v %v", res, d.back)
	}
}
