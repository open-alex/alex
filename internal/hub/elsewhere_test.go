package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// A conversation whose device is away goes on with one that can do the work, and
// Alex says so. It waits only for what is nowhere else.
func TestAConversationDoesNotWaitForADeviceThatIsAway(t *testing.T) {
	h, mac, far := twoDevices(t)
	h.startedAt = time.Now().Add(-time.Minute)
	h.SetClock(func() time.Time { return time.Now().Add(2 * time.Minute) }) // it has been away for a while
	d := sorted(t, h)
	d.knows(map[string][2]string{
		"再列三个小的": {decide.Say, "列出最大的几个文件"}, "图里标题放大": {decide.Say, "画一张架构图"}, "再查一遍": {decide.Say, "查只在这台的目录"}, "间距也调一下": {decide.Say, "改登录页的按钮"}, "催一下": {decide.Say, "登录页上线"}, "合并进去": {decide.Say, "改到一半的活"},
	})
	big := mustSend(t, h, map[string]any{"prompt": "列出最大的几个文件", "harness": "cc", "node": "macbook-pro", "cwd": "/work/both"})
	cmd := far.dispatched(1)
	far.works(cmd, "cli-far")
	far.answers(cmd, "最大的是 server.go。")
	drawn := mustSend(t, h, map[string]any{"prompt": "画一张架构图", "harness": "cc", "node": "macbook-pro"})
	cmd = far.dispatched(2)
	far.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": "draw", "kind": "command", "tool": "Bash", "target": "dot -o map.svg", "status": "ok"}))
	far.rest(2)
	only := mustSend(t, h, map[string]any{"prompt": "查只在这台的目录", "harness": "cc", "node": "macbook-pro", "cwd": "/work/far"})
	far.rest(3)
	half := mustSend(t, h, map[string]any{"prompt": "改到一半的活", "harness": "cc", "node": "macbook-pro", "cwd": "/work/both"})
	cmd = far.dispatched(4)
	far.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-half", "worktree_path": "/work/both/.alex/half"})
	far.rest(4)
	edited := mustSend(t, h, map[string]any{"prompt": "改登录页的按钮", "harness": "cc", "node": "macbook-pro", "cwd": "/work/both"})
	cmd = far.dispatched(5)
	far.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": "edit", "kind": "tool", "tool": "Edit", "target": "/work/both/login.css", "status": "ok"}))
	far.rest(5)
	// The checks of a goal look at the device it was worked on.
	mission := missionIn(t, h, project(t, h, "登录页", store.ProjectFolder{NodeID: far.id, Path: "/work/both"}, store.ProjectFolder{NodeID: mac.id, Path: "/work/both"}))
	goal := chat(t, h, "登录页上线", map[string]string{"mission_id": string(mission), "node": "macbook-pro", "harness": "cc"})
	far.rest(6)
	far.drop()

	res := atHome(t, h, "再列三个小的", nil)
	cmd = mac.dispatched(1)
	if res.ThreadID != big.ThreadID || cmd.CWD != "/work/both" || cmd.Harness != domain.HarnessCC || !strings.Contains(cmd.LedgerBlock, "最大的是 server.go") {
		t.Fatalf("%+v\n%+v", res, cmd)
	}
	const stay = "在 macbook-pro 上做的文件还留在那边"
	if said := openThread(t, h, big.ThreadID).said(); !strings.Contains(said, "macbook-pro 不在线，换到了 mac") || strings.Contains(said+cmd.LedgerBlock, stay) {
		t.Fatal(said)
	}
	// What a script or sed changed there is on no record, so the executor hears of it anyway.
	const unseen = "那边没提交、没推送的改动和生成的文件，这里没有。他这句要接着那些做，就不要重做，也不要翻记录拼凑，马上告诉他要等 macbook-pro 连上"
	if !strings.Contains(cmd.LedgerBlock, unseen) {
		t.Fatal(cmd.LedgerBlock)
	}
	mac.rest(1)
	atHome(t, h, "图里标题放大", nil) // needs no directory at all
	if cmd = mac.rest(2); cmd.ThreadID != drawn.ThreadID {
		t.Fatalf("%+v", cmd)
	}
	if !strings.Contains(cmd.LedgerBlock, unseen) {
		t.Fatal(cmd.LedgerBlock)
	}
	if said := openThread(t, h, drawn.ThreadID).said(); !strings.Contains(said, stay) {
		t.Fatal(said)
	}
	for text, c := range map[string]struct {
		in   domain.ThreadID
		want string
	}{"再查一遍": {only.ThreadID, "「查只在这台的目录」用的目录只在 macbook-pro 上，它现在不在线"}, "合并进去": {half.ThreadID, "「改到一半的活」改到一半的文件只在 macbook-pro 上，它现在不在线"},
		"间距也调一下": {edited.ThreadID, "「改登录页的按钮」改过的文件在 macbook-pro 上，它现在不在线"}, "催一下": {goal.ThreadID, "macbook-pro 不在线"}} {
		w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]string{"prompt": text}, viaLocal)
		if w.Code < 400 || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d %s", text, w.Code, w.Body)
		}
	}
	// Whoever is named is waited for.
	if got := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "接着画", "thread_id": drawn.ThreadID, "node": "macbook-pro"}, viaLocal); got.Code < 400 || !strings.Contains(got.Body.String(), "macbook-pro 不在线") {
		t.Errorf("%d %s", got.Code, got.Body)
	}
	if n := mac.count(protocol.MethodDispatchCommand); n != 2 {
		t.Fatalf("%d turns", n)
	}

	// Once the device is back the executor hears of it, one time, and can go back to
	// what was left there.
	far.connect()
	atHome(t, h, "图里标题放大", nil)
	cmd = mac.dispatched(3)
	if cmd.ThreadID != drawn.ThreadID || !strings.Contains(cmd.UserPrompt, "它现在连上了") || strings.Contains(openThread(t, h, drawn.ThreadID).said(), "它现在连上了") {
		t.Fatalf("%+v", cmd)
	}
	out, refused := calls(t, h, cmd, goToRepositoryTool, map[string]any{"device": "macbook-pro"})
	if refused != "" || out["device"] != "macbook-pro" {
		t.Fatal(refused, out)
	}
	mac.answers(cmd, "图在 macbook-pro 上，换回去做。")
	if cmd = far.dispatched(7); cmd.ThreadID != drawn.ThreadID || cmd.CWD != "." || !strings.HasPrefix(cmd.UserPrompt, "图里标题放大") {
		t.Fatalf("%+v", cmd)
	}
	far.answers(cmd, "标题放大了。")
	if said := openThread(t, h, drawn.ThreadID).said(); !strings.Contains(said, "要用的文件在 macbook-pro 上，换过去接着做") {
		t.Fatal(said)
	}
	for i, want := range []bool{true, false} { // the other one that had left
		atHome(t, h, "再列三个小的", nil)
		if cmd = mac.rest(4 + i); strings.Contains(cmd.UserPrompt, "它现在连上了") != want {
			t.Fatalf("%d: %s", i, cmd.UserPrompt)
		}
	}
}

// A device that dropped off only just now is waited for, and whoever wrote the
// sentence reads which one it is.
func TestADeviceThatJustDroppedOffIsWaitedFor(t *testing.T) {
	const waiting = "macbook-pro 刚断开，先等它连回来，最多 30 秒"
	for name, back := range map[string]bool{"回来了": true, "没回来": false} {
		t.Run(name, func(t *testing.T) {
			h, mac, far := twoDevices(t)
			h.startedAt = time.Now().Add(-time.Minute)
			first := mustSend(t, h, map[string]any{"prompt": "列出最大的几个文件", "harness": "cc", "node": "macbook-pro", "cwd": "/work/both"})
			far.rest(1)
			changes, stop := h.bus.Subscribe()
			defer stop()
			far.drop()
			sent := make(chan SendResult, 1)
			go func() {
				w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "再列三个小的", "thread_id": first.ThreadID, "external_msg_id": "web_1"}, viaLocal)
				var res SendResult
				_ = json.Unmarshal(w.Body.Bytes(), &res)
				sent <- res
			}()
			for told := false; !told; {
				select {
				case c := <-changes:
					told = c.Type == "send.waiting"
					if raw, _ := json.Marshal(c.Payload); told && (!strings.Contains(string(raw), waiting) || !strings.Contains(string(raw), "web_1")) {
						t.Fatal(string(raw))
					}
				case <-time.After(5 * time.Second):
					t.Fatal("the page is not told")
				}
			}
			on, turn := mac, 1
			if back {
				far.connect()
				on, turn = far, 2
			} else {
				h.SetClock(func() time.Time { return time.Now().Add(waitsReturn) })
			}
			if res := <-sent; res.ThreadID != first.ThreadID || res.NodeName != deviceName(on.id) {
				t.Fatalf("%+v", res)
			}
			on.dispatched(turn)
		})
	}
}

// The loop that starts what is due also expires approvals and goes on with goals.
func TestAScheduleDoesNotHoldTheLoopForADevice(t *testing.T) {
	h, mac, far := twoDevices(t)
	h.startedAt = time.Now().Add(-time.Minute)
	tr, code, said := schedule(t, h, "POST", "", domain.Trigger{Name: "列大文件", Kind: "interval", ScheduleExpr: "1h", Prompt: "列出最大的几个文件", TargetNode: "macbook-pro", Mode: "enqueue", Enabled: true})
	if code != http.StatusOK {
		t.Fatal(code, said)
	}
	due, _, err := h.FireTriggerByID(t.Context(), tr.ID)
	if err != nil {
		t.Fatal(err)
	}
	far.rest(1)
	due.NextRunAt = h.now()
	if err := h.store.UpdateTrigger(t.Context(), due); err != nil {
		t.Fatal(err)
	}
	far.drop()
	began := time.Now()
	if n := h.TickTriggers(t.Context()); n != 1 || time.Since(began) > 10*time.Second {
		t.Fatalf("started %d after %s", n, time.Since(began))
	}
	mac.dispatched(1)
}

func TestFeishuReadsWhichDeviceIsWaitedFor(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	h.startedAt = time.Now().Add(-time.Minute)
	tellFeishu(t, h, "om_a", "列出最大的几个文件")
	mac.answers(mac.dispatched(1), "列好了。")
	mac.drop()
	sent := make(chan error, 1)
	go func() {
		_, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_b", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: "再列三个小的", ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))})
		sent <- err
	}()
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_b"), "mac 刚断开，先等它连回来") }, "Feishu to tell what it waits for")
	mac.connect()
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	mac.answers(mac.dispatched(2), "又列了三个。")
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_b"), "又列了三个") }, "the answer")
}

// Two copies of a repository are the same one, wherever they are on the disk.
func TestTheSameRepositoryIsFoundOnTheOtherDevice(t *testing.T) {
	h, _, _ := twoDevices(t)
	found := func(id domain.NodeID, copies ...protocol.RepositoryIdentity) repositoryNode {
		return repositoryNode{Node: id, Data: protocol.RepositoryInventory{Copies: copies}}
	}
	raw, _ := json.Marshal(repositoryState{Nodes: []repositoryNode{
		found("nod_macbook-pro", protocol.RepositoryIdentity{Path: "/work/far", Main: "/work/far", Remote: "git.example/team/atlas"}, protocol.RepositoryIdentity{Path: "/work/secret", Main: "/work/secret", Remote: "git.example/team/other"}),
		found("nod_mac", protocol.RepositoryIdentity{Path: "/src/atlas", Main: "/src/atlas", Remote: "git.example/team/atlas"}, protocol.RepositoryIdentity{Path: "/src/other", Main: "/src/other", Remote: "git.example/team/other", DiscoveryOnly: true}),
	}})
	if err := h.store.SetSystemState(t.Context(), mapKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{"/work/far": "/src/atlas", "/work/far/web/src": "/src/atlas/web/src", "/work/farther": "", "/work/secret": ""} {
		if got, err := sameRepository(t.Context(), h, "nod_macbook-pro", dir, "nod_mac"); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", dir, got, err, want)
		}
	}
}
