package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// While the model does not answer, page and card say that it is asked again,
// until it is heard. The turn did not fail, so nobody else takes it over.
func TestAskingTheModelAgainIsSaid(t *testing.T) {
	h, mac, mock, _ := ownerPhone(t)
	showProcess(t, h, true)
	if w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]string{{"harness": "cc"}}, "is_default": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	tellFeishu(t, h, "om_a", "整理值班手册")
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	changes, stop := h.bus.Subscribe()
	defer stop()
	retry := func(times string) {
		mac.event(cmd.SessionID, protocol.EventActivityNote, map[string]any{"kind": "retry", "text": times})
	}
	card := func(what string, ok func(string) bool) {
		t.Helper()
		defer func() {
			if t.Failed() {
				t.Log(mock.shows("card_ck_1"))
			}
		}()
		waitForCondition(t, 3*time.Second, func() bool { return ok(mock.shows("card_ck_1")) }, what)
	}
	const second = "模型没有回应，正在重试（第 2 次）"

	retry("1")
	retry("2")
	card("the second attempt", func(s string) bool { return strings.Contains(s, second) })
	for said := ""; said != second; {
		select {
		case ev := <-changes:
			if ev.Type == protocol.EventActivityNote {
				said, _ = ev.Payload.(map[string]any)["text"].(string)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("the page was told %q", said)
		}
	}

	open := func() string {
		w := webCall(t, h, "GET", "/api/v1/threads/"+string(cmd.ThreadID), nil, nil)
		var v struct {
			Again string `json:"asking_again"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &v)
		return v.Again
	}
	if got := open(); got != second {
		t.Fatalf("a page opened now shows %q", got)
	}
	// It is heard, but thinks for a while first.
	retry("0")
	card("no more of that", func(s string) bool { return !strings.Contains(s, "重试") })
	if got := open(); got != "" {
		t.Fatalf("a page opened now shows %q", got)
	}
	retry("3")
	card("the third attempt", func(s string) bool { return strings.Contains(s, "正在重试（第 3 次）") })
	mac.event(cmd.SessionID, protocol.EventAssistantDelta, map[string]any{"text": "手册分三章。"})
	card("the words in its place", func(s string) bool {
		return strings.Contains(s, "手册分三章。") && !strings.Contains(s, "重试")
	})
	retry("1")
	card("both, halfway through the answer", func(s string) bool {
		return strings.Contains(s, "手册分三章。") && strings.Contains(s, "正在重试（第 1 次）")
	})
	mac.event(cmd.SessionID, protocol.EventToolStarted, map[string]any{"id": "one", "tool": "Bash", "target": "make", "kind": "command"})
	card("a step in its place", func(s string) bool {
		return strings.Contains(s, "手册分三章。") && !strings.Contains(s, "重试")
	})

	for range 9 {
		retry("9")
	}
	if v := h.circuit.State("mac", domain.HarnessCC); v.State != "healthy" {
		t.Fatalf("%+v", v)
	}
	mac.answers(cmd, "手册分三章。写好了。")
	card("the answer", func(s string) bool { return strings.Contains(s, "写好了。") && !strings.Contains(s, "重试") })
}
