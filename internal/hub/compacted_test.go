package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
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
