package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

const sumUp = "前面的内容已压缩"

// compacts has the executor sum up what was said so far, as record seq of its device.
func (k *talk) compacts(cmd protocol.DispatchCommandParams, seq int64) {
	raw, _ := json.Marshal(ending(cmd, map[string]any{}))
	k.h.handleNodeEvent(k.Context(), protocol.NodeEventParams{Seq: seq, SessionID: cmd.SessionID, EventType: protocol.EventContextCompacted, Payload: raw})
}

// says lists the conversation as it reads: who, and the words.
func (k *talk) says() (lines []string) {
	k.Helper()
	for _, m := range k.page() {
		lines = append(lines, m.SenderType+":"+m.Content)
	}
	return lines
}

func (k *talk) summedUp(cmd protocol.DispatchCommandParams, want int) {
	k.Helper()
	if n, err := k.h.store.Compactions(k.Context(), cmd.SessionID); err != nil || n != want {
		k.Fatalf("summed up %d times, not %d: %v", n, want, err)
	}
}

// Each time an executor sums up what was said there is one line, where it happened.
// The turn goes on, and nobody is told anything in Feishu.
func TestSummingUpLeavesOneLine(t *testing.T) {
	k := newTalk(t)
	cmd := k.send("把八月的账单核对一遍", nil, nil)
	k.starts(cmd)
	k.compacts(cmd, 7)
	k.compacts(cmd, 7) // the device did not hear that it had arrived
	if sess, err := k.h.store.GetSession(k.Context(), cmd.SessionID); err != nil || sess.Status != domain.SessionRunning {
		t.Fatalf("%+v %v", sess, err)
	}
	k.compacts(cmd, 9)
	k.answers(cmd, "核对完了。")
	want := "user:把八月的账单核对一遍|system:" + sumUp + "|system:" + sumUp + "|assistant:核对完了。"
	if got := strings.Join(k.says(), "|"); got != want {
		t.Fatalf("%s\nnot\n%s", got, want)
	}
	k.summedUp(cmd, 2)
	var out int
	if err := k.h.store.Reader().QueryRow(`SELECT count(*) FROM outbox WHERE instr(payload_json,?)>0`, sumUp).Scan(&out); err != nil || out != 0 {
		t.Fatalf("%d in Feishu, %v", out, err)
	}
	found, err := k.h.store.SearchMessages(t.Context(), "压缩", 10, "")
	if err != nil || len(found) != 0 {
		t.Fatalf("a search finds the line: %+v %v", found, err)
	}
}

// The line stays off the main desk when it was another conversation, and can still be
// opened from there. Each disclosure belongs to its own event, never to the latest session usage.
func TestCompactionOnTimeline(t *testing.T) {
	k := newTalk(t)
	k.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	cmd := k.send("整理交接清单", map[string]any{"harness": "cc"}, viaDomain)
	k.starts(cmd)
	k.compacts(cmd, 7) // an older device has no details
	raw, _ := json.Marshal(ending(cmd, map[string]any{"compaction": map[string]any{
		"pre_tokens": 0, "summary": "保留交接时间。 password=example1234",
	}}))
	for range 2 {
		k.h.handleNodeEvent(t.Context(), protocol.NodeEventParams{Seq: 8, SessionID: cmd.SessionID, EventType: protocol.EventContextCompacted, Payload: raw})
	}
	k.answers(cmd, "前面的内容已压缩") // answer text is never a notice
	rows := timelineOf(t, k.h, "").Rows
	if len(rows) != 4 || rows[0].State != "done" || rows[1].Kind != "compacted" || rows[1].HasCompaction || !rows[2].HasCompaction || rows[3].Kind != "answer" {
		t.Fatalf("wrong pairing: %s", reads(rows))
	}
	if err := switchDesk(t.Context(), k.h, true); err != nil {
		t.Fatal(err)
	}
	row := rows[2]
	if err := k.h.store.MarkFromChatPage(t.Context(), domain.MessageID(rows[0].ID)); err != nil {
		t.Fatal(err)
	}
	desk := timelineOf(t, k.h, "").Rows
	if len(desk) != 0 {
		t.Fatalf("the desk shows another conversation: %s", reads(desk))
	}
	for _, path := range []string{"/api/v1/timeline", "/api/v1/threads/" + string(cmd.ThreadID)} {
		k.wantOut(string(k.call("GET", path, nil)), "保留交接时间", "example1234")
	}
	d := wholeOf(t, k.h, row.ID).Compaction
	if d == nil || d.PreTokens == nil || *d.PreTokens != 0 || d.PostTokens != nil || !strings.Contains(d.Summary, "保留交接时间") || strings.Contains(d.Summary, "example1234") {
		t.Fatalf("wrong disclosure: %+v", d)
	}
	if wholeOf(t, k.h, rows[1].ID).Compaction != nil {
		t.Fatal("older line acquired details")
	}
}

// The desk says when it summed itself up, and only then. What others did in between
// takes no place on a page, nor does it make one that is empty.
func TestDeskTellsOnlyItsOwnCompactions(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCC)
	r.h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	seq := int64(1000)
	compacts := func(cmd protocol.DispatchCommandParams) {
		seq++
		raw, _ := json.Marshal(ending(cmd, map[string]any{}))
		r.h.handleNodeEvent(t.Context(), protocol.NodeEventParams{Seq: seq, SessionID: cmd.SessionID, EventType: protocol.EventContextCompacted, Payload: raw})
	}
	other := r.says("单独核对八月账单", map[string]any{"force_new_session": true})
	work := r.work(other.ThreadID, 1)
	for range 5 {
		compacts(work)
	}
	r.ends(work, "账单核对完了")
	r.desk = ""
	r.says("今天有什么安排", nil)
	cmd := r.turn(1)
	compacts(cmd)
	r.settles(cmd, "done", "", eventAbout(t, cmd, "今天有什么安排"))
	r.ends(cmd, "没有安排")

	var own, pages int
	for query := "?limit=1"; ; pages++ {
		page := timelineOf(t, r.h, query)
		if len(page.Rows) == 0 || pages > 20 {
			t.Fatalf("page %d is empty or without end", pages)
		}
		for _, row := range page.Rows {
			if row.Kind != "compacted" {
				continue
			}
			if own++; row.Thread.ID != r.desk {
				t.Fatalf("compaction of another conversation on the desk: %s", reads(page.Rows))
			}
		}
		if page.Before == "" {
			break
		}
		query = fmt.Sprintf("?limit=1&before=%s", page.Before)
	}
	if own != 1 {
		t.Fatalf("the desk tells %d of its own, not 1", own)
	}
}

// A summary may have lost what the owner asked for. The next sentence brings along
// all of it, in his words and once, and so does everything told only when it changes.
func TestAfterSummingUpItHearsAgainWhatTheOwnerWants(t *testing.T) {
	k := newTalk(t)
	cmd := k.send("给值班手册写一章，端口写 7431", nil, nil)
	k.wantIn(cmd.LedgerBlock, "林舟")
	k.answers(cmd, "写好了，放在第三章。")
	cmd = k.send("标题用「海棠」", nil, nil)
	k.wantOut(cmd.LedgerBlock, "林舟", "7431")
	k.starts(cmd)
	k.compacts(cmd, 3)
	k.answers(cmd, "改成海棠了。")

	cmd = k.send("再检查一遍", nil, nil)
	if cmd.ResumeRef == "" {
		t.Fatal("it does not go on where it was")
	}
	k.wantIn(cmd.LedgerBlock, "林舟", `"最初的要求":"给值班手册写一章，端口写 7431"`, "标题用「海棠」")
	k.wantOut(cmd.LedgerBlock, "再检查一遍", "放在第三章")
	k.answers(cmd, "没有问题。")
	if cmd = k.send("发给我看", nil, nil); cmd.LedgerBlock != "" {
		t.Fatalf("told twice: %s", cmd.LedgerBlock)
	}

	// It happens again while that is at work, and that turn is stopped.
	k.starts(cmd)
	k.compacts(cmd, 5)
	k.call("POST", "/api/v1/threads/"+string(k.tid)+"/interrupt", map[string]string{})
	k.event(cmd, protocol.EventSessionError, map[string]any{"error_class": "crash", "message": "killed"})
	cmd = k.send("接着来", nil, nil)
	k.wantIn(cmd.LedgerBlock, "端口写 7431", "标题用「海棠」", "再检查一遍")
	k.answers(cmd, "好了。")
	if cmd = k.send("谢谢", nil, nil); cmd.LedgerBlock != "" {
		t.Fatalf("told twice: %s", cmd.LedgerBlock)
	}
	k.answers(cmd, "不客气。")
	k.summedUp(cmd, 2)
}

// What he took back, and what others said, is nothing he wants. However much he
// said, it stays within what a program takes in.
func TestWhatIsHeardAgainIsHisAndNotEndless(t *testing.T) {
	k := newTalk(t)
	cmd := k.send("先列一份提纲", nil, nil)
	k.answers(cmd, "列好了。")
	cmd = k.send("提纲里加上薪酬", nil, nil)
	k.answers(cmd, "加上了。")
	k.recall("提纲里加上薪酬")
	for i := range 60 {
		cmd = k.send(fmt.Sprintf("第%d条：%s", i, strings.Repeat("长", 400)), nil, nil)
		k.answers(cmd, "好。")
	}
	cmd = k.send("继续", nil, nil)
	k.starts(cmd)
	k.compacts(cmd, 1)
	k.answers(cmd, "好。")
	cmd = k.send("再继续", nil, nil)
	k.wantIn(cmd.LedgerBlock, "先列一份提纲", "第59条", "没列出")
	k.wantOut(cmd.LedgerBlock, "薪酬")
	if n := len([]rune(cmd.LedgerBlock)); n > hookLimit {
		t.Fatalf("%d characters", n)
	}
}

// The steps of a goal go by its record, which is told again as well.
func TestAGoalIsToldAgainAfterSummingUp(t *testing.T) {
	k := newTalk(t)
	k.answers(k.send("值班手册", nil, nil), "好。")
	sess, err := k.h.store.GetLatestSessionByThread(t.Context(), k.tid)
	if err != nil {
		t.Fatal(err)
	}
	ledger := domain.WorkingStateLedger{MissionID: "mis_1", Objective: "值班手册写完", NextAction: "端口用 7431"}
	tell := func() string {
		block, stamp := k.h.turnDelta(t.Context(), sess, true, ownerContext{}, ledger, "")
		if stamp != "" {
			if err := k.h.store.SetSystemState(t.Context(), contextKey(sess), stamp); err != nil {
				t.Fatal(err)
			}
		}
		return block
	}
	k.wantIn(tell(), "端口用 7431")
	k.wantOut(tell(), "端口用 7431")
	if _, err := k.h.store.AppendMessage(t.Context(), domain.Message{ThreadID: sess.ThreadID, SessionID: sess.ID, SenderType: "system", SenderID: store.CompactedSender, Content: sumUp}); err != nil {
		t.Fatal(err)
	}
	k.wantIn(tell(), "端口用 7431")
	k.wantOut(tell(), "端口用 7431")
}
