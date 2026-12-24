package hub

import (
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// It has answered and leaves a command running. "Stop" ends that command, and the
// conversation says so below the word: the answer above it still says that it runs.
func TestStoppingWhatRunsInTheBackgroundIsSaid(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "起一个数数的脚本", nil)
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	const runs = "脚本跑起来了，跑完告诉你。"
	mac.event(cmd.SessionID, protocol.EventAssistantDelta, map[string]any{"command_id": cmd.CommandID, "text": runs})
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "/stop", "thread_id": string(res.ThreadID)}, viaLocal)
	mac.stopped(1)
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": runs, "last_answer": len(runs)}))
	end := killedBy(cmd)
	end["cut"] = []protocol.CutShort{{What: "node count.mjs", RanMS: 21800, Last: "22"}, {What: "node wait.mjs", RanMS: 95000}}
	mac.event(cmd.SessionID, protocol.EventSessionError, end)
	const want = "assistant: " + runs + "\nuser: /stop\nsystem: 已停止。后台的「node count.mjs」跑了 22 秒，最后输出的是「22」。后台的「node wait.mjs」跑了 1 分 35 秒。"
	v := openThread(t, h, res.ThreadID)
	if !strings.HasSuffix(v.said(), want) || v.Thread.Status != "interrupted" || v.Session.Status != domain.SessionInterrupted {
		t.Fatalf("it is %s and %s, and says\n%s", v.Thread.Status, v.Session.Status, v.said())
	}
}
