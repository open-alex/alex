package hub

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

const latelyMark = "[近况]"

// What he said elsewhere comes with the first sentence of a conversation, whichever
// way he begins it, and with no other.
func TestWhatHeBeginsKnowsWhatHeSaidElsewhere(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			sorted(t, h).says(decide.New, "", 1)
			saidAtTime(t, h, "上周的旧事", h.now().Add(-25*time.Hour), "把去年的合同归档", "归好了")
			tell(t, h, "", "把发布清单按日期排好")
			cmd := mac.dispatched(1)
			if strings.Contains(cmd.LedgerBlock, latelyMark) {
				t.Fatalf("there was nothing yet: %s", cmd.LedgerBlock)
			}
			mac.answers(cmd, "排好了，**一共 7 项**。\n\n最早的是周一那项，其余见文件。")
			other := tell(t, h, "", "给值班群起草一条通知")
			mac.answers(mac.dispatched(2), "写好了。")

			res := tell(t, h, "", "刚才那个再加一条")
			cmd = mac.dispatched(3)
			if res.ThreadID == other.ThreadID {
				t.Fatal("this began nothing")
			}
			k := talk{T: t}
			k.wantIn(cmd.LedgerBlock, latelyMark, "把发布清单按日期排好", "一共 7 项", "给值班群起草一条通知", "不是要你做的", "先问他", string(other.ThreadID), "回答完了")
			k.wantOut(cmd.LedgerBlock, "合同", "最早的是周一", "刚才那个再加一条")
			if a, b := strings.Index(cmd.LedgerBlock, "发布清单"), strings.Index(cmd.LedgerBlock, "起草"); a > b {
				t.Fatalf("the latest comes last: %s", cmd.LedgerBlock)
			}
			for _, m := range messagesIn(t, h, res.ThreadID) {
				if strings.Contains(m.Content, "发布清单") {
					t.Fatalf("it stands in the conversation: %s", m.Content)
				}
			}
			mac.answers(cmd, "加好了。")
			chat(t, h, "再看一遍", map[string]string{"thread_id": string(res.ThreadID), "harness": "cc"})
			if cmd = mac.dispatched(4); cmd.ThreadID != res.ThreadID || strings.Contains(cmd.LedgerBlock, latelyMark) {
				t.Fatalf("told again: %s", cmd.LedgerBlock)
			}
		})
	}
}

// It is his words that count, as they still stand, and nothing said before others.
func TestWhatHeSaidElsewhereIsOnlyHis(t *testing.T) {
	h, mac, _ := feishuDesk(t)
	k := talk{T: t}
	sorted(t, h).says(decide.New, "", 1)
	mac.answersOthers(func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "找财务"}
	})
	inGroup(t, h, "ou_owner", "群里问一下报销流程")

	n := 0
	begin := func(text string) SendResult {
		t.Helper()
		res := speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": text}, viaLocal)
		n++
		mac.answers(mac.dispatched(n), "答复"+fmt.Sprint(n))
		return res
	}
	tellFeishu(t, h, "om_back", "查一下体检报告")
	n++
	mac.answers(mac.dispatched(n), "三项偏高")
	if _, err := h.HandleFeishuRecall(t.Context(), "om_back"); err != nil {
		t.Fatal(err)
	}
	was := begin("草拟离职说明")
	if code, _, body := move(t, h, routeOf(t, h, was.ThreadID, "草拟离职说明"), ""); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	n++
	moved := mac.dispatched(n)
	k.wantOut(moved.LedgerBlock, latelyMark) // it brings along what came before it
	mac.answers(moved, "写在新的对话里了")
	kept := begin("核对八月的账单")
	th, err := h.store.GetThread(t.Context(), kept.ThreadID)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := h.store.AppendMessage(t.Context(), domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SenderType: "user", SenderID: "web", Content: "同事插了一句"})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.SetSystemState(t.Context(), "said-by:"+string(theirs.ID), "小周"); err != nil {
		t.Fatal(err)
	}
	tr := scheduled(t, h, "cron", "0 9 * * *")
	if w := webCall(t, h, "POST", "/api/v1/triggers/"+string(tr.ID)+"/fire", nil, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	n++
	run := mac.dispatched(n)
	k.wantOut(run.LedgerBlock, latelyMark, "账单")
	mac.answers(run, "都正常")

	begin("记一下今天的安排")
	now := mac.dispatched(n)
	k.wantIn(now.LedgerBlock, latelyMark, "核对八月的账单")
	k.wantOut(now.LedgerBlock, "体检", "偏高", "同事", "巡检", "报销", string(was.ThreadID))
	if strings.Count(now.LedgerBlock, "草拟离职说明") != 1 {
		t.Fatalf("it stands where he put it, and nowhere else: %s", now.LedgerBlock)
	}
}

// Neither a group, nor a goal, nor a program that asks hears of the rest of what he does.
func TestNobodyElseHearsWhatHeSaidElsewhere(t *testing.T) {
	h, mac := ownerDesk(t)
	mac.answersOthers(func(protocol.OutsiderParams) protocol.OutsiderResult {
		return protocol.OutsiderResult{Text: "在共享盘"}
	})
	k := talk{T: t}
	chat(t, h, "核对八月的账单", map[string]string{"harness": "cc"})
	mac.answers(mac.dispatched(1), "差 12.5 元")
	mid := newGoal(t, h, "整理值班手册", viaDomain)
	if code, said := tellGoal(t, h, mid, map[string]any{"instruction": "先写目录", "prompt": "先写目录"}, viaDomain); code != 200 {
		t.Fatalf("%d %s", code, said)
	}
	step := mac.dispatched(2)
	k.wantOut(step.LedgerBlock, latelyMark, "账单")
	mac.answers(step, "目录写好了")
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "列一下目录", "harness": "cc"}, noOwner)
	k.wantOut(mac.dispatched(3).LedgerBlock, latelyMark, "账单")
	_, q := inGroup(t, h, "ou_owner", "值班手册在哪")
	if raw := fmt.Sprintf("%+v", q); strings.Contains(raw, "账单") {
		t.Fatal(raw)
	}
}

// Six sentences at most, the latest, and a bounded text however long each of them is.
func TestWhatHeSaidElsewhereStaysShort(t *testing.T) {
	h, mac := ownerDesk(t)
	at := h.now().Add(-3 * time.Hour)
	for i := range 9 {
		saidAtTime(t, h, fmt.Sprintf("第%d件", i), at.Add(time.Duration(i)*time.Minute), fmt.Sprintf("第%d件：%s", i, strings.Repeat("长句", 300)), strings.Repeat("长答", 300), "再问一句"+fmt.Sprint(i))
	}
	chat(t, h, "上面那件怎么样了", map[string]string{"harness": "cc"})
	block := mac.dispatched(1).LedgerBlock
	_, block, _ = strings.Cut(block, latelyMark)
	block, _, _ = strings.Cut(block, "\n</alex_delta>")
	talk{T: t}.lines(block, 6)
	k := talk{T: t}
	k.wantIn(block, "第8件", "第7件", "第6件", "再问一句8")
	k.wantOut(block, "第5件", "再问一句5")
	if n := len([]rune(latelyMark + block)); n > 1200 {
		t.Fatalf("%d characters:\n%s", n, block)
	}
}

// lines counts the sentences in it, one to a line.
func (k talk) lines(block string, want int) {
	k.Helper()
	if n := strings.Count(block, "\n- "); n != want {
		k.Fatalf("%d lines, not %d:\n%s", n, want, block)
	}
}
