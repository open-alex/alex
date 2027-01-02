package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A turn counts as sent while the Hub still looks up what to tell it. The device does not
// have it yet, so a stop of that moment finds nothing there, and has to come after it.
func TestStopWhileATurnIsOnItsWay(t *testing.T) {
	h := newTestHub(t)
	var late atomic.Bool
	looking, look := make(chan struct{}, 1), make(chan struct{})
	mac := newStopDevice(t, h, "mac", func(d *stopDevice, _ *domain.Node) {
		d.dirs, d.git = []string{"/work/site"}, true
		d.answer = func(msg protocol.WireMessage) any {
			var asked protocol.WorkdirInfo
			switch {
			case msg.Method == protocol.MethodInterruptTurn && d.count(protocol.MethodDispatchCommand) < 2:
				return &protocol.WireError{Code: protocol.CodeNotRunning, Message: "not running"}
			case msg.Method == protocol.MethodNodeWorkdirInfo && late.Load() && json.Unmarshal(msg.Params, &asked) == nil && asked.Beside:
				looking <- struct{}{}
				go func() {
					<-look
					d.send(protocol.WireMessage{ID: msg.ID, Result: msg.Params}, nil)
				}()
				return laterOn{}
			}
			return nil
		}
	})
	res := chat(t, h, "看看首页", map[string]string{"cwd": "/work/site"})
	first := mac.dispatched(1)
	mac.event(first.SessionID, protocol.EventSessionCompleted, ending(first, map[string]any{}))

	late.Store(true)
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		webCall(t, h, "POST", "/api/v1/chat/send", map[string]string{"prompt": "改页脚", "harness": "fake", "cwd": "/work/site", "thread_id": string(res.ThreadID)}, viaLocal)
	}()
	<-looking
	pressed := make(chan string, 1)
	go func() {
		code, body := pressStop(t, h, res.ThreadID)
		pressed <- fmt.Sprint(code, body)
	}()
	mac.stopped(1)
	if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
		t.Fatalf("%d turns were sent before the stop", n)
	}
	close(look)
	<-sent
	if said := <-pressed; !strings.Contains(said, "正在停止") {
		t.Fatal(said)
	}
	second := mac.dispatched(2)
	if p := mac.stopped(2); p.SessionID != second.SessionID { // without waiting for its next report
		t.Fatalf("stopped %s, the turn is in %s", p.SessionID, second.SessionID)
	}
	mac.killed(second)
	if v := openThread(t, h, res.ThreadID); v.Thread.Status != "interrupted" || v.Stop != "" {
		t.Fatalf("after the device confirms: %s %q", v.Thread.Status, v.Stop)
	}
	if n := mac.count(protocol.MethodInterruptTurn); n != 2 {
		t.Fatalf("asked to stop %d times", n)
	}
}
