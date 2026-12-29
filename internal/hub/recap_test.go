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
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

// looksBack asks for the list as the model of a running turn and returns it as
// it reads there, with the matters in their order.
func looksBack(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, args map[string]any) (map[string]any, []map[string]any) {
	t.Helper()
	out, refused := calls(t, h, cmd, recapTool, args)
	if refused != "" {
		t.Fatal(refused)
	}
	var rows []map[string]any
	list, _ := out["matters"].([]any)
	for _, r := range list {
		rows = append(rows, r.(map[string]any))
	}
	return out, rows
}

func matter(t *testing.T, rows []map[string]any, title string) map[string]any {
	t.Helper()
	for _, r := range rows {
		if strings.Contains(r["title"].(string), title) {
			return r
		}
	}
	t.Fatalf("%q is not in %v", title, rows)
	return nil
}

// What was done today goes to a model, which gets everything it takes to tell
// it: what was asked for, how it ended, what was stopped and what waits for him.
// How things stand now is still answered by Alex itself.
func TestLookingBackIsAnsweredFromTheRecords(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac := ownerDesk(t)
			d := sorted(t, h)
			d.knows(map[string][2]string{"眼下在忙什么": {decide.Overall}, "这两天忙出了什么": {decide.Recap}, "昨晚忙出了什么": {decide.Recap}, "改成按到期日排": {decide.Say, "核对八月的账单"}})
			done := tell(t, h, "", "核对八月的账单")
			mac.answers(mac.dispatched(1), "核对完了，**差 12.5 元**，是退款没有入账。")
			tell(t, h, "", "改成按到期日排")
			mac.answers(mac.dispatched(2), "已经按到期日排好。")
			broken := tell(t, h, "", "把图片压缩一遍")
			cmd := mac.dispatched(3)
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrQuotaExhaust, "message": "limit reached"}))
			halted := tell(t, h, "", "数一下仓库里有多少测试")
			cmd = mac.dispatched(4)
			mustStop(t, h, halted.ThreadID, "正在停止")
			mac.killed(cmd)

			if now := tell(t, h, "", "眼下在忙什么"); now.RouteAction != "status_reply" || mac.count(protocol.MethodDispatchCommand) != 4 {
				t.Fatalf("%+v", now)
			}
			asked := tell(t, h, "", "这两天忙出了什么")
			if asked.RouteAction != "new_session" || asked.ThreadID == done.ThreadID || asked.StatusText != "" {
				t.Fatalf("%+v", asked)
			}
			cmd = mac.dispatched(5)
			if !strings.HasPrefix(cmd.UserPrompt, "这两天忙出了什么") || !strings.Contains(cmd.UserPrompt, recapTool) || !strings.Contains(cmd.UserPrompt, "用量在「可观测」页看") || !strings.Contains(cmd.UserPrompt, h.now().Local().Format("2006-01-02")) {
				t.Fatal(cmd.UserPrompt)
			}
			if shown := openThread(t, h, asked.ThreadID).said(); strings.Contains(shown, recapTool) {
				t.Fatal(shown)
			}
			out, rows := looksBack(t, h, cmd, map[string]any{"from": h.now().Local().AddDate(0, 0, -1).Format(time.DateOnly)})
			if len(rows) != 3 || out["total"] != 3.0 {
				t.Fatalf("%v", out)
			}
			bill := matter(t, rows, "核对八月的账单")
			if bill["he_said"] != nil || bill["he_said_last"] != "改成按到期日排" || bill["last_answer"] != "已经按到期日排好。" || bill["device"] != "mac" || bill["state"] != "回答完了" || bill["why"] != nil {
				t.Fatalf("%v", bill)
			}
			link := "/c/" + string(done.ThreadID)
			if name == "飞书" {
				link = webBase(h) + link // Feishu opens only whole addresses
			}
			if bill["link"] != link {
				t.Fatalf("%v, not %s", bill["link"], link)
			}
			if r := matter(t, rows, "把图片压缩一遍"); r["thread_id"] != string(broken.ThreadID) || r["state"] != "等你" || !strings.Contains(fmt.Sprint(r["why"]), "额度用完") {
				t.Fatalf("%v", r)
			}
			if r := matter(t, rows, "数一下仓库里有多少测试"); r["state"] != "他停掉的" || !strings.Contains(fmt.Sprint(r["why"]), "已停止") {
				t.Fatalf("%v", r)
			}
			if !strings.Contains(out["note"].(string), "编号") {
				t.Fatal(out["note"])
			}

			// "Tell me more about the second one."
			mac.answers(cmd, "两件：1. 账单核对完了。2. 图片停在额度上。")
			one, refused := calls(t, h, cmd, recapTool, map[string]any{"thread_id": done.ThreadID})
			if raw, _ := json.Marshal(one); refused != "" || !strings.Contains(string(raw), "退款没有入账") || !strings.Contains(string(raw), "已经按到期日排好") {
				t.Fatalf("%s %v", refused, one)
			}
			// The next one goes on there. Much later it begins anew, and an earlier look
			// back is nothing that was done.
			if again := tell(t, h, "", "昨晚忙出了什么"); again.ThreadID != asked.ThreadID {
				t.Fatalf("%+v", again)
			}
			mac.answers(mac.dispatched(6), "还是那两件。")
			if _, err := h.store.Writer().Exec(`UPDATE threads SET updated_at=? WHERE id=?`, h.now().Add(-2*time.Hour).UTC().Format(time.RFC3339Nano), asked.ThreadID); err != nil {
				t.Fatal(err)
			}
			if again := tell(t, h, "", "昨晚忙出了什么"); again.ThreadID == asked.ThreadID {
				t.Fatalf("%+v", again)
			}
			if _, rows = looksBack(t, h, mac.dispatched(7), map[string]any{"from": h.now().Local().Format(time.DateOnly)}); len(rows) != 3 {
				t.Fatalf("%v", rows)
			}
		})
	}
}

// saidAtTime puts a conversation into the past.
func saidAtTime(t *testing.T, h *Hub, title string, at time.Time, words ...string) domain.ThreadID {
	t.Helper()
	ctx := t.Context()
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	chat, err := h.store.UpsertChat(ctx, domain.Chat{Channel: "web", ExternalChatID: "main", AgentID: ag.ID, PersonaID: per.ID})
	if err != nil {
		t.Fatal(err)
	}
	th, err := h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID, Title: title, Status: "failed", CreatedAt: at, UpdatedAt: at}, store.ByOwner)
	if err != nil {
		t.Fatal(err)
	}
	for i, w := range words {
		m := domain.Message{ChatID: chat.ID, ThreadID: th.ID, SenderType: "user", SenderID: "web", Direction: "inbound", Content: w, CreatedAt: at.Add(time.Duration(i) * time.Second)}
		if i%2 == 1 {
			m.SenderType, m.SenderID, m.Direction = "assistant", "fake", "outbound"
		}
		if _, err = h.store.AppendMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	return th.ID
}

// The period counts what was said in it, not when a conversation was last used,
// and what does not fit is counted.
func TestLookingBackKeepsToThePeriod(t *testing.T) {
	h, mac := ownerDesk(t)
	now := time.Now().Local()
	day := func(back, hour int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()-back, hour, 0, 0, 0, time.Local)
	}
	for i := range 34 {
		saidAtTime(t, h, fmt.Sprintf("杂活 %02d", i), day(3, 9).Add(time.Duration(i)*time.Minute), fmt.Sprintf("杂活 %02d", i), strings.Repeat("写了很长的一段过程。", 300)+"最后改好了。")
	}
	long := saidAtTime(t, h, "跨天的活", day(3, 20), "先搭好架子", "架子搭好了")
	ctx := t.Context()
	th, _ := h.store.GetThread(ctx, long)
	for i, m := range []domain.Message{{SenderType: "user", SenderID: "web", Content: "再补上测试"}, {SenderType: "assistant", SenderID: "fake", Content: "测试补好了"}} {
		m.ChatID, m.ThreadID, m.CreatedAt = th.ChatID, long, day(1, 10).Add(time.Duration(i)*time.Second)
		if _, err := h.store.AppendMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	chat(t, h, "随便问问", nil)
	cmd := mac.dispatched(1)
	date := func(back int) string { return day(back, 0).Format(time.DateOnly) }

	_, rows := looksBack(t, h, cmd, map[string]any{"from": date(1), "to": date(1)})
	if len(rows) != 1 || rows[0]["he_said"] != "再补上测试" || rows[0]["last_answer"] != "测试补好了" {
		t.Fatalf("%v", rows)
	}
	if _, rows = looksBack(t, h, cmd, map[string]any{"from": date(2), "to": date(2)}); len(rows) != 0 {
		t.Fatalf("%v", rows)
	}
	out, rows := looksBack(t, h, cmd, map[string]any{"from": date(3), "to": date(3)})
	raw, _ := json.Marshal(out)
	if len(rows) != 30 || out["total"] != 35.0 || !strings.Contains(fmt.Sprint(out["left_out"]), "还有 5 件") || domain.EstimateTokens(string(raw)) > 10000 {
		t.Fatalf("%d rows of %v, %v, %d tokens", len(rows), out["total"], out["left_out"], domain.EstimateTokens(string(raw)))
	}
	if r := matter(t, rows, "跨天的活"); r["he_said"] != "先搭好架子" || r["last_answer"] != "架子搭好了" {
		t.Fatalf("%v", r)
	}
	if !strings.HasSuffix(rows[5]["last_answer"].(string), "最后改好了。") {
		t.Fatalf("%v", rows[5])
	}
	if _, rows = looksBack(t, h, cmd, map[string]any{"from": date(3), "to": date(3), "page": 2}); len(rows) != 5 {
		t.Fatalf("%v", rows)
	}
	if _, refused := calls(t, h, cmd, recapTool, map[string]any{"from": "前天"}); !strings.Contains(refused, "2026-12-24") {
		t.Fatal(refused)
	}
	// What the page moved elsewhere was not said there.
	if n := threadCount(t, h); n != 36 {
		t.Fatal(n)
	}
}

// What was taken back has no part in what was done, nor has its answer, and neither
// has the question itself. What was done after a look back has one.
func TestLookingBackCountsWhatStillStands(t *testing.T) {
	const ask = "今天忙出了什么"
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	d.knows(map[string][2]string{"给物业写封信": {decide.Say, "核对八月的账单"}, ask: {decide.Recap}, "把第二件接着做完": {decide.Say, ask}})
	say := sayOnWeb(viaLocal)
	past := func(sql string, tid domain.ThreadID, back time.Duration) {
		t.Helper()
		if _, err := h.store.Writer().Exec(sql, h.now().Add(-back).UTC().Format(time.RFC3339Nano), tid); err != nil {
			t.Fatal(err)
		}
	}
	long := say(t, h, "", "通宵把测试都修好")
	mac.dispatched(1)
	past(`UPDATE messages SET created_at=? WHERE thread_id=?`, long.ThreadID, 26*time.Hour)
	bill := say(t, h, "", "核对八月的账单")
	mac.answers(mac.dispatched(2), "账单核对完了，差 12.5 元。")
	say(t, h, "", "给物业写封信")
	mac.answers(mac.dispatched(3), "给物业的信写好了。")
	code, letter, body := move(t, h, routeOf(t, h, bill.ThreadID, "给物业写封信"), "")
	if code != 200 {
		t.Fatal(code, body)
	}
	mac.answers(mac.dispatched(4), "信写好了。")

	asked := say(t, h, "", ask)
	today := map[string]any{"from": h.now().Local().Format(time.DateOnly)}
	out, rows := looksBack(t, h, mac.dispatched(5), today)
	if r := matter(t, rows, "核对八月的账单"); len(rows) != 2 || r["last_answer"] != "账单核对完了，差 12.5 元。" || r["he_said_last"] != nil || r["sentences"] != nil {
		t.Fatalf("%v", rows)
	}
	matter(t, rows, "给物业写封信")
	if running, _ := json.Marshal(out["also_still_running"]); !strings.Contains(string(running), "通宵把测试都修好") || strings.Contains(string(running), ask) {
		t.Fatalf("%s", running)
	}
	one, _ := calls(t, h, mac.dispatched(5), recapTool, map[string]any{"thread_id": bill.ThreadID})
	if raw, _ := json.Marshal(one); strings.Contains(string(raw), "给物业的信写好了") || !strings.Contains(string(raw), "这句后来挪到别的对话去了") {
		t.Fatalf("%s", raw)
	}
	mac.answers(mac.dispatched(5), "两件。")

	// The next day it goes on right there.
	past(`UPDATE messages SET created_at=? WHERE thread_id=?`, asked.ThreadID, 26*time.Hour)
	if res := say(t, h, "", "把第二件接着做完"); res.ThreadID != asked.ThreadID {
		t.Fatalf("%+v", res)
	}
	mac.answers(mac.dispatched(6), "第二件做完了，已经提交。")
	past(`UPDATE threads SET updated_at=? WHERE id=?`, asked.ThreadID, 2*time.Hour)
	say(t, h, "", ask)
	_, rows = looksBack(t, h, mac.dispatched(7), today)
	if r := matter(t, rows, ask); len(rows) != 3 || r["he_said"] != "把第二件接着做完" || r["last_answer"] != "第二件做完了，已经提交。" {
		t.Fatalf("%v", rows)
	}
	mac.answers(mac.dispatched(7), "三件。")

	// Asked in the middle of a conversation, that one is not on the list.
	chat(t, h, "今天还做了别的吗", map[string]string{"thread_id": string(letter.ThreadID)})
	out, rows = looksBack(t, h, mac.dispatched(8), today)
	if len(rows) != 2 || out["this_conversation"] == nil {
		t.Fatalf("%v", out)
	}
	for _, r := range rows {
		if r["thread_id"] == string(letter.ThreadID) {
			t.Fatalf("%v", r)
		}
	}
}

func TestLookingBackLeavesOutWhatWasRecalled(t *testing.T) {
	h, mac, _ := feishuDesk(t)
	tellFeishu(t, h, "om_a", "查一下体检报告里的指标")
	mac.answers(mac.dispatched(1), "三项偏高。")
	if _, err := h.HandleFeishuRecall(t.Context(), "om_a"); err != nil {
		t.Fatal(err)
	}
	chat(t, h, "随便问问", nil)
	if out, rows := looksBack(t, h, mac.dispatched(2), map[string]any{"from": h.now().Local().Format(time.DateOnly)}); len(rows) != 0 {
		t.Fatalf("%v", out)
	}
}

// A sentence that a running turn took in goes alone when it is taken back. What the
// turn came to is still the answer to the one it began with, for the list, for the
// course of the conversation and for an executor that takes it over.
func TestASentenceTakenBackMidTurnLeavesTheAnswer(t *testing.T) {
	today := map[string]any{"from": time.Now().Local().Format(time.DateOnly)}
	onCodex := func(mac *stopDevice) {
		mac.drop()
		mac.runs = append(mac.runs, domain.HarnessCodex)
		mac.connect()
	}
	still := func(t *testing.T, h *Hub, mac *stopDevice, turn int, tid domain.ThreadID, title, answer, stray string) {
		t.Helper()
		cmd := mac.dispatched(turn)
		_, rows := looksBack(t, h, cmd, today)
		if r := matter(t, rows, title); r["last_answer"] != answer || r["he_said_last"] != nil {
			t.Errorf("%v", r)
		}
		one, _ := calls(t, h, cmd, recapTool, map[string]any{"thread_id": tid})
		if raw, _ := json.Marshal(one["said"]); !strings.Contains(string(raw), answer) {
			t.Errorf("%s", raw)
		}
		mac.answers(cmd, "一件。")
		chat(t, h, "再核一遍", map[string]string{"thread_id": string(tid), "harness": "cc"})
		if note := mac.dispatched(turn + 1).LedgerBlock; !strings.Contains(note, answer) || !strings.Contains(note, "/w/sums.csv") || strings.Contains(note, stray) {
			t.Errorf("%s", note)
		}
	}
	edits := func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
		mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": "e1", "kind": "file", "tool": "Edit", "target": "/w/sums.csv", "status": "ok"}))
	}
	t.Run("moved", func(t *testing.T) {
		h, mac := ownerDesk(t)
		onCodex(mac)
		sorted(t, h).knows(map[string][2]string{"给物业写封信": {decide.Say, "核对八月的账单"}, "今天做了什么": {decide.Recap}})
		bill := chat(t, h, "核对八月的账单", map[string]string{"harness": "codex"})
		cmd := mac.dispatched(1)
		mac.works(cmd, "cli-bill")
		if res := atHome(t, h, "给物业写封信", nil); !res.Steered || res.ThreadID != bill.ThreadID {
			t.Fatalf("%+v", res)
		}
		if code, _, body := move(t, h, routeOf(t, h, bill.ThreadID, "给物业写封信"), ""); code != 200 {
			t.Fatal(code, body)
		}
		edits(mac, cmd)
		mac.answers(cmd, "账单核对完了，差 12.5 元。")
		mac.answers(mac.dispatched(2), "信写好了。")
		atHome(t, h, "今天做了什么", nil)
		still(t, h, mac, 3, bill.ThreadID, "核对八月的账单", "账单核对完了，差 12.5 元。", "给物业写封信")
	})
	t.Run("waited for a turn of its own", func(t *testing.T) {
		h, mac := ownerDesk(t)
		sorted(t, h).knows(map[string][2]string{"给物业写封信": {decide.Say, "核对八月的账单"}, "今天做了什么": {decide.Recap}})
		bill := chat(t, h, "核对八月的账单", map[string]string{"harness": "cc"})
		cmd := mac.dispatched(1)
		mac.works(cmd, "cli-bill")
		if res := atHome(t, h, "给物业写封信", nil); !res.Held {
			t.Fatalf("%+v", res)
		}
		mac.answers(cmd, "账单核对完了，差 12.5 元。")
		mac.answers(mac.dispatched(2), "给物业的信写好了。")
		if code, _, body := move(t, h, routeOf(t, h, bill.ThreadID, "给物业写封信"), ""); code != 200 {
			t.Fatal(code, body)
		}
		mac.answers(mac.dispatched(3), "信写好了。")
		atHome(t, h, "今天做了什么", nil)
		_, rows := looksBack(t, h, mac.dispatched(4), today)
		if r := matter(t, rows, "核对八月的账单"); r["last_answer"] != "账单核对完了，差 12.5 元。" {
			t.Errorf("%v", r)
		}
	})
	t.Run("withdrawn", func(t *testing.T) {
		h, mac, _ := feishuDesk(t)
		onCodex(mac)
		if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "codex"}}, "is_default": true}, nil); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		sorted(t, h).knows(map[string][2]string{"顺便查下天气": {decide.Say, "查一下体检报告里的指标"}})
		report := tellFeishu(t, h, "om_a", "查一下体检报告里的指标")
		cmd := mac.dispatched(1)
		mac.works(cmd, "cli-a")
		if res := tellFeishu(t, h, "om_b", "顺便查下天气"); !res.Steered {
			t.Fatalf("%+v", res)
		}
		if _, err := h.HandleFeishuRecall(t.Context(), "om_b"); err != nil {
			t.Fatal(err)
		}
		edits(mac, cmd)
		mac.answers(cmd, "三项偏高。")
		chat(t, h, "随便问问", nil)
		still(t, h, mac, 2, report.ThreadID, "查一下体检报告里的指标", "三项偏高。", "顺便查下天气")
	})
}

func TestDevicesTellSinceWhenTheyAreUp(t *testing.T) {
	h, mac := ownerDesk(t)
	old := newStopDevice(t, h, "旧笔记本")
	started, booted := time.Now().Add(-3*time.Hour).Truncate(time.Second), time.Now().Add(-9*24*time.Hour).Truncate(time.Second)
	mac.send(protocol.WireMessage{ID: "again", Method: protocol.MethodNodeRegister}, protocol.NodeRegisterParams{
		ProtocolVersion: version.ProtocolVersion, NodeName: "mac", Version: "3.1.0", StartedAt: started, BootedAt: booted,
		Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCC, Status: "ready"}, {Harness: domain.HarnessCodex, Status: "needs_auth"}}})
	waitForCondition(t, 3*time.Second, func() bool {
		s, err := h.store.GetNodeSince(t.Context(), mac.id)
		return err == nil && s.Program.Equal(started)
	}, "the start of the program")
	chat(t, h, "数一下测试", map[string]string{"node": "mac", "harness": "cc"})
	mac.dispatched(1)
	chat(t, h, "各台现在怎么样", map[string]string{"node": "mac", "harness": "cc"})
	cmd := mac.dispatched(2)
	old.drop()

	list := func() map[string]map[string]any {
		out, refused := calls(t, h, cmd, "alex_device_list", nil)
		if refused != "" {
			t.Fatal(refused)
		}
		by := map[string]map[string]any{}
		for _, d := range out["devices"].([]any) {
			by[d.(map[string]any)["name"].(string)] = d.(map[string]any)
		}
		return by
	}
	is := func(row map[string]any, key, want string) {
		t.Helper()
		if got := fmt.Sprint(row[key]); !strings.Contains(got, want) {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}
	by := list()
	is(by["mac"], "online", "true")
	is(by["mac"], "you_are_here", "true")
	is(by["mac"], "program_started", started.Local().Format("2006-01-02 15:04"))
	is(by["mac"], "computer_started", "9 天前")
	is(by["mac"], "version", "3.1.0")
	is(by["mac"], "commit", "没有上报")
	is(by["mac"], "same_build_as_alex", "看不出来")
	is(by["mac"], "doing", "数一下测试") // not the question itself
	is(by["mac"], "doing_count", "1")
	is(by["mac"], "executors", "needs_auth")
	is(by["旧笔记本"], "online", "false")
	is(by["旧笔记本"], "last_seen", "前")
	is(by["旧笔记本"], "program_started", "太旧")

	mac.drop()
	is(list()["mac"], "program_started", "3 小时前") // also while it is away
	if err := h.store.DeleteNode(t.Context(), mac.id); err != nil {
		t.Fatal(err)
	}
	if s, err := h.store.GetNodeSince(t.Context(), mac.id); err != nil || !s.Program.IsZero() {
		t.Fatalf("%v %v", s, err)
	}
}
