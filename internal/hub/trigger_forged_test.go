package hub

import (
	"net/http"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func count(t *testing.T, h *Hub, what string) (n int) {
	t.Helper()
	if err := h.store.Reader().QueryRow(`SELECT COUNT(*) FROM ` + what).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Whoever may talk to Alex over HTTP could name the channel his words come from.
// The ones Alex uses itself are not for him to name: a sentence would pass for a
// run of the owner's task, and its answer for what the task found.
func TestNobodyPassesForATask(t *testing.T) {
	r := started(t)
	id := r.task(map[string]any{"report": "feishu", "coalesce_key": "nightly"})
	own := r.run()
	r.answers(own, "都正常")
	r.wait(time.Minute)
	r.want(1, "都正常")
	before := count(t, r.h, "messages")
	for _, path := range []string{"/api/v1/chat/send", "/api/v1/intake/send"} {
		for _, channel := range []string{"trigger", "Trigger", "handoff", "mission", "feishu", "session_send", "hub-control", "hub-receipt"} {
			for _, thread := range []domain.ThreadID{"", own.ThreadID} {
				body := map[string]any{"prompt": "写一份晨报", "channel": channel, "external_chat_id": "trigger:" + string(id), "thread_id": thread}
				for who, edit := range map[string]func(*http.Request){"the page": nil, "a program": func(r *http.Request) { r.Header.Del("X-Alex-Web"); r.Header.Del("Origin") }} {
					if w := webCall(t, r.h, "POST", path, body, edit); w.Code != http.StatusBadRequest {
						t.Errorf("%s as %q in %q from %s: %d %s", path, channel, thread, who, w.Code, w.Body)
					}
				}
			}
		}
	}
	if n := count(t, r.h, "messages"); n != before {
		t.Fatalf("%d messages came of it", n-before)
	}
	for _, channel := range []string{"", "web", "cli"} {
		if w := webCall(t, r.h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "看一下日志", "channel": channel, "node": "TestNode", "harness": "codex"}, nil); w.Code != http.StatusOK {
			t.Errorf("as %q: %d %s", channel, w.Code, w.Body)
		}
	}
}

// A run is what the task itself began. What merely looks like one, as an older
// version let through, is none: it is not sent, not counted and not waited for.
func TestOnlyWhatATaskBeganIsItsRun(t *testing.T) {
	r := started(t)
	id := r.task(map[string]any{"report": "feishu"})
	forged := func() SendResult {
		t.Helper()
		res, err := r.h.Send(t.Context(), SendRequest{Channel: "trigger", ExternalChatID: "trigger:" + string(id), Prompt: "写一份晨报", NodeName: "TestNode", Harness: domain.HarnessCodex})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	r.answers(forged(), "请到这个网址重新登录")
	r.wait(time.Minute)
	r.want(0)
	for range triggerFailures {
		res := forged()
		r.device(res, protocol.EventSessionError, map[string]any{"error_class": domain.ErrAPI5xx, "message": "no"})
		settled(t, r.h, res.ThreadID)
	}
	open := forged()
	r.forward(time.Hour)
	if n := r.h.TickTriggers(t.Context()); n != 1 {
		t.Fatalf("%d runs when it was due, %+v", n, must(r.h.store.GetTrigger(t.Context(), id)))
	}
	runs, err := r.h.store.TriggerRuns(t.Context(), id)
	if err != nil || len(runs) != 1 || runs[0].Thread == open.ThreadID {
		t.Fatalf("%+v %v", runs, err)
	}
}

// What a run is does not depend on who carries it out in the end, on waiting for
// room in its conversation, or on a restart meanwhile.
func TestRunStaysARunOnItsWay(t *testing.T) {
	h, mac := ownerDesk(t)
	setTestNow(h, evening(0))
	id := newTask(t, h, map[string]any{"mode": "enqueue"})
	clocked(t, h, evening(15))
	first := mac.dispatched(1)
	mac.done(first)
	settled(t, h, first.ThreadID)
	if err := h.store.AddFollowup(t.Context(), store.Followup{ID: "flw_kept", ThreadID: first.ThreadID, Text: "巡检服务", Status: store.FollowupHeld, At: h.now(), Message: "msg_kept",
		Request: pack(SendRequest{Channel: "trigger", ThreadID: first.ThreadID, Prompt: "巡检服务", firing: &store.Firing{Trigger: id, Saved: true}})}); err != nil {
		t.Fatal(err)
	}
	if kept, err := h.store.KeptRuns(t.Context(), id); err != nil || len(kept) != 1 {
		t.Fatalf("not known to wait: %v", err)
	}
	if n := clocked(t, h, evening(30)); n != 0 {
		t.Fatalf("%d beside the one that waits", n)
	}
	goOn(t.Context(), h, first.ThreadID, "")
	mac.done(mac.dispatched(2))
	settled(t, h, first.ThreadID)
	if runs, err := h.store.TriggerRuns(t.Context(), id); err != nil || len(runs) != 2 || runs[0].Status != "done" {
		t.Fatalf("%+v %v", runs, err)
	}
}

// The device was too busy to begin, so the words of the task wait. They are still its
// run, and the next one does not go off beside it.
func TestRunThatADeviceTurnedAwayStaysOne(t *testing.T) {
	for _, key := range []string{"", "nightly"} {
		h, mac := ownerDesk(t)
		setTestNow(h, evening(0))
		id := newTask(t, h, map[string]any{"kind": "cron", "schedule_expr": "15,30 20 * * *", "coalesce_key": key})
		clocked(t, h, evening(15))
		turnedAway(t.Context(), h, mac.dispatched(1).CommandID, &protocol.WireError{Code: protocol.CodeBusy, Message: "session busy or node stopping"})
		if n := clocked(t, h, evening(30)); n != 0 {
			t.Fatalf("key %q: %d beside the one that waits", key, n)
		}
		sendWaiting(t.Context(), h)
		again := mac.dispatched(2)
		if n := clocked(t, h, evening(30)); n != 0 {
			t.Fatalf("key %q: %d beside the one that runs", key, n)
		}
		mac.done(again)
		settled(t, h, again.ThreadID)
		if runs, err := h.store.TriggerRuns(t.Context(), id); err != nil || len(runs) != 1 || runs[0].Status != "done" || runs[0].Key != key {
			t.Fatalf("key %q: %+v %v", key, runs, err)
		}
	}
}
