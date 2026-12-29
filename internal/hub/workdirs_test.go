package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
)

// Two conversations about no directory make a file of the same name at the same
// time. Each keeps its own, and the owner can have both. That is so on a device
// that is granted a workspace too, also if that lies below a hidden directory.
func TestConversationsAboutNoDirectoryKeepApart(t *testing.T) {
	for _, granted := range []bool{false, true} {
		h := newTestHub(t)
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		own, work, scratch := filepath.Join(root, "home", "nodes", "local"), filepath.Join(root, ".site", "work"), filepath.Join(root, "scratch")
		for _, d := range []string{own, work, scratch} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		started, places := "/", filepath.Join(own, "work")
		if granted {
			inSettings(t, h, "auto")
			started, places = work, filepath.Join(work, "conversations")
			grant, _ := json.Marshal(protocol.WorkspaceGrant{Work: work, Scratch: scratch})
			if err := os.WriteFile(filepath.Join(own, "workspace-grant.json"), grant, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		hand := realDevice(t, h, func(c *node.DaemonConfig) { c.NodeDir = own })
		t.Chdir(started)
		type talk struct {
			SendResult
			req protocol.AdapterStartRequest
		}
		talks := map[string]talk{}
		for _, what := range []string{"番茄钟", "倒计时"} {
			res := mustSend(t, h, map[string]any{"prompt": "做一个" + what + "网页", "harness": "fake"})
			if res.Queued {
				t.Fatalf("independent workspaces must start concurrently: %+v", h.slots.Status(res.NodeID))
			}
			var req protocol.AdapterStartRequest
			select {
			case req = <-hand.asked:
				if req.SessionID != res.SessionID {
					t.Fatal("another conversation received the request")
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("workspace dispatch timed out: %+v", h.slots.Status(res.NodeID))
			}
			if talks[what] = (talk{res, req}); req.CWD != filepath.Join(places, string(res.ThreadID)) || !strings.Contains(req.LedgerBlock, "当前目录 "+req.CWD+" 只归这条对话用") {
				t.Errorf("%s works in %s and is told %q", what, req.CWD, req.LedgerBlock)
			}
			if err := os.WriteFile(filepath.Join(req.CWD, "index.html"), []byte(what), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for what, it := range talks {
			for _, ev := range []protocol.AdapterEvent{{Kind: "started", CLISessionID: "native-" + what}, {Kind: "message", Text: "好了"}, {Kind: "completed"}} {
				ev.SessionID = it.req.SessionID
				hand.events <- ev
			}
			waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), it.ThreadID) }, "the turn to end")
			if w := getFile(t, h, it.req.SessionID, "index.html", nil); w.Code != 200 || w.Body.String() != what {
				t.Errorf("granted %v, %s got %d %q", granted, what, w.Code, w.Body)
			}
			var page struct {
				WorkDir string `json:"work_dir"`
			}
			if w := webCall(t, h, "GET", "/api/v1/threads/"+string(it.ThreadID), nil, nil); json.Unmarshal(w.Body.Bytes(), &page) != nil || page.WorkDir != it.req.CWD {
				t.Errorf("the page says it is in %q", page.WorkDir)
			}
		}
	}
}

// Words that end up in another conversation still speak of files in the first.
func TestAnotherConversationIsToldWhereTheFilesAre(t *testing.T) {
	h, mac := ownerDesk(t)
	d := sorted(t, h)
	d.says(decide.New, "", 1)
	first := tellFeishu(t, h, "om_a", "做一份装修手册")
	cmd := mac.dispatched(1)
	const dir = "/srv/work/thr_first"
	mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-1", "work_dir": dir})
	mac.answers(cmd, "手册在 ./手册.html。")
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), first.ThreadID) }, "the turn to end")
	const where = "mac 上的 " + dir + " 里做，提到的文件在那里"

	quoting := func(id, text string) {
		t.Helper()
		if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: id, ParentID: "om_a", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text,
			ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}); err != nil {
			t.Fatal(err)
		}
	}
	quoting("om_b", "加一节预算")
	if same := mac.dispatched(2); same.ThreadID != first.ThreadID || strings.Contains(same.UserPrompt, where) {
		t.Errorf("in the same conversation it reads %q", same.UserPrompt)
	}
	mac.rest(2)
	quoting("om_c", "/new 照这个做一份出租屋的")
	if other := mac.dispatched(3); other.ThreadID == first.ThreadID || !strings.Contains(other.UserPrompt, where) {
		t.Errorf("quoted into a new conversation it reads %q", other.UserPrompt)
	}
	mac.rest(3)
	for n, text := range map[int]string{4: "加一节预算"} {
		if code, _, body := move(t, h, routeOf(t, h, first.ThreadID, text), ""); code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		if moved := mac.dispatched(n); moved.ThreadID == first.ThreadID || !strings.Contains(moved.UserPrompt, where) {
			t.Errorf("moved to a new conversation it reads %q", moved.UserPrompt)
		}
	}
	mac.rest(4)
	d.says(decide.Say, "做一份装修手册", 1)
	tellFeishu(t, h, "om_d", "封面换一张")
	mac.rest(5)
	if code, _, body := move(t, h, routeOf(t, h, first.ThreadID, "封面换一张"), ""); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if moved := mac.dispatched(6); strings.Count(moved.UserPrompt, where) != 1 {
		t.Errorf("moved without a quote it reads %q", moved.UserPrompt)
	}
}

// The second executor was stopped before it had begun. The third looks for the
// files where the first made them.
func TestTheThirdExecutorFindsWhatTheFirstMade(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	a := chat(t, h, "看看平面图", map[string]string{"harness": "cc"})
	first := mac.dispatched(1)
	mac.done(first)
	tell(t, h, a.ThreadID, "换一个来看", map[string]any{"harness": "agy"})
	second := mac.dispatched(2)
	mustStop(t, h, a.ThreadID, "")
	mac.killed(second)
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), a.ThreadID) }, "the second to stop")
	tell(t, h, a.ThreadID, "再换一个", map[string]any{"harness": "fake"})
	if third := mac.dispatched(3); first.EarlierSession != "" || second.EarlierSession != first.SessionID || third.EarlierSession != first.SessionID {
		t.Errorf("%q, %q, %q after %q", first.EarlierSession, second.EarlierSession, third.EarlierSession, first.SessionID)
	}
}
