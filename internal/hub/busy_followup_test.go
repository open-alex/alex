package hub

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

const independentWords = "用一句话解释日食"

func decidedWord(t *testing.T, h *Hub, key string) (f store.Followup) {
	t.Helper()
	waitForCondition(t, 4*time.Second, func() bool {
		f, _ = h.store.FollowupBy(t.Context(), "", key)
		return f.Decision != ""
	}, "decision for "+key)
	return
}

func TestBusyAutomaticTransfer(t *testing.T) {
	for _, desk := range []bool{false, true} {
		t.Run(map[bool]string{true: "desk", false: "chat"}[desk], func(t *testing.T) {
			r := newDeskRig(t, domain.HarnessCodex)
			h := r.h
			r.mac.drop()
			r.mac.rights = true
			r.mac.connect()
			// What is said on the home page to a busy desk goes to another seat, so it
			// waits there only when it is said into that conversation.
			send := func(words, key string) SendResult {
				body := map[string]any{"external_msg_id": key, "harness": "codex"}
				if desk && key == "first" {
					return r.says(words, body)
				}
				return tell(t, h, r.desk, words, body)
			}
			first := send("核对甲项目的发布脚本", "first")
			r.desk = first.ThreadID
			a := r.mac.dispatched(1)
			r.mac.begins(a)
			d := sorted(t, h)
			d.busyAnswer(independentWords, "独立且自足", "只需文字回答", .99)
			if out := send(independentWords, "second"); !out.Held || out.Steered {
				t.Fatal(out)
			}
			f := decidedWord(t, h, "second")
			if f.Status != store.FollowupApart || f.MovedTo == "" || f.MovedTo == first.ThreadID || !strings.Contains(f.Decision, "0.99") {
				t.Fatalf("decision: %+v", f)
			}
			child := r.mac.dispatched(2)
			if child.Desk || child.PermissionMode != domain.PermPlan || child.UserPrompt != independentWords || child.ThreadID != f.MovedTo || child.CommandID != f.Turn {
				t.Fatalf("child: %+v", child)
			}
			if desk {
				open, err := deskOpen(t.Context(), h)
				if err != nil {
					t.Fatal(err)
				}
				for _, event := range open {
					if event.Text == independentWords {
						t.Fatal("transferred twice")
					}
				}
				r.settles(a, "done", "", eventAbout(t, a, "核对甲项目"))
			}
			r.mac.done(child)
			views := followupsIn(t.Context(), h, first.ThreadID)
			if len(views) != 1 || views[0].MovedTo != child.ThreadID || views[0].Text != "" || views[0].Note != "" {
				t.Fatalf("expected only a link to the child: %+v", views)
			}
			r.mac.done(a)
			if got := send(independentWords, "second"); got.RouteAction != "moved" {
				t.Fatal(got)
			}
			if r.mac.count(protocol.MethodSteerTurn) != 0 || r.mac.count(protocol.MethodInterruptTurn) != 0 {
				t.Fatal("touched original")
			}
			r.mac.noMore(2)
			r.mac.drop()
			next := restarted(t, h)
			r.mac.serve(next)
			r.mac.connect()
			flushAll(t, next)
			if got := followupsIn(t.Context(), next, first.ThreadID); len(got) != 1 || got[0].MovedTo != f.MovedTo {
				t.Fatal(got)
			}
			r.mac.noMore(2)
		})
	}
}

func TestBusyDefaultFIFO(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac", runs(domain.HarnessCodex))
	first := chat(t, h, "整理手册", map[string]string{"harness": "codex"})
	a := mac.dispatched(1)
	mac.begins(a)
	d := sorted(t, h)
	for i, tc := range []struct {
		words, relation, resource string
		sure                      float64
	}{
		{"再改一次", "追问", "只需文字回答", .99},
		{"编辑同目录的文件", "独立且自足", "共用工作区", .99},
		{"说说天气", "独立且自足", "只需文字回答", .6},
	} {
		d.busyAnswer(tc.words, tc.relation, tc.resource, tc.sure)
		got := tell(t, h, first.ThreadID, tc.words, map[string]any{"external_msg_id": tc.words})
		if !got.Held || got.Steered {
			t.Fatal(got)
		}
		f := decidedWord(t, h, tc.words)
		if f.Status != store.FollowupHeld || !strings.Contains(f.Decision, "原顺序") {
			t.Fatal(i, f)
		}
	}
	if mac.count(protocol.MethodSteerTurn) != 0 {
		t.Fatal("implicit steer")
	}
	mac.done(a)
	for i, words := range []string{"再改一次", "编辑同目录的文件", "说说天气"} {
		next := mac.dispatched(i + 2)
		if next.ThreadID != first.ThreadID || next.UserPrompt != words {
			t.Fatalf("%d: %+v", i, next)
		}
		mac.done(next)
	}
	mac.noMore(4)
}

func TestBusyCompetingClaims(t *testing.T) {
	for _, action := range []string{"apart", "drop", "now", "end"} {
		t.Run(action, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			first := chat(t, h, "整理手册", nil)
			a := mac.dispatched(1)
			mac.begins(a)
			tell(t, h, first.ThreadID, independentWords, map[string]any{"external_msg_id": "busy"})
			f := decidedWord(t, h, "busy")
			ctx := context.Background()
			if !strings.Contains(f.Decision, "不可用") {
				t.Fatal(f.Decision)
			}
			var race sync.WaitGroup
			race.Go(func() {
				finishDecision(h, f, a.CommandID, followupPlan{kind: decide.TextOnly}, "合成的竞争结果")
			})
			race.Go(func() {
				switch action {
				case "apart":
					_, _ = beginApart(ctx, h, f.ID, unpack(f))
				case "drop":
					_ = drop(ctx, h, f.ID, webOwner)
				case "now":
					_ = sayNow(ctx, h, f.ID, webOwner)
				case "end":
					mac.done(a) //nolint:contextcheck // the device reports on its own connection
				}
			})
			race.Wait()
			if action != "end" {
				mac.done(a)
			}
			flushAll(t, h)
			if action == "end" {
				// Both outcomes dispatch a second turn. The queue can already
				// be marked sent before the device receives the command.
				mac.dispatched(2)
			}
			final, err := h.store.FollowupBy(ctx, f.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			n := mac.count(protocol.MethodSteerTurn) + mac.count(protocol.MethodDispatchCommand) - 1
			if final.Status == store.FollowupDropped && action == "drop" {
				if n != 0 {
					t.Fatal("withdrawn words executed")
				}
			} else if n != 1 || final.Status != store.FollowupSent && final.Status != store.FollowupApart {
				t.Fatalf("executions=%d status=%s", n, final.Status)
			}
			finishDecision(h, f, a.CommandID, followupPlan{kind: decide.TextOnly}, "过期的结果")
			if mac.count(protocol.MethodSteerTurn)+mac.count(protocol.MethodDispatchCommand)-1 != n {
				t.Fatal("late duplicate")
			}
		})
	}
}

func TestBusyClassifierHangsOutsideQueue(t *testing.T) {
	for _, desk := range []bool{true, false} {
		t.Run(map[bool]string{true: "desk", false: "chat"}[desk], func(t *testing.T) {
			r := newDeskRig(t, domain.HarnessCodex)
			send := func(words, key string) SendResult {
				body := map[string]any{"external_msg_id": key, "harness": "codex"}
				if desk && key == "first" {
					return r.says(words, body)
				}
				return tell(t, r.h, r.desk, words, body)
			}
			first := send("整理手册", "first")
			r.desk = first.ThreadID
			a := r.mac.dispatched(1)
			r.mac.begins(a)
			d := sorted(t, r.h)
			d.busyAnswer(independentWords, "独立且自足", "只需文字回答", .99)
			gate := make(chan struct{})
			d.mu.Lock()
			d.hang = gate
			d.mu.Unlock()
			defer close(gate)
			begin := time.Now()
			res := send(independentWords, "queued")
			f, err := r.h.store.FollowupBy(t.Context(), "", "queued")
			// Stop words and where it belongs are still asked before it is kept,
			// for placePatience at most. Only the look at independence is deferred.
			if !res.Held || time.Since(begin) > placePatience+time.Second || err != nil || f.Status != store.FollowupHeld {
				t.Fatalf("not durably queued after %s: %+v %v", time.Since(begin), res, err)
			}
			if desk {
				r.settles(a, "done", "", eventAbout(t, a, "整理手册"))
			} else {
				f = decidedWord(t, r.h, "queued")
				if f.Status != store.FollowupHeld || !strings.Contains(f.Decision, "超时") {
					t.Fatal(f.Decision)
				}
			}
			begin = time.Now()
			r.mac.done(a)
			b := r.mac.dispatched(2)
			if time.Since(begin) > time.Second || b.ThreadID != first.ThreadID || b.UserPrompt != independentWords {
				t.Fatal(b)
			}
			r.mac.noMore(2)
		})
	}
}

func TestBusyManualTransferKeepsPicks(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	h := r.h
	h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
	asset, err := h.store.CreateAsset(t.Context(), domain.Asset{ID: "ast_sun", Name: "日食.png", ContentType: "image/png", SizeBytes: 3, SHA256: "x", StoragePath: "x"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := h.store.SaveProject(t.Context(), store.Project{Name: "天文"})
	if err != nil {
		t.Fatal(err)
	}
	r.says("写手册", map[string]any{"permission_mode": "plan"})
	a := r.turn(1)
	r.mac.begins(a)
	d := sorted(t, h)
	d.busyAnswer(independentWords, "独立且自足", "只需文字回答", .99)
	tell(t, h, r.desk, independentWords, map[string]any{"filed_in": id, "asset_ids": []string{asset.ID}, "external_msg_id": "manual", "permission_mode": "plan"})
	f := decidedWord(t, h, "manual")
	if f.Status != store.FollowupHeld || !strings.Contains(f.Decision, "资源") {
		t.Fatal(f)
	}
	got, err := beginApart(t.Context(), h, f.ID, unpack(f))
	if err != nil {
		t.Fatal(err)
	}
	b := r.mac.dispatched(2)
	if b.ThreadID != got.ThreadID || b.PermissionMode != domain.PermPlan || len(b.Attachments) != 1 || b.Attachments[0].ID != asset.ID ||
		listedIn(t, h, b.ThreadID) != "天文:" || !strings.Contains(b.UserPrompt, "写手册") {
		t.Fatalf("child: %+v", b)
	}
	original := followupsIn(t.Context(), h, r.desk)
	if len(original) != 0 {
		t.Fatal(original)
	}
}

func TestBusyQueuedChildOwnsRecovery(t *testing.T) {
	h := newTestHub(t)
	oneAtATime(t, h)
	mac := newStopDevice(t, h, "mac")
	first := chat(t, h, "整理手册", nil)
	a := mac.dispatched(1)
	mac.begins(a)
	tell(t, h, first.ThreadID, independentWords, map[string]any{"external_msg_id": "child"})
	f := decidedWord(t, h, "child")
	got, err := beginApart(t.Context(), h, f.ID, unpack(f))
	if err != nil || !got.Queued {
		t.Fatalf("child: %+v %v", got, err)
	}
	mac.drop()
	next := restarted(t, h)
	oneAtATime(t, next)
	mac.serve(next)
	mac.connect(a.SessionID)
	mac.done(a)
	waitForCondition(t, 4*time.Second, func() bool { flushAll(t, next); return mac.count(protocol.MethodDispatchCommand) >= 2 }, "child to resume")
	b := mac.dispatched(2)
	if b.ThreadID != got.ThreadID || !strings.HasPrefix(b.UserPrompt, independentWords) {
		t.Fatalf("recovered child: %+v", b)
	}
	mac.done(b)
	flushAll(t, next)
	if pending, err := next.store.Followups(t.Context(), first.ThreadID); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	mac.noMore(2)
}

func TestBusyWithdrawnRetryDoesNotReturn(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	first := chat(t, h, "整理手册", nil)
	a := mac.dispatched(1)
	mac.begins(a)
	send := func() SendResult {
		return tell(t, h, first.ThreadID, "放到最后", map[string]any{"external_msg_id": "withdraw"})
	}
	send()
	f := decidedWord(t, h, "withdraw")
	if err := drop(t.Context(), h, f.ID, webOwner); err != nil {
		t.Fatal(err)
	}
	if again := send(); again.Held || again.RouteAction != "dropped" {
		t.Fatal(again)
	}
	mac.done(a)
	flushAll(t, h)
	mac.noMore(1)
}
