package hub

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func checkout(path, remote string) protocol.RepositoryIdentity {
	return protocol.RepositoryIdentity{Path: path, Main: path, Remote: remote}
}

// onRecord is the owner's list of repositories, as a scan leaves it.
func onRecord(t *testing.T, h *Hub, has map[*stopDevice][]protocol.RepositoryIdentity) {
	t.Helper()
	var s repositoryState
	for d, copies := range has {
		s.Nodes = append(s.Nodes, repositoryNode{Node: d.id, Name: deviceName(d.id), Data: protocol.RepositoryInventory{Copies: copies}})
	}
	slices.SortFunc(s.Nodes, func(a, b repositoryNode) int { return strings.Compare(a.Name, b.Name) })
	raw, err := json.Marshal(s)
	if err == nil {
		err = h.store.SetSystemState(t.Context(), mapKey, string(raw))
	}
	if err != nil {
		t.Fatal(err)
	}
}

func goesTo(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, name string) string {
	t.Helper()
	out, refused := calls(t, h, cmd, goToRepositoryTool, map[string]any{"name": name})
	if refused != "" {
		t.Fatalf("refused: %s", refused)
	}
	device, _ := out["device"].(string)
	return device
}

// Nobody sorted the sentence beforehand, so it went to the device it would have
// gone to anyway. That one does not have the repository.
func TestExecutorGoesWhereTheRepositoryIs(t *testing.T) {
	h, mac, far := twoDevices(t)
	far.drop()
	far.dirs = append(far.dirs, "/work/todo-cli")
	far.connect()
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{mac: {checkout("/work/near", "")}, far: {checkout("/work/todo-cli", "")}})
	w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "todo-cli 报这个错，看看怎么回事", "harness": "cc", "model": "opus", "permission_mode": "plan", "asset_ids": []string{picture(t, h)}}, viaLocal)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	first := mac.dispatched(1)
	if !strings.Contains(first.LedgerBlock, "「todo-cli」不在这台设备能用的目录里，在线的 macbook-pro 上有。说的是它就用 alex_go_to_repository 换过去接着做，不要让本人去授权") {
		t.Fatal(first.LedgerBlock)
	}
	if to := goesTo(t, h, first, "todo-cli"); to != "macbook-pro" {
		t.Fatal(to)
	}
	far.none(t) // not before this turn is over
	mac.answers(first, "它在 macbook-pro 上，换过去接着做。")
	next := far.dispatched(1)
	if next.ThreadID != first.ThreadID || next.UserPrompt != first.UserPrompt || next.CWD != "/work/todo-cli" || next.Harness != domain.HarnessCC || next.Model != "opus" || next.PermissionMode != domain.PermPlan || len(next.Attachments) != 1 || next.Attachments[0].Earlier {
		t.Fatalf("%+v", next)
	}
	v := openThread(t, h, first.ThreadID)
	if !strings.Contains(v.said(), "已换新会话，原因是「todo-cli」不在 mac 上，改到有它的 macbook-pro 接着做") {
		t.Errorf("the owner is not told:\n%s", v.said())
	}
	if _, refused := calls(t, h, next, goToRepositoryTool, map[string]any{"name": "near"}); !strings.Contains(refused, "已经换过一次设备") {
		t.Errorf("one sentence can go back and forth: %q", refused)
	}
	far.answers(next, "少了一个参数")
	if v = openThread(t, h, first.ThreadID); v.Thread.Status != "completed" || v.Session.NodeID != far.id {
		t.Fatalf("%s on %s", v.Thread.Status, v.Session.NodeID)
	}
	// What is said next goes on there.
	chat(t, h, "那修一下", map[string]string{"thread_id": string(first.ThreadID), "harness": "cc", "model": "opus"})
	far.dispatched(2)
	if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
		t.Fatalf("mac got %d turns", n)
	}
}

func TestFeishuGetsTheAnswerFromTheOtherDevice(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	far := newStopDevice(t, h, "far", func(d *stopDevice, _ *domain.Node) { d.dirs = []string{"/work/todo-cli"} })
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/todo-cli", "")}})
	if _, err := h.UpdateRuntimeConfig(t.Context(), domain.RuntimeConfig{DefaultNode: "mac"}); err != nil {
		t.Fatal(err)
	}
	tellFeishu(t, h, "om_work", "todo-cli 里最大的文件是哪个")
	first := mac.dispatched(1)
	goesTo(t, h, first, "todo-cli")
	mac.answers(first, "换到 far 上接着做。")
	far.answers(far.dispatched(1), "是 store.go")
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_work"), "是 store.go") }, "the answer to reach Feishu")
	waitForCondition(t, 5*time.Second, func() bool { return len(pendingRows(t, h)) == 0 }, "the message to count as answered")
}

// Nothing is on the owner's list yet, or the repository came later than it.
func TestExecutorFindsARepositoryThatIsNotOnTheList(t *testing.T) {
	for name, listed := range map[string]bool{"no list": false, "an older list": true} {
		t.Run(name, func(t *testing.T) {
			h, mac, far := twoDevices(t)
			far.drop()
			far.dirs = append(far.dirs, "/work/todo-cli")
			far.repos = []protocol.RepositoryIdentity{checkout("/work/todo-cli", "github.com/me/todo-cli")}
			far.connect()
			if listed {
				onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{mac: {checkout("/work/near", "")}})
			}
			chat(t, h, "todo-cli 里最大的文件是哪个", nil)
			first := mac.dispatched(1)
			goesTo(t, h, first, "me/todo-cli")
			mac.answers(first, "换过去接着做。")
			if cmd := far.dispatched(1); cmd.CWD != "/work/todo-cli" {
				t.Fatalf("%+v", cmd)
			}
			s, err := h.repoState(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			has := slices.ContainsFunc(s.Nodes, func(n repositoryNode) bool { return len(n.Data.Copies) > 0 && n.Node == far.id })
			if has == listed {
				t.Errorf("the owner's own list was replaced, or a first one not kept: %+v", s.Nodes)
			}
		})
	}
}

func TestNobodyHasTheRepository(t *testing.T) {
	h, mac, far := twoDevices(t)
	for _, d := range []*stopDevice{mac, far} {
		d.drop()
		d.repos = []protocol.RepositoryIdentity{}
		d.connect()
	}
	chat(t, h, "整理一下", nil)
	if _, refused := calls(t, h, mac.dispatched(1), goToRepositoryTool, map[string]any{"name": "todo-cli"}); !strings.Contains(refused, "在线的设备上都没有叫「todo-cli」的仓库") {
		t.Error(refused)
	}
}

func TestExecutorIsToldWhyItCannotGo(t *testing.T) {
	h, mac, far := twoDevices(t)
	nas := newStopDevice(t, h, "nas", func(d *stopDevice, _ *domain.Node) { d.runs = []domain.HarnessKind{domain.HarnessPi} })
	away := newStopDevice(t, h, "away")
	away.drop()
	closed := checkout("/home/me/diary", "")
	closed.DiscoveryOnly = true
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{
		mac:  {checkout("/work/near", ""), closed},
		far:  {checkout("/work/api", "github.com/shop/api")},
		nas:  {checkout("/work/api", "github.com/blog/api"), checkout("/work/photos", "")},
		away: {checkout("/work/ledger", "")}})
	chat(t, h, "整理一下", nil)
	cmd := mac.dispatched(1)
	for name, want := range map[string]string{
		"near":     "就在这台设备的 /work/near",
		"diary":    "就在这台设备的 /home/me/diary，不用换。不过只是发现了它，本人没有授权在那里执行",
		"ledger":   "只在 away 上，它现在不在线。告诉本人要等它连上，不要让他去授权",
		"todo-cli": "没有找到叫「todo-cli」的仓库，不过 mac 没能查：这台设备上的 Alex 版本太旧",
		"photos":   "「photos」在 nas 上，但是换不过去：nas 上没有装",
		"api":      "有 2 个不同的仓库都叫「api」",
		" ":        "写明是哪个仓库",
	} {
		_, refused := calls(t, h, cmd, goToRepositoryTool, map[string]any{"name": name})
		if !strings.Contains(refused, want) {
			t.Errorf("%s: %q", name, refused)
		}
	}
	_, refused := calls(t, h, cmd, goToRepositoryTool, map[string]any{"name": "api"})
	if !strings.Contains(refused, "github.com/shop/api，在 macbook-pro") || !strings.Contains(refused, "github.com/blog/api，在 nas") {
		t.Fatal(refused)
	}
	id := repoIdentity(far.id, checkout("/work/api", "github.com/shop/api"))
	if to := goesTo(t, h, cmd, id); to != "macbook-pro" || !strings.Contains(refused, id) {
		t.Fatalf("%s, offered %s", to, refused)
	}
}

// Going to a folder that was only discovered is not leave to work in it. Whoever
// goes on there is told so, also when the owner did not say the name as it is on
// his list.
func TestWhoeverGoesOnInADiscoveredFolderAsksFirst(t *testing.T) {
	const ask = "先问他同不同意，同意了再进去"
	for _, words := range []string{"diary 里写了啥", "我记日记那个仓库里写了啥"} {
		h, mac, far := twoDevices(t)
		closed := checkout("/home/me/diary", "")
		closed.DiscoveryOnly = true
		onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{mac: {checkout("/work/near", "")}, far: {closed, checkout("/work/far", "")}})
		res := chat(t, h, words, nil)
		first := mac.dispatched(1)
		goesTo(t, h, first, "diary")
		mac.answers(first, "换过去接着做。")
		next := far.dispatched(1)
		if told := next.UserPrompt + next.LedgerBlock; next.CWD != "." || !strings.Contains(told, "macbook-pro 的 /home/me/diary") || !strings.Contains(told, ask) {
			t.Errorf("%s: goes on in %q and is told %s", words, next.CWD, told)
		}
		if v := openThread(t, h, res.ThreadID); strings.Contains(v.said(), ask) || strings.Count(v.said(), words) != 1 {
			t.Errorf("the owner reads\n%s", v.said())
		}
		// Where he lets Alex work there is nothing to ask.
		chat(t, h, "看看 far", nil)
		first = mac.dispatched(2)
		goesTo(t, h, first, "far")
		mac.answers(first, "换过去接着做。")
		if open := far.dispatched(2); open.CWD != "/work/far" || strings.Contains(open.UserPrompt+open.LedgerBlock, ask) {
			t.Errorf("%q: %s", open.CWD, open.UserPrompt)
		}
	}
}

// A page, a schedule or somebody in a group cannot send work to another device.
func TestOnlyTheOwnersWordsGoToAnotherDevice(t *testing.T) {
	h, mac, far := twoDevices(t)
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/far", "")}})
	if _, err := h.Send(t.Context(), SendRequest{Channel: "trigger", ExternalChatID: "main", Harness: domain.HarnessFake, NodeName: "mac", Prompt: "看看 far"}); err != nil {
		t.Fatal(err)
	}
	if _, refused := calls(t, h, mac.dispatched(1), goToRepositoryTool, map[string]any{"name": "far"}); !strings.Contains(refused, "只有本人当面说的话") {
		t.Fatal(refused)
	}
	mission := missionIn(t, h, project(t, h, "对账", store.ProjectFolder{NodeID: mac.id, Path: "/work/near"}))
	res := chat(t, h, "看看 far", map[string]string{"mission_id": string(mission)})
	if _, refused := calls(t, h, mac.dispatched(2), goToRepositoryTool, map[string]any{"name": "far"}); !strings.Contains(refused, "在 macbook-pro 上，不过这个对话在做一件事项") {
		t.Fatal(res, refused)
	}
}

// A wait makes a mission of a conversation, which does not tie it to its device.
// What it has not finished there does. What it still waits for comes along.
func TestAWaitLetsTheConversationGo(t *testing.T) {
	type rig struct {
		h        *Hub
		mac, far *stopDevice
		mid      domain.MissionID
		tid      domain.ThreadID
	}
	begin := func(t *testing.T, called bool) (r rig, cmd protocol.DispatchCommandParams) {
		r.h, r.mac, r.far = twoDevices(t)
		onRecord(t, r.h, map[*stopDevice][]protocol.RepositoryIdentity{r.far: {checkout("/work/far", "")}})
		r.tid = chat(t, r.h, "两小时后看看构建", nil).ThreadID
		first := r.mac.dispatched(1)
		asks(t, r.h, first, map[string]any{"action": "wait", "until": "time", "seconds": 7200, "then": "看看构建"})
		r.mac.answers(first, "好")
		if r.mid = mustThread(t, r.h, r.tid).MissionID; r.mid == "" {
			t.Fatal("no mission came of the wait")
		}
		chat(t, r.h, "不等了，去 far 看看", map[string]string{"thread_id": string(r.tid)})
		cmd = r.mac.dispatched(2)
		if called {
			asks(t, r.h, cmd, map[string]any{"action": "cancel_wait"})
		}
		return r, cmd
	}
	refused := func(t *testing.T, r rig, cmd protocol.DispatchCommandParams, want string) {
		t.Helper()
		if _, why := calls(t, r.h, cmd, goToRepositoryTool, map[string]any{"name": "far"}); !strings.Contains(why, want) {
			t.Fatalf("%q lacks %q", why, want)
		}
		r.mac.answers(cmd, "先不换")
		r.far.none(t)
	}
	t.Run("goes", func(t *testing.T) {
		r, cmd := begin(t, true)
		goesTo(t, r.h, cmd, "far")
		r.mac.answers(cmd, "换过去接着做。")
		next := r.far.dispatched(1)
		if next.ThreadID != r.tid || next.CWD != "/work/far" || next.UserPrompt != cmd.UserPrompt {
			t.Fatalf("%+v", next)
		}
		control := func(when string) {
			t.Helper()
			c, err := r.h.store.Control(t.Context(), r.mid)
			if err != nil || mustThread(t, r.h, r.tid).MissionID != r.mid || c.Node != r.far.id || c.Leftover() != "" {
				t.Fatalf("%s: %+v %v", when, c, err)
			}
		}
		control("under way")
		r.far.answers(next, "构建是好的")
		control("answered")
		chat(t, r.h, "再看一眼", map[string]string{"thread_id": string(r.tid)})
		r.far.dispatched(2)
		if n := r.mac.count(protocol.MethodDispatchCommand); n != 2 {
			t.Fatalf("mac got %d turns", n)
		}
	})
	t.Run("still waits", func(t *testing.T) {
		r, cmd := begin(t, false)
		goesTo(t, r.h, cmd, "far")
		r.mac.answers(cmd, "换过去接着做。")
		r.far.answers(r.far.dispatched(1), "看过了")
		setTestNow(r.h, r.h.now().Add(3*time.Hour))
		r.h.tickControls(t.Context())
		if wake := r.far.dispatched(2); wake.ThreadID != r.tid || !strings.Contains(wake.UserPrompt, "看看构建") {
			t.Fatalf("%+v", wake)
		}
		if n := r.mac.count(protocol.MethodDispatchCommand); n != 2 {
			t.Fatalf("mac got %d turns", n)
		}
	})
	t.Run("waits in a project", func(t *testing.T) {
		r, cmd := begin(t, false)
		c, err := r.h.store.Control(t.Context(), r.mid)
		if err != nil {
			t.Fatal(err)
		}
		c.Node = r.mac.id
		if _, err = r.h.store.ChangeControl(t.Context(), r.mid, store.ControlChange{State: c, Now: r.h.now()}); err != nil {
			t.Fatal(err)
		}
		refused(t, r, cmd, "还在等一件事，等到了要在 mac 上接着做")
	})
	t.Run("files left", func(t *testing.T) {
		r, cmd := begin(t, true)
		c, err := r.h.store.Control(t.Context(), r.mid)
		if err != nil {
			t.Fatal(err)
		}
		c.Uncommitted = &store.Uncommitted{Node: r.mac.id, Files: []string{"app.go"}}
		if _, err = r.h.store.ChangeControl(t.Context(), r.mid, store.ControlChange{State: c, Now: r.h.now()}); err != nil {
			t.Fatal(err)
		}
		refused(t, r, cmd, "在 mac 上还有 1 个文件改了没提交：app.go。先收好尾")
	})
	t.Run("turn unseen", func(t *testing.T) {
		r, cmd := begin(t, true)
		c, err := r.h.store.Control(t.Context(), r.mid)
		if err != nil {
			t.Fatal(err)
		}
		c.Unseen = []domain.SessionID{cmd.SessionID}
		if _, err = r.h.store.ChangeControl(t.Context(), r.mid, store.ControlChange{State: c, Now: r.h.now()}); err != nil {
			t.Fatal(err)
		}
		refused(t, r, cmd, "还不知道它改了哪些文件")
	})
	t.Run("changed since", func(t *testing.T) {
		r, cmd := begin(t, true)
		goesTo(t, r.h, cmd, "far")
		r.mac.altered(cmd, "换过去接着做。", protocol.TurnFile{Path: "app.go", Added: 1})
		if said := openThread(t, r.h, r.tid).said(); !strings.Contains(said, "没有换到 macbook-pro 上：这一轮在 mac 上又改了文件，还没有提交") {
			t.Fatal(said)
		}
		r.far.none(t)
	})
}

// A turn that does not get done is not to be done again elsewhere, and what it
// had arranged is no business of the next one.
func TestTurnThatIsNotDoneGoesNowhere(t *testing.T) {
	for name, end := range map[string]func(mac *stopDevice, cmd protocol.DispatchCommandParams){
		"stopped": func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mustStop(mac.t, mac.h, cmd.ThreadID, "正在停止")
			mac.killed(cmd)
		},
		"stopped too late": func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mustStop(mac.t, mac.h, cmd.ThreadID, "正在停止")
			mac.answers(cmd, "换过去接着做。")
		},
		"failed": func(mac *stopDevice, cmd protocol.DispatchCommandParams) {
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrAPI5xx, "message": "503"}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, far := twoDevices(t)
			onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/far", "")}})
			res := chat(t, h, "看看 far", nil)
			cmd := mac.dispatched(1)
			goesTo(t, h, cmd, "far")
			end(mac, cmd)
			chat(t, h, "算了，今天周几", map[string]string{"thread_id": string(res.ThreadID)})
			mac.answers(mac.dispatched(2), "周四")
			far.none(t)
		})
	}
}

func TestOtherDeviceLeavesBeforeTheWorkArrives(t *testing.T) {
	h, mac, far := twoDevices(t)
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/far", "")}})
	res := chat(t, h, "看看 far", nil)
	cmd := mac.dispatched(1)
	goesTo(t, h, cmd, "far")
	far.drop()
	mac.answers(cmd, "换到 macbook-pro 上接着做。")
	if said := openThread(t, h, res.ThreadID).said(); !strings.Contains(said, "没有换到 macbook-pro 上：macbook-pro 不在线") {
		t.Fatal(said)
	}
}

// Whoever takes a turn over at a limit used to be asked about a picture it did
// not get.
