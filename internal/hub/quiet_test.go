package hub

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// A page opened in the middle of a turn has to know what it waits for and since
// when nothing has come. Nothing on the page itself tells.
func TestWhatATurnWaitsForIsThereAfterAReload(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "数一数有几个文件", nil)
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	last := func() store.Sign {
		t.Helper()
		var v struct {
			Where struct {
				Last store.Sign `json:"last"`
			} `json:"where"`
		}
		if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/threads/"+string(res.ThreadID), nil, nil).Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v.Where.Last
	}
	if s := last(); s.Kind != "" || s.Text != "" {
		t.Fatalf("nothing has come yet, and it says %+v", s)
	}
	from := time.Now()
	for _, c := range []struct{ kind, id, text, want string }{
		{protocol.ActivityRetry, "", "2", "模型没有回应，正在重试（第 2 次）"},
		{protocol.ActivityRetry, protocol.RetryLink, "3", "和模型的连接断了，正在重连（第 3 次）"},
		{protocol.ActivityRetry, protocol.RetryLimit, "4", "模型那边限流了，正在重试（第 4 次）"},
		{protocol.ActivityBackground, "", "node count.mjs", "在等后台的「node count.mjs」跑完"},
		{protocol.ActivityThinking, "", "", ""},
	} {
		mac.event(cmd.SessionID, protocol.EventActivityNote, map[string]any{"kind": c.kind, "id": c.id, "text": c.text})
		if s := last(); s.Kind != c.kind || s.Text != c.want || s.At.Before(from) || time.Since(s.At) > time.Minute {
			t.Fatalf("%s is kept as %+v", c.kind, s)
		}
	}
	thought := last().At
	mac.event(cmd.SessionID, protocol.EventActivityNote, map[string]any{"kind": protocol.ActivityRetry, "text": "5"})
	if s := last(); !s.At.Equal(thought) || s.Text != "模型没有回应，正在重试（第 5 次）" {
		t.Fatalf("asked again after %s, and it says %+v", thought, s)
	}
	for _, came := range []func(){
		func() { mac.event(cmd.SessionID, protocol.EventAssistantDelta, map[string]any{"text": "一共"}) },
		func() {
			mac.event(cmd.SessionID, protocol.EventToolStarted, map[string]any{"id": "one", "tool": "Bash", "target": "ls", "kind": "command"})
		},
		func() {
			mac.event(cmd.SessionID, protocol.EventToolCompleted, map[string]any{"id": "one", "tool": "Bash", "status": "ok"})
		},
	} {
		before := last().At
		came()
		if s := last(); s.Kind != "" || s.Text != "" || !s.At.After(before) {
			t.Fatalf("something came after %s, and it says %+v", before, s)
		}
	}
	mac.answers(cmd, "一共三个。")
	var left int
	if err := h.store.Reader().QueryRow(`SELECT count(*) FROM system_state WHERE key LIKE 'sign:%'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d signs are left of a turn that is over: %v", left, err)
	}
}
