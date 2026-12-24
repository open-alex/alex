package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/testprog"
)

// Claude had answered before its account ran out. The page and Feishu keep the
// answer, whether or not somebody else takes over.
func TestAnswerStaysWhenTheAccountRunsOutAfterwards(t *testing.T) {
	const answer = "手册改好了：第一章重写，第二章补了表。"
	for _, other := range []bool{false, true} {
		t.Run(map[bool]string{false: "nobody else", true: "somebody else"}[other], func(t *testing.T) {
			h, mac, mock := feishuDesk(t)
			list := []map[string]string{{"harness": "cc"}}
			if other {
				list = append(list, map[string]string{"harness": "fake"})
			}
			if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": list, "is_default": true}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			res := tellFeishu(t, h, "om_a", "整理值班手册")
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventAssistantDelta, ending(cmd, map[string]any{"text": answer}))
			mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": answer}))
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
			if other {
				next := mac.dispatched(2)
				if !strings.Contains(next.LedgerBlock, answer) {
					t.Errorf("whoever takes over is not told the answer:\n%s", next.LedgerBlock)
				}
				mac.event(next.SessionID, protocol.EventAssistantMessage, ending(next, map[string]any{"text": "都做完了"}))
				mac.event(next.SessionID, protocol.EventSessionCompleted, ending(next, map[string]any{}))
			}
			page := func() string { return openThread(t, h, res.ThreadID).said() }
			waitForCondition(t, 10*time.Second, func() bool {
				return strings.Count(page(), answer) == 1 && (!other || strings.Contains(page(), "都做完了"))
			}, "the page keeps the answer once")
			waitForCondition(t, 10*time.Second, func() bool {
				got := mock.under("om_a")
				return strings.Contains(got, answer) && (!other || strings.Contains(got, "都做完了"))
			}, "Feishu shows all that was answered")
		})
	}
}

// Whatever becomes of whoever takes over, the message in Feishu keeps what the
// first one had answered, above what comes later and only once.
func TestFeishuKeepsTheAnswerFromBeforeATakeover(t *testing.T) {
	const first, second = "手册改好了：第一章重写，第二章补了表。", "测试也过了"
	for _, shows := range []bool{true, false} {
		for _, tc := range []struct {
			name, last, mark string
			restart          bool
			said             bool // the second one had answered as well by then
			end              func(mac *stopDevice, cmd protocol.DispatchCommandParams)
		}{
			{"answers", second, "DONE", false, false, func(mac *stopDevice, cmd protocol.DispatchCommandParams) { mac.answers(cmd, second) }},
			{"answers after a restart of the Hub", second, "DONE", true, false, func(mac *stopDevice, cmd protocol.DispatchCommandParams) { mac.answers(cmd, second) }},
			{"is done after a restart of the Hub", second, "DONE", true, true, func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
				mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
			}},
			{"fails after a restart of the Hub", "没做完", "ERROR", true, true, func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
			}},
			{"fails", "没做完", "ERROR", false, false, func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
			}},
			{"breaks off in the middle", "先跑一遍", "ERROR", false, false, func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
				mac.event(cmd.SessionID, protocol.EventAssistantDelta, ending(cmd, map[string]any{"text": "先跑一遍"}))
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
			}},
		} {
			t.Run(tc.name+map[bool]string{true: ", process shown"}[shows], func(t *testing.T) {
				h, mac, mock := feishuDesk(t)
				showProcess(t, h, shows)
				if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}, {"harness": "fake"}}, "is_default": true}, nil); w.Code != 200 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				tellFeishu(t, h, "om_a", "整理值班手册")
				cmd := mac.dispatched(1)
				waitForCondition(t, 3*time.Second, func() bool { return keepsMark(t, h, "om_a") && (!shows || keepsCard(t, h, "om_a")) }, "the work to show")
				mac.event(cmd.SessionID, protocol.EventAssistantDelta, ending(cmd, map[string]any{"text": first}))
				mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": first}))
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
				next := mac.dispatched(2)
				if tc.said {
					mac.event(next.SessionID, protocol.EventAssistantMessage, ending(next, map[string]any{"text": second}))
				}
				if tc.restart {
					h = rebootHub(t, h, mac, next.SessionID)
					h.StartOutboxWorker(t.Context())
					t.Cleanup(h.StopOutboxWorker)
				}
				if shows && !tc.said {
					mac.event(next.SessionID, protocol.EventAssistantDelta, ending(next, map[string]any{"text": "我接着做，"}))
					waitForCondition(t, 5*time.Second, func() bool {
						got := mock.shows("card_ck_1")
						return strings.Contains(got, first) && strings.Contains(got, "我接着做") && !strings.Contains(got, first+"我接着做")
					}, "the card to show both while the second one is at work")
				}
				tc.end(mac, next)
				waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_a") == tc.mark }, "the end of the turn")
				got := mock.under("om_a")
				if a, b := strings.Index(got, first), strings.LastIndex(got, tc.last); a < 0 || b < a || strings.Count("\n"+got+"\n", "\n"+first+"\n") != 1 || tc.said && strings.Count("\n"+got+"\n", "\n"+second+"\n") != 1 {
					t.Errorf("under the message: %s", got)
				}
			})
		}
	}
}

// Codex has written its answer and a helper is still at work. The answer is on
// the page and in Feishu from then on, whatever becomes of the helper, and what
// the helper does stays with that answer.
func TestTheAnswerIsThereBeforeTheHelpersAreDone(t *testing.T) {
	const half, last = "手册改好了：第一章重写。", "第二章补了表。"
	const answer = half + "\n\n" + last
	for _, shows := range []bool{true, false} {
		for _, tc := range []struct {
			name, told, mark string
			restart          bool // of the Hub, while the helper is at work
			end              func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams, tid domain.ThreadID)
		}{
			{"the helper is done", "", "DONE", false, func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams, _ domain.ThreadID) {
				mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
			}},
			{"the Hub restarts, and then the helper is done", "", "DONE", true, func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams, _ domain.ThreadID) {
				mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
			}},
			{"the helper fails", "助手没做完：额度用完了，约 ", "DONE", false, func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams, _ domain.ThreadID) {
				mac.event(cmd.SessionID, protocol.EventActivityNote, ending(cmd, map[string]any{"kind": protocol.ActivityHelperFailed, "error_class": domain.ErrQuotaExhaust, "text": "You have hit your usage limit.", "resets_at": time.Now().Add(2 * time.Hour).Unix()}))
				mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
			}},
			{"the helper fails, and only the report says why", "助手没做完：执行器报了错。\n\nstream closed", "DONE", false, func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams, _ domain.ThreadID) {
				mac.event(cmd.SessionID, protocol.EventActivityNote, ending(cmd, map[string]any{"kind": protocol.ActivityHelperFailed, "error_class": domain.ErrProtocol, "text": "stream closed"}))
				mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
			}},
			{"the device restarts", "已经中断", "ERROR", false, func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams, _ domain.ThreadID) {
				mac.drop()
				mac.connect()
				mac.heartbeat()
			}},
			{"the owner stops it", "system: 已停止。", "", false, func(t *testing.T, h *Hub, mac *stopDevice, cmd protocol.DispatchCommandParams, tid domain.ThreadID) {
				mustStop(t, h, tid, "")
				mac.stopped(1)
				mac.killed(cmd)
			}},
		} {
			t.Run(tc.name+map[bool]string{true: ", process shown"}[shows], func(t *testing.T) {
				h, mac, mock := feishuDesk(t)
				showProcess(t, h, shows)
				res := tellFeishu(t, h, "om_a", "整理值班手册")
				cmd := mac.dispatched(1)
				waitForCondition(t, 3*time.Second, func() bool { return keepsMark(t, h, "om_a") && (!shows || keepsCard(t, h, "om_a")) }, "the work to show")
				step := func(id, target string) {
					mac.event(cmd.SessionID, protocol.EventToolStarted, ending(cmd, map[string]any{"id": id, "kind": "command", "tool": "command_execution", "target": target}))
					mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": id, "kind": "command", "tool": "command_execution", "target": target, "status": "ok"}))
				}
				step("trn_main", "cat handbook.md")
				mac.event(cmd.SessionID, protocol.EventAssistantDelta, ending(cmd, map[string]any{"text": half}))
				if shows {
					waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_1"), half) }, "the card to show what it is writing")
				}
				mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": answer}))
				if shows { // before a card is looked after by the clock
					waitForCondition(t, 2*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_1"), last) }, "the card to show the answer")
				}
				step("trn_helper", "cat appendix.md")
				if v := openThread(t, h, res.ThreadID); strings.Count(v.said(), answer) != 1 || v.Session.Status != domain.SessionRunning {
					t.Fatalf("while the helper is at work the page is at %s and says\n%s", v.Session.Status, v.said())
				}
				if mark := mock.mark("om_a"); mark != "OnIt" {
					t.Errorf("the message is marked %s while the helper is at work", mark)
				}
				if tc.restart {
					h = rebootHub(t, h, mac, cmd.SessionID)
					h.StartOutboxWorker(t.Context())
					t.Cleanup(h.StopOutboxWorker)
					if shows {
						shown := mock.shows("card_ck_1")
						mac.event(cmd.SessionID, protocol.EventActivityNote, ending(cmd, map[string]any{"kind": "thinking", "text": "核对附录"}))
						waitForCondition(t, 5*time.Second, func() bool { return mock.shows("card_ck_1") != shown }, "the card to go on")
						if got := mock.shows("card_ck_1"); !strings.Contains(got, last) {
							t.Errorf("while the helper is at work the card says %s", got)
						}
					}
				}
				tc.end(t, h, mac, cmd, res.ThreadID)
				waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 && mock.mark("om_a") == tc.mark }, "the end of the turn")
				v, got := openThread(t, h, res.ThreadID), mock.under("om_a")
				if strings.Count(v.said(), answer) != 1 || !strings.Contains(v.said(), tc.told) {
					t.Errorf("the page says\n%s", v.said())
				}
				if strings.Count("\n"+got+"\n", "\n"+last+"\n") != 1 || strings.HasPrefix(tc.name, "the helper fails") && !strings.Contains(got, strings.Split(tc.told, "\n")[0]) {
					t.Errorf("under the message: %s", got)
				}
				// The next turn must not take over what this one had done.
				tellFeishu(t, h, "om_b", "附录也看一下")
				mac.answers(mac.dispatched(2), "附录没有问题")
				reply := func(text string) (id domain.MessageID) {
					for _, m := range openThread(t, h, res.ThreadID).Messages {
						if m.Content == text {
							id = m.ID
						}
					}
					return id
				}
				runs, err := h.store.ListToolRunsBySession(t.Context(), cmd.SessionID, 0)
				if err != nil || len(runs) != 2 {
					t.Fatal(runs, err)
				}
				for _, run := range runs {
					if run.MessageID == reply("附录没有问题") || run.MessageID != reply(answer) && tc.mark == "DONE" {
						t.Errorf("%s is shown with %q, the answer is %q", run.ID, run.MessageID, reply(answer))
					}
				}
			})
		}
	}
}

// Why a helper failed is told below the answer. The program's own words for it are
// not what the turn is at, neither on the card nor on the page.
func TestAHelpersFailureIsNotWhatTheTurnIsAt(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	showProcess(t, h, true)
	tellFeishu(t, h, "om_a", "整理值班手册")
	cmd := mac.dispatched(1)
	waitForCondition(t, 3*time.Second, func() bool { return keepsCard(t, h, "om_a") }, "the work to show")
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "手册改好了"}))
	page, leave := h.bus.Subscribe()
	defer leave()
	mac.event(cmd.SessionID, protocol.EventActivityNote, ending(cmd, map[string]any{"kind": protocol.ActivityHelperFailed, "error_class": domain.ErrQuotaExhaust, "text": "You have hit your usage limit."}))
	for heard := false; !heard; {
		select {
		case ev := <-page:
			p, _ := ev.Payload.(map[string]any)
			if heard = ev.Type == "session.activity"; heard && p["text"] != "" {
				t.Errorf("the page hears %v", p)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("the page does not hear of it")
		}
	}
	waitForCondition(t, 3*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_1"), "助手没做完：额度用完了") }, "the card to say that a helper failed")
	if got := mock.shows("card_ck_1"); strings.Contains(got, "You have hit") {
		t.Errorf("the card says\n%s", got)
	}
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
}

// The same with the real device program and adapter. Restarting it while a helper
// was at work used to take the answer along.
func TestTheAnswerOutlivesTheDeviceProgram(t *testing.T) {
	const answer = "听到过：整理值班手册"
	for _, restarts := range []bool{true, false} {
		t.Run(map[bool]string{true: "it restarts", false: "the helper fails"}[restarts], func(t *testing.T) {
			s := newResumeSite(t, "网页", domain.HarnessCodex)
			s.mood("helper")
			first := s.say("", "整理值班手册")
			waitForCondition(t, 10*time.Second, func() bool {
				return strings.Contains(openThread(t, s.hub.Load(), first.ThreadID).said(), answer)
			}, "the answer, with a helper at work")
			if v := openThread(t, s.hub.Load(), first.ThreadID); v.Session.Status != domain.SessionRunning {
				t.Fatalf("the turn is %s", v.Session.Status)
			}
			want, told := domain.SessionCompleted, "system: 助手没做完：额度用完了。"
			if restarts {
				want, told = domain.SessionOutcomeUnknown, "已经中断"
				s.leave()
				s.arrive()
			} else if err := os.WriteFile(filepath.Join(s.dir, "limit"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if said := s.ends(first.ThreadID, want).said(); strings.Count(said, answer) != 1 || !strings.Contains(said, told) {
				t.Errorf("the page says\n%s", said)
			}
		})
	}
}

// The real device program and adapter tell the Hub which words are the last answer
// of a step. Its decision moves the goal on, one that it only quotes does not.
func TestAStepEndsWithItsOwnDecision(t *testing.T) {
	const words, passed = "测试在后台跑，跑完告诉你结果。", `{"action":"passed","summary":"已核对","evidence":"go test PASS"}`
	for name, tc := range map[string]struct {
		answers []string
		status  domain.TaskStatus
		state   string // of the whole
	}{
		"it had spoken before":  {[]string{words, passed}, domain.TaskDone, "ready"},
		"it quotes another one": {[]string{words, "没有通过。上一次的记录里写的是：\n\n" + passed}, domain.TaskBlocked, "blocked"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newResumeSite(t, "网页", domain.HarnessCC)
			for i, answers := range [][]string{{`{"action":"work","task":"核对输出","check":"预期值相同"}`}, tc.answers, {`{"action":"ready","summary":"都核对过了"}`}} {
				lines := `{"type":"system","subtype":"init","session_id":"native"}` + "\n"
				for _, text := range answers {
					line, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": text})
					lines += string(line) + "\n"
				}
				if err := os.WriteFile(filepath.Join(s.dir, "says-"+string(rune('1'+i))), []byte(lines), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := testprog.WriteFile(filepath.Join(s.dir, "claude"), []byte("#!/bin/sh\ncd '"+s.dir+"' && echo >>begun && cat \"says-$(wc -l <begun | tr -d ' ')\"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			h := s.hub.Load()
			ag, _, err := h.EnsureDefaults(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			m, _, err := h.store.CreateMission(t.Context(), domain.Mission{Title: "值班手册", AgentID: ag.ID}, "测试全部通过", nil, []string{"测试全部通过"}, "owner")
			if err != nil {
				t.Fatal(err)
			}
			if w := webCall(t, h, "POST", "/api/v1/missions/"+string(m.ID)+"/advance", map[string]any{"revision": 1, "node": "mac", "cwd": s.dir, "steps": 1, "harness": "cc", "request_id": "x"}, nil); w.Code != 202 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			var state string
			waitForCondition(t, 15*time.Second, func() bool {
				items, err := h.store.ListMissionMailbox(t.Context(), m.ID)
				if err != nil {
					t.Fatal(err)
				}
				state = items[len(items)-1].Advance.State
				return state == tc.state
			}, "the goal to come to rest")
			tasks, err := h.store.ListTasksByMission(t.Context(), m.ID)
			if err != nil || len(tasks) != 1 || tasks[0].Status != tc.status {
				t.Fatalf("%+v %v", tasks, err)
			}
		})
	}
}

// A wait that came true woke a conversation of Feishu, where no message is
// waiting. Claude answered, and then its account ran out. The owner hears both,
// each of them once.
func TestAWokenConversationHearsTheAnswerAndTheEnd(t *testing.T) {
	const answer = "手册改好了，测试在后台跑。"
	for _, tc := range []struct {
		name  string
		words []string
	}{
		{"an answer, then the limit", []string{answer, "没做完：模型限流"}},
		{"the limit at once", []string{"没做完：模型限流"}},
		{"an answer", []string{answer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, mac, _ := feishuDesk(t)
			ctx := t.Context()
			res := tellFeishu(t, h, "om_a", "整理值班手册")
			mac.answers(mac.dispatched(1), "好")
			ag, _, err := h.EnsureDefaults(ctx)
			if err != nil {
				t.Fatal(err)
			}
			m, _, err := h.store.CreateMission(ctx, domain.Mission{Title: "值班手册", AgentID: ag.ID}, "测试全部通过", nil, nil, "owner")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.store.Writer().ExecContext(ctx, "UPDATE threads SET mission_id=? WHERE id=?", m.ID, res.ThreadID); err != nil {
				t.Fatal(err)
			}
			if _, _, err := h.store.EnqueueMissionMailbox(ctx, m.ID, store.MissionMailboxItem{Instruction: "接着做", AuthorID: "condition", ThreadID: res.ThreadID, NodeName: "mac", Harness: "cc"}); err != nil {
				t.Fatal(err)
			}
			if _, sent, err := h.DispatchNextMissionItem(ctx, m.ID); err != nil || sent == nil {
				t.Fatal(sent, err)
			}
			cmd := mac.dispatched(2)
			if tc.words[0] == answer {
				mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": answer}))
				h.attachPendingFeishuReply(ctx, res.ThreadID, cmd.SessionID, cmd.CommandID, answer) // the Hub went down before it had told the device
			}
			if last := tc.words[len(tc.words)-1]; last != answer {
				mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
				closeFeishuTurn(ctx, h, res.ThreadID, cmd.SessionID, cmd.CommandID, last, last)
			} else {
				mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
			}
			var got []string
			rows, err := h.store.Reader().QueryContext(ctx, "SELECT json_extract(payload_json,'$.text') FROM outbox WHERE idempotency_key LIKE 'feishu-wake-%' ORDER BY rowid")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var text string
				if err := rows.Scan(&text); err != nil {
					t.Fatal(err)
				}
				got = append(got, text)
			}
			if err := rows.Err(); err != nil || len(got) != len(tc.words) {
				t.Fatalf("Feishu gets %q %v", got, err)
			}
			for i, want := range tc.words {
				if !strings.HasPrefix(got[i], want) {
					t.Errorf("message %d is %q, want %q", i+1, got[i], want)
				}
			}
		})
	}
}
