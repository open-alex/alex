package hub

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// Replay a borderline progress decision, not a particular classifier's wording.
// The second opinion must distinguish a judgement from status and history.
func TestAssessmentRouteInOwnerDM(t *testing.T) {
	const opinion = "请给这款助理打个分，谈谈它的优缺点。"
	const progress = "现在手头的任务各自到哪一步了？"
	const feedback = "Alex 这个会话树，看不出来谁在执行，谁已经执行完了，也看不出来谁在等谁"
	for _, tc := range []struct {
		name, words, review string
		confidence          float64
		want                string
		busy                bool
	}{
		{"assessment", opinion, "assessment", .98, decide.Chat, false},
		{"previous selection and busy namesakes", "你怎么看这个工具的整体表现？", "assessment", .99, decide.Chat, true},
		{"overall", progress, decide.Overall, .98, decide.Overall, false},
		{"recap", "上周具体做了哪些事，按天回顾一下。", decide.Recap, .97, decide.Recap, false},
		{"uncertain", opinion, "assessment", .44, "ask", false},
		{"invalid", opinion, "assessment", 1.2, "ask", false},
		{"none", opinion, "none", .99, "ask", false},
		{"unavailable", opinion, "down", 0, "ask", false},
		{"clear progress", progress, "", 0, decide.Overall, false},
		{"interface", feedback, "", 0, decide.New, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, mac, mock, _ := ownerPhone(t)
			d := sorted(t, h)
			ctx := t.Context()
			n, tier := 0, domain.PermBypass
			var existing []domain.ThreadID
			if tc.busy {
				existing = previousProgressChoice(t, h, mac, d, tc.words)
				n, tier = 2, domain.PermDefault
				inSettings(t, h, string(tier))
			}
			mark := len(d.questions())
			d.mu.Lock()
			d.pick = func(options map[string]string, _ string) (string, float64) {
				if options["assessment"] != "" {
					return tc.review, tc.confidence
				}
				if tc.review == "" {
					return tc.want, .99
				}
				if tc.review == "down" {
					d.mu.Lock()
					d.down = true
					d.mu.Unlock()
				}
				return decide.Overall, .674406
			}
			d.mu.Unlock()

			const id = "om_question"
			res := tellFeishu(t, h, id, tc.words)
			questions := d.questions()[mark:]
			want := 2
			if tc.review == "" {
				want = 1
			}
			if len(questions) != want || questions[0][decide.Overall] == "" {
				t.Fatalf("got %d route questions, want %d; action=%s reply=%s", len(questions), want, res.RouteAction, res.StatusText)
			}
			if tc.busy {
				first := questions[0]
				if !strings.Contains(first["say_T1"], assessmentTask) || !strings.Contains(first["say_T2"], assessmentTask) || first["stop_T1"]+first["stop_T2"] == "" {
					t.Fatalf("missing namesakes or running context: %v", first)
				}
				d.mu.Lock()
				previous := d.state[mark]
				wards, _ := json.Marshal(d.wards)
				d.mu.Unlock()
				if !strings.Contains(previous, "几件事怎么样了？") || !strings.Contains(string(wards), unrelatedProject) {
					t.Fatalf("missing previous choice or separate project question: %s %s", previous, wards)
				}
			}
			if want == 2 {
				d.mu.Lock()
				state := d.state[mark+1]
				d.mu.Unlock()
				var input map[string]string
				if err := json.Unmarshal([]byte(state), &input); err != nil || len(input) != 1 || input["new_message"] != tc.words {
					t.Fatalf("expected only the new sentence for review, got %s", state)
				}
				q := questions[1]
				if len(q) != 4 || q["assessment"] == "" || q[decide.Overall] == "" || q[decide.Recap] == "" || q["none"] == "" {
					t.Fatalf("second route question: %v", q)
				}
			}
			route, err := h.store.RouteFor(ctx, id)
			if err != nil || route.Message != id || route.ThreadID != res.ThreadID || route.Picked != "" || (tc.want != "ask" && (route.Choice != tc.want || route.Waiting != "")) {
				t.Fatalf("wrong route for %s: %s/%s, action=%s: %v", id, route.Choice, route.ThreadID, res.RouteAction, err)
			}
			switch tc.want {
			case "ask":
				if res.RouteAction != "ask" || res.Asking == nil || res.Asking.ID != route.ID || res.Asking.Said != tc.words || route.Waiting == "" || res.ThreadID != "" || !strings.Contains(mock.under(id), route.ID) {
					t.Fatalf("expected clarification under %s: %+v", id, res)
				}
				for _, choice := range []string{decide.Chat, decide.Overall, decide.Recap} {
					if !slices.ContainsFunc(res.Asking.Options, func(o RouteOption) bool { return o.Choice == choice && o.Label != "" }) {
						t.Fatalf("owner cannot choose %s: %+v", choice, res.Asking.Options)
					}
				}
				if tc.name == "uncertain" {
					mac.noMore(0)
					tapRoute(t, h, "ou_owner", route.ID, decide.Chat)
					n++
					cmd := mac.dispatched(n)
					if cmd.By != protocol.ByOwner || cmd.PermissionMode != tier || !strings.HasPrefix(cmd.UserPrompt, tc.words) || strings.Contains(cmd.UserPrompt, recapTool) {
						t.Fatalf("wrong command after choosing chat: %+v", cmd)
					}
					mac.answers(cmd, "可以从准确性和速度两方面评价")
					waitForCondition(t, 5*time.Second, func() bool {
						r, err := h.store.RouteFor(ctx, id)
						return err == nil && r.Picked == decide.Chat && r.ThreadID == cmd.ThreadID && r.Waiting == "" && strings.Contains(mock.under(id), "准确性和速度")
					}, "the owner's choice and answer under the original question")
				}
			case decide.Overall:
				if res.RouteAction != "status_reply" || res.Asking != nil || !strings.Contains(mock.under(id), "没有在等你的") {
					t.Fatalf("expected progress under %s: %+v", id, res)
				}
			default:
				if res.RouteAction != "new_session" || res.Asking != nil || slices.Contains(existing, res.ThreadID) {
					t.Fatalf("expected a separate conversation: %+v", res)
				}
				n++
				cmd := mac.dispatched(n)
				if cmd.By != protocol.ByOwner || cmd.PermissionMode != tier || !strings.HasPrefix(cmd.UserPrompt, tc.words) || strings.Contains(cmd.UserPrompt, recapTool) != (tc.want == decide.Recap) {
					t.Fatalf("dispatched as %s in %s: %s", cmd.By, cmd.PermissionMode, cmd.UserPrompt)
				}
				if given(cmd.CWD) != "" || cmd.ObserveRepo != "" {
					t.Fatalf("review picked a directory: %q (observing %q)", cmd.CWD, cmd.ObserveRepo)
				}
				msg, err := h.store.GetMessageByExternalID(ctx, id)
				if err != nil || msg.ThreadID != res.ThreadID || cmd.ThreadID != msg.ThreadID || cmd.SessionID != res.SessionID {
					t.Fatalf("turn does not belong to %s: %v", id, err)
				}
				turn, _, err := h.store.TurnFor(ctx, msg.ID)
				if err != nil || turn.Item.ID != cmd.CommandID || turn.Item.SessionID != cmd.SessionID || shownFor(t, h, id).Turn != msg.ID {
					t.Fatalf("command or card does not belong to %s: %v", msg.ID, err)
				}
				mac.works(cmd, "answer")
				const answer = "这是本次提问的独立答复"
				mac.answers(cmd, answer)
				waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under(id), answer) }, "answer under the new question")
			}
			mac.noMore(n)
			if tc.want != decide.Overall && strings.Contains(mock.under(id), "没有在等你的") {
				t.Fatal("also returned progress for this question")
			}
			if mac.count(protocol.MethodInterruptTurn) != 0 || mac.count(protocol.MethodSteerTurn) != 0 {
				t.Fatal("interfered with existing work")
			}
		})
	}
}

// A wish for a count of what runs reads like a question about what runs. It is
// work to be done, and no progress card may come back for it.
func TestAWishForACountIsWorkInOwnerDM(t *testing.T) {
	const wish = "左边那两类对话旁边标个数吧，这样我一眼能看到几件在跑、几件等我点头"
	for look, want := range map[string]string{"change": decide.New, "look": decide.Overall, "": decide.Overall} {
		t.Run("answer "+look, func(t *testing.T) {
			t.Parallel()
			h, mac, mock, _ := ownerPhone(t)
			d := sorted(t, h)
			d.says(decide.Overall, "", .995)
			d.mu.Lock()
			d.look = look
			d.mu.Unlock()
			const id = "om_wish"
			res := tellFeishu(t, h, id, wish)
			route, err := h.store.RouteFor(t.Context(), id)
			if err != nil || route.Choice != want || route.Waiting != "" || res.Asking != nil {
				t.Fatalf("got %s (%s), want %s: %v", route.Choice, res.RouteAction, want, err)
			}
			if shown := strings.Contains(mock.under(id), "没有在等你的"); shown != (want == decide.Overall) {
				t.Fatalf("progress shown: %t", shown)
			}
			if want == decide.Overall {
				mac.noMore(0)
				return
			}
			if cmd := mac.dispatched(1); !strings.HasPrefix(cmd.UserPrompt, wish) || cmd.ThreadID != res.ThreadID {
				t.Fatalf("the wish was not handed on: %+v", cmd)
			}
		})
	}
}

// An order to deal with what is stuck says how it stands first. Answered with a
// progress card, nobody would begin.
func TestAnOrderToDealWithTheTasksIsWorkInOwnerDM(t *testing.T) {
	const order = "现在几个发布都有问题，你统筹协调一下"
	for act, want := range map[string]string{"act": decide.New, "look": decide.Overall} {
		t.Run("answer "+act, func(t *testing.T) {
			t.Parallel()
			h, mac, mock, _ := ownerPhone(t)
			d := sorted(t, h)
			d.says(decide.Overall, "", .975)
			d.mu.Lock()
			d.look, d.act = "look", act
			d.mu.Unlock()
			const id = "om_order"
			res := tellFeishu(t, h, id, order)
			route, err := h.store.RouteFor(t.Context(), id)
			if err != nil || route.Choice != want || route.Waiting != "" || res.Asking != nil {
				t.Fatalf("got %s (%s), want %s: %v", route.Choice, res.RouteAction, want, err)
			}
			if shown := strings.Contains(mock.under(id), "没有在等你的"); shown != (want == decide.Overall) {
				t.Fatalf("progress shown: %t", shown)
			}
			if want == decide.Overall {
				mac.noMore(0)
				return
			}
			if cmd := mac.dispatched(1); !strings.HasPrefix(cmd.UserPrompt, order) || cmd.ThreadID != res.ThreadID {
				t.Fatalf("the order was not handed on: %+v", cmd)
			}
		})
	}
}

const (
	assessmentTask   = "整理测试手册"
	unrelatedProject = "无关的对账服务"
)

// Leave two identically named tasks, one still running, and explicitly choose
// progress on a previous question. Also simulate a mistaken project prediction
// alongside the first route decision.
func previousProgressChoice(t *testing.T, h *Hub, mac *stopDevice, d *decider, words string) []domain.ThreadID {
	t.Helper()
	d.says(decide.New, "", .99)
	a := tellFeishu(t, h, "om_first", assessmentTask)
	mac.rest(1)
	b := tellFeishu(t, h, "om_second", assessmentTask)
	mac.works(mac.dispatched(2), "active")
	if a.ThreadID == b.ThreadID {
		t.Fatal("expected separate tasks with the same name")
	}
	d.says(decide.Overall, "", .4)
	q := tellFeishu(t, h, "om_previous", "几件事怎么样了？").Asking
	if q == nil {
		t.Fatal("missing previous choice")
	}
	tapRoute(t, h, "ou_owner", q.ID, labelled(t, q, "看全部进度"))
	var prior domain.ThreadID
	waitForCondition(t, 5*time.Second, func() bool {
		r, err := h.store.RouteFor(t.Context(), "om_previous")
		prior = r.ThreadID
		return err == nil && prior != "" && r.Picked == decide.Overall && r.Waiting == ""
	}, "the owner to pick progress")
	project(t, h, unrelatedProject, store.ProjectFolder{NodeID: mac.id, Path: "/work/unrelated"})
	d.mu.Lock()
	d.where, d.wards = map[string]string{words: unrelatedProject}, nil
	d.mu.Unlock()
	return []domain.ThreadID{a.ThreadID, b.ThreadID, prior}
}
