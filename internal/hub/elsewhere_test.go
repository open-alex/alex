package hub

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	awayFromHome = "mac 不在线，这条对话改在 mbp 上做，不在项目「app」的目录里，也没有独立检查。"
	inItsCopy    = "mac 不在线，这条对话改在 mbp 上的项目「app」目录里做，没有独立检查，也不会自动提交。"
	copyOnMbp    = "/home/mbp/app"
)

// twoDesks has the default project on mac, and mbp next to it.
func twoDesks(t *testing.T, with ...func(*stopDevice, *domain.Node)) (h *Hub, mac, mbp *stopDevice) {
	t.Helper()
	h, mac = hostedDesk(t)
	if err := h.store.DeleteNode(t.Context(), "nod_test"); err != nil {
		t.Fatal(err)
	}
	h.startedAt = time.Time{} // long enough ago for every device to be back
	return h, mac, newStopDevice(t, h, "mbp", with...)
}

// linked adds the directory another device has of the default project.
func linked(t *testing.T, h *Hub, d *stopDevice, dir string) string {
	t.Helper()
	list, err := h.store.ListProjects(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	list[0].Folders = append(list[0].Folders, store.ProjectFolder{NodeID: d.id, Path: dir, VCS: "git"})
	if _, err = h.store.SaveProject(t.Context(), list[0]); err != nil {
		t.Fatal(err)
	}
	return list[0].ID
}

// hasDirs has a device tell which directories it has.
func hasDirs(dirs ...string) func(*stopDevice, *domain.Node) {
	return func(d *stopDevice, _ *domain.Node) { d.dirs = append([]string{}, dirs...) }
}

// ask says something from an entry, and returns why nothing came of it if so.
func ask(t *testing.T, h *Hub, entry string, tid domain.ThreadID, text string) (res SendResult, no string) {
	t.Helper()
	if entry == "飞书" {
		res, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: domain.NewID("om"), ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text", Text: text,
			ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))})
		if err != nil {
			t.Fatal(err)
		}
		if res.RouteAction == "not_started" {
			return SendResult{}, res.StatusText
		}
		return res, ""
	}
	via, path := viaLocal, "/api/v1/intake/send"
	if entry == "域名" {
		via = viaDomain
	}
	if tid != "" {
		path = "/api/v1/chat/send"
	}
	w := webCall(t, h, "POST", path, map[string]string{"prompt": text, "thread_id": string(tid), "tier": "workhorse"}, via)
	if w.Code >= 400 {
		return SendResult{}, w.Body.String()
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res, ""
}

// withoutProject is a desk whose new conversations work in no directory.
func withoutProject(t *testing.T) (h *Hub, mac, mbp *stopDevice) {
	t.Helper()
	h, mac, mbp = twoDesks(t)
	list, err := h.store.HostedProjects(t.Context())
	if err != nil || len(list) != 1 || h.store.SetProjectPolicy(t.Context(), list[0].ID, nil) != nil {
		t.Fatal(list, err)
	}
	return h, mac, mbp
}

// toldNo says something that nothing can be done about, and returns the answer.
func toldNo(t *testing.T, h *Hub, entry string, tid domain.ThreadID, text string) string {
	t.Helper()
	res, no := ask(t, h, entry, tid, text)
	if no == "" {
		t.Fatalf("%s went out: %+v", text, res)
	}
	return no
}

// The laptop that holds the default project is closed. What the owner says from
// anywhere is still done, and he reads where and what is missing.
func TestPlainWordsDoNotWaitForTheDefaultProject(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac, mbp := twoDesks(t)
			mac.drop()
			res := tell(t, h, "", "把日志采样率调低")
			cmd := mbp.dispatched(1)
			if res.NodeName != "mbp" || res.Notice != awayFromHome || cmd.CWD != "." || cmd.ObserveRepo != "" {
				t.Fatalf("%+v\n%+v", res, cmd)
			}
			if said := openThread(t, h, res.ThreadID).said(); said != "user: 把日志采样率调低\nsystem: "+awayFromHome {
				t.Fatal(said)
			}
			if name == "飞书" {
				turn := h.feishuLive.findTurn(res.ThreadID, res.SessionID)
				if turn == nil || turn.snap.Notice != awayFromHome {
					t.Fatalf("the card does not say so: %+v", turn)
				}
			}
			mbp.rest(1)

			// It goes on where it is, and says it once.
			mac.connect()
			if next := tell(t, h, res.ThreadID, "再调低一点"); next.ThreadID != res.ThreadID || next.NodeName != "mbp" || next.Notice != "" {
				t.Fatalf("%+v", next)
			}
			mbp.rest(2)
			if n := strings.Count(openThread(t, h, res.ThreadID).said(), "没有独立检查"); n != 1 {
				t.Fatalf("said %d times", n)
			}
			mac.none(t)
		})
	}
}

// Where the project lies on another device too, the work is done there.
func TestTheCopyOfTheDefaultProjectComesFirst(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac, mbp := twoDesks(t, hasDirs(copyOnMbp))
			linked(t, h, mbp, copyOnMbp)
			idle := newStopDevice(t, h, "air", hasDirs())
			mac.drop()
			res := tell(t, h, "", "把日志采样率调低")
			cmd := mbp.rest(1)
			if res.Notice != inItsCopy || cmd.CWD != copyOnMbp || cmd.ObserveRepo != "" {
				t.Fatalf("%+v\n%+v", res, cmd)
			}
			if said := openThread(t, h, res.ThreadID).said(); !strings.HasPrefix(said, "user: 把日志采样率调低\nsystem: "+inItsCopy) {
				t.Fatal(said)
			}
			if p, err := h.progress(t.Context()); err != nil || len(p.Owner) != 0 {
				t.Fatalf("%+v %v", p.Owner, err) // nothing is committed, and no check was promised
			}
			idle.none(t)
			mac.none(t)
		})
	}
}

// The same path alone proves nothing. A copy that is gone, or
// that lies where the work cannot be done, does not count.
func TestWhatCountsAsACopy(t *testing.T) {
	for name, tc := range map[string]struct {
		dirs   []string
		link   string
		dir    string
		notice string
	}{
		"same path":        {dirs: []string{hostedRepo}, dir: ".", notice: awayFromHome},
		"another path":     {dirs: []string{"/work/other"}, dir: ".", notice: awayFromHome},
		"copy is gone":     {dirs: []string{}, link: copyOnMbp, dir: ".", notice: awayFromHome},
		"cannot tell":      {dir: ".", notice: awayFromHome},
		"cannot tell, yet": {link: copyOnMbp, dir: copyOnMbp, notice: inItsCopy},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, mbp := twoDesks(t, func(d *stopDevice, _ *domain.Node) { d.dirs = tc.dirs })
			if tc.link != "" {
				linked(t, h, mbp, tc.link)
			}
			mac.drop()
			res := atHome(t, h, "把日志采样率调低", nil)
			if cmd := mbp.dispatched(1); cmd.CWD != tc.dir || res.Notice != tc.notice {
				t.Fatalf("%s %s", cmd.CWD, res.Notice)
			}
		})
	}
}

// Being there is one condition among others. The rest hold as before.
func TestOtherConditionsStillHold(t *testing.T) {
	h, mac, mbp := twoDesks(t, hasDirs(copyOnMbp), func(d *stopDevice, _ *domain.Node) { d.runs = []domain.HarnessKind{domain.HarnessPi} })
	linked(t, h, mbp, copyOnMbp)
	air := newStopDevice(t, h, "air", func(_ *stopDevice, n *domain.Node) {
		n.Labels = map[string]string{"display": "yes", "isolation": "L1"}
	})
	mac.drop()
	// The one with the directory lacks the program, so the next one does it.
	if res := atHome(t, h, "把日志采样率调低", map[string]string{"harness": "agy"}); res.NodeName != "air" || res.Notice != strings.ReplaceAll(awayFromHome, "mbp", "air") {
		t.Fatalf("%+v", res)
	}
	air.rest(1)
	body := map[string]any{"prompt": "截图", "tier": "workhorse", "harness": "agy", "labels": map[string]string{"display": "no"}}
	if got := refusedAt(t, h, body); !strings.Contains(got, "没有带「display=no」标签的设备") { // mac has no such label either
		t.Error(got)
	}
	for _, more := range []map[string]any{{"labels": map[string]string{"display": "yes"}}, {"isolation": "L1"}} {
		more["prompt"], more["tier"], more["harness"] = "截图", "workhorse", "agy"
		if w := webCall(t, h, "POST", "/api/v1/chat/send", more, viaLocal); w.Code != 200 {
			t.Error(more, w.Body)
		}
	}
	air.rest(2)
	air.rest(3)
	// The device of the project is there and falls short of what is asked.
	mac.connect()
	if res := another(t, h, "再截一张", map[string]string{"harness": "agy"}); res.NodeName != "mac" {
		t.Fatalf("%+v", res)
	}
	mac.rest(1)
	w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "截图", "tier": "workhorse", "harness": "agy", "labels": map[string]string{"display": "yes"}}, viaLocal)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "mac 现在做不了，这条对话改在 air 上做") {
		t.Fatal(w.Code, w.Body)
	}
	air.rest(4)
	mbp.none(t)
}

func TestDefaultProjectIsBackOnceItsDeviceIs(t *testing.T) {
	h, mac, mbp := twoDesks(t)
	if res := atHome(t, h, "起草发布说明", nil); res.Notice != "" {
		t.Fatalf("%+v", res)
	}
	if cmd := mac.rest(1); cmd.CWD != hostedRepo || cmd.ObserveRepo != hostedRepo {
		t.Fatalf("%+v", cmd)
	}
	mac.drop()
	another(t, h, "核对发布清单", nil)
	mbp.rest(1)
	mac.connect()
	if res := another(t, h, "清点备用钥匙", nil); res.Notice != "" {
		t.Fatalf("%+v", res)
	}
	if cmd := mac.dispatched(2); cmd.CWD != hostedRepo || cmd.ObserveRepo != hostedRepo {
		t.Fatalf("%+v", cmd)
	}
	mbp.noMore(1)
}

// The device was there when Alex picked it, and is gone before it could be asked
// for the directory, or never answers because its lid is closed.
func TestDefaultProjectDropsAfterItWasPicked(t *testing.T) {
	for name, tell := range ownerEntries {
		for _, silent := range []bool{false, true} {
			why := map[bool]string{false: "断开", true: "没有回应"}[silent]
			t.Run(name+" "+why, func(t *testing.T) {
				t.Parallel()
				h, mac, mbp := twoDesks(t)
				mac.drop()
				mac.looksUp = make(chan struct{})
				t.Cleanup(func() { close(mac.looksUp) })
				mac.connect()
				told := make(chan SendResult, 1)
				go func() { told <- tell(t, h, "", "把日志采样率调低") }()
				waitForCondition(t, 3*time.Second, func() bool { return mac.count(protocol.MethodNodeWorkdirInfo) == 1 }, "mac to be asked")
				mbp.none(t)
				want := strings.Replace(awayFromHome, "不在线", "没有回应", 1)
				if !silent {
					mac.drop()
					want = awayFromHome
				}
				select {
				case res := <-told:
					if res.NodeName != "mbp" || res.Notice != want {
						t.Fatalf("%+v", res)
					}
				case <-time.After(8 * time.Second):
					t.Fatal("nobody took it")
				}
				if cmd := mbp.dispatched(1); cmd.CWD != "." || cmd.ObserveRepo != "" {
					t.Fatalf("%+v", cmd)
				}
				mac.none(t)
				if n := threadCount(t, h); n != 1 {
					t.Fatalf("%d conversations", n)
				}
			})
		}
	}
}

// Once a conversation has begun on a device, it stays there, even if the device
// drops off before it could start.
func TestQueuedWorkDoesNotLeaveItsDevice(t *testing.T) {
	h, mac, mbp := twoDesks(t)
	oneAtATime(t, h)
	chat(t, h, "先跑这个", map[string]string{"node": "mac"})
	busy := mac.dispatched(1)
	res := another(t, h, "起草发布说明", nil)
	if !res.Queued || res.NodeName != "mac" {
		t.Fatalf("%+v", res)
	}
	mac.drop()
	if _, where := whereAt(t.Context(), h, mustThread(t, h, res.ThreadID)); !strings.Contains(where, "mac 不在线") {
		t.Fatal(where)
	}
	mbp.none(t)
	mac.connect(busy.SessionID)
	mac.event(busy.SessionID, protocol.EventSessionCompleted, ending(busy, map[string]any{}))
	if cmd := mac.dispatched(2); cmd.ThreadID != res.ThreadID || cmd.CWD != hostedRepo {
		t.Fatalf("%+v", cmd)
	}
}

// A project that was named is done where its directory is, on any device.
func TestANamedProjectIsDoneWhereItLies(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac, mbp := twoDesks(t, hasDirs(copyOnMbp))
			d := sorted(t, h)
			d.says(decide.New, "", 0.99)
			d.where = map[string]string{"app 项目": "app", "在 mac 上": "mac"}
			if res := tell(t, h, "", "app 项目里跑一遍回归"); res.NodeName != "mac" || res.Notice != "" {
				t.Fatalf("%+v", res)
			}
			if cmd := mac.rest(1); cmd.CWD != hostedRepo || cmd.ObserveRepo != hostedRepo {
				t.Fatalf("%+v", cmd)
			}
			linked(t, h, mbp, copyOnMbp)
			mac.drop()
			res := tell(t, h, "", "app 项目里跑一遍回归")
			if cmd := mbp.rest(1); res.Notice != inItsCopy || cmd.CWD != copyOnMbp || cmd.ObserveRepo != "" {
				t.Fatalf("%+v\n%+v", res, cmd)
			}
			// Named with it, the device counts.
			if got := toldNo(t, h, name, "", "在 mac 上，app 项目里跑一遍回归"); !strings.Contains(got, "「app」的目录在 mac 上，它现在不在线") {
				t.Fatal(got)
			}
			mbp.noMore(1)
		})
	}
}

// What a goal still has to do goes there too, and does not wait in the queue.
func TestAGoalIsDoneWhereItsProjectLies(t *testing.T) {
	h, mac, mbp := twoDesks(t, hasDirs(copyOnMbp))
	mid := missionIn(t, h, linked(t, h, mbp, copyOnMbp))
	mac.drop()
	if _, _, err := h.store.EnqueueMissionMailbox(t.Context(), mid, store.MissionMailboxItem{Instruction: "核对九月的账", Harness: "fake", Status: "pending"}); err != nil {
		t.Fatal(err)
	}
	h.drainPendingMissions(t.Context())
	cmd := mbp.rest(1)
	if cmd.CWD != copyOnMbp || !strings.Contains(openThread(t, h, cmd.ThreadID).said(), inItsCopy) {
		t.Fatalf("%+v", cmd)
	}
	h.tickControls(t.Context())
	if lanes, _ := placed(t, h, ofMission(mid)); slices.Contains(lanes, "done") {
		t.Fatal("taken for checked and done")
	}
}

const wentOn = "已换新会话，原因是原来的设备 mac 不在线，改在 mbp 上接着做。最初的要求、改过的文件和最近几轮对话已经带过去。"

// A conversation that left no files behind goes on on another device.
func TestAConversationGoesOnElsewhere(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac, mbp := twoDesks(t)
			d := sorted(t, h)
			d.says(decide.Chat, "", 0.99)
			begun := tell(t, h, "", "昨天的会几点开的")
			if cmd := mac.dispatched(1); cmd.CWD != "." {
				t.Fatalf("%+v", cmd)
			}
			mac.answers(mac.dispatched(1), "九点")
			mac.drop()
			// Exercise the placement rule after the grace period. Return timing
			// itself is covered by TestADeviceThatJustDroppedOffIsWaitedFor.
			h.SetClock(func() time.Time { return time.Now().Add(2 * justGone) })
			d.says(decide.Say, "昨天的会几点开的", 0.99)
			next := tell(t, h, begun.ThreadID, "都有谁来")
			cmd := mbp.dispatched(1)
			if next.ThreadID != begun.ThreadID || next.NodeName != "mbp" || next.Notice != wentOn || !strings.Contains(cmd.LedgerBlock, "九点") {
				t.Fatalf("%+v\n%s", next, cmd.LedgerBlock)
			}
			if n := strings.Count(openThread(t, h, begun.ThreadID).said(), wentOn); n != 1 {
				t.Fatalf("said %d times", n)
			}
			mbp.rest(1)
			// It stays there once mac is back.
			mac.connect()
			if last := tell(t, h, begun.ThreadID, "谁记的纪要"); last.NodeName != "mbp" || last.Notice != "" {
				t.Fatalf("%+v", last)
			}
			mac.noMore(1)
		})
	}
}

// The page repeats with every sentence how its conversation is run. That names
// no device. Set for this very sentence, it does.
func TestWhatThePageRepeatsNamesNoDevice(t *testing.T) {
	h, mac, mbp := withoutProject(t)
	th := chat(t, h, "整理会议纪要", map[string]string{"harness": "cc", "node": "mac"}).ThreadID
	mac.rest(1)
	mac.drop()
	// Exercise the placement rule after the grace period. Return timing
	// itself is covered by TestADeviceThatJustDroppedOffIsWaitedFor.
	h.SetClock(func() time.Time { return time.Now().Add(2 * justGone) })
	w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]string{"thread_id": string(th), "prompt": "再短一点", "node": "mac", "tier": "workhorse"}, viaLocal)
	if w.Code < 400 || !strings.Contains(w.Body.String(), "mac 不在线") {
		t.Fatal(w.Code, w.Body)
	}
	res := chat(t, h, "再短一点", map[string]string{"thread_id": string(th), "harness": "cc", "node": "mac", "model": "default", "effort": "default", "cwd": "."})
	if cmd := mbp.dispatched(1); res.NodeName != "mbp" || cmd.Harness != domain.HarnessCC {
		t.Fatalf("%+v", res)
	}
}

// Files that were changed lie on the device, and what still runs there may
// change more.
func TestWhatLiesOnADeviceStaysThere(t *testing.T) {
	for _, hears := range []bool{false, true} {
		h, mac, far := twoDesks(t, hasDirs("/work/notes"))
		sharedCheckout(t, h, mac, far, "/work/notes")
		if hears {
			sorted(t, h).says(decide.Say, "整理值班手册", 0.99)
		}
		th := chat(t, h, "整理值班手册", map[string]string{"cwd": "/work/notes", "node": "mac", "tier": "workhorse", "harness": ""}).ThreadID
		cmd := mac.dispatched(1) // it would move on if nothing was changed there, see TestAConversationGoesOnAtACopyOfItsRepository
		mac.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": "edit", "kind": "tool", "tool": "Edit", "target": "/work/notes/duty.md", "status": "ok"}))
		mac.rest(1)
		mac.drop()
		h.SetClock(func() time.Time { return time.Now().Add(2 * justGone) }) // long enough not to be waited for
		want := map[bool]string{true: "等它连上后再发一次，也可以说「换到 mbp 接着做」", false: "等它连上后再发一次，也可以在网页上换到 mbp 再发"}[hears]
		for name := range ownerEntries {
			if name == "飞书" && !hears {
				continue // nothing leads there from a private chat without asking
			}
			if got := toldNo(t, h, name, th, "再加一节"); !strings.Contains(got, "「整理值班手册」改过的文件在 mac 上，它现在不在线。"+want) {
				t.Errorf("%s: %s", name, got)
			}
		}
	}
	for name, end := range map[string]func(*stopDevice, protocol.DispatchCommandParams){
		"still at it": func(*stopDevice, protocol.DispatchCommandParams) {},
		"nobody knows": func(d *stopDevice, cmd protocol.DispatchCommandParams) {
			if err := d.h.store.UpdateSessionStatusOnly(d.t.Context(), cmd.SessionID, domain.SessionOutcomeUnknown); err != nil {
				d.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, mbp := withoutProject(t)
			th := chat(t, h, "整理会议纪要", map[string]string{"node": "mac"}).ThreadID
			end(mac, mac.dispatched(1))
			mac.drop()
			// Exercise the placement rule after the grace period. Return timing
			// itself is covered by TestADeviceThatJustDroppedOffIsWaitedFor.
			h.SetClock(func() time.Time { return time.Now().Add(2 * justGone) })
			webCall(t, h, "POST", "/api/v1/chat/send", map[string]string{"thread_id": string(th), "prompt": "再短一点", "tier": "workhorse"}, viaLocal)
			sendWaiting(t.Context(), h)
			mbp.none(t)
		})
	}
}

// Words that wait for a turn to end do not wait for its device after that.
func TestWaitingWordsGoOnElsewhere(t *testing.T) {
	h, mac, mbp := withoutProject(t)
	th := chat(t, h, "整理会议纪要", map[string]string{"harness": "agy", "node": "mac"}).ThreadID
	cmd := mac.dispatched(1)
	if res := chat(t, h, "再短一点", map[string]string{"thread_id": string(th), "harness": "agy"}); !res.Held {
		t.Fatalf("%+v", res)
	}
	h.nodes.DisconnectNode(mac.id)
	finishReply(t, h, cmd)
	sendWaiting(t.Context(), h)
	mbp.none(t) // it may only have changed the network
	h.SetClock(func() time.Time { return time.Now().Add(waitsReturn) })
	sendWaiting(t.Context(), h)
	if next := mbp.dispatched(1); next.ThreadID != th || next.UserPrompt != "再短一点" {
		t.Fatalf("%+v", next)
	}
}

// Right after Alex starts, a device gets the time to come back.
func TestADeviceMayComeBackFirst(t *testing.T) {
	h, mac, mbp := twoDesks(t)
	th := chat(t, h, "整理会议纪要", map[string]string{"node": "mac", "permission_mode": "plan"}).ThreadID // in no directory
	mac.rest(1)
	mac.drop()
	h.startedAt = time.Now()
	told := make(chan SendResult, 2)
	go func() {
		told <- atHome(t, h, "把日志采样率调低", nil)
		told <- chat(t, h, "再短一点", map[string]string{"thread_id": string(th), "permission_mode": "plan"})
	}()
	time.Sleep(300 * time.Millisecond)
	mac.connect()
	// The first goes on in the latest conversation, so the second waits there for its turn.
	a, b := <-told, <-told
	if a.NodeName != "mac" || a.ThreadID != th || !b.Held || b.ThreadID != th || a.Notice+b.Notice != "" {
		t.Fatalf("%+v\n%+v", a, b)
	}
	finishReply(t, h, mac.dispatched(2))
	if next := mac.dispatched(3); next.ThreadID != th || next.UserPrompt != "再短一点" {
		t.Fatalf("%+v", next)
	}
	mbp.none(t)
}

// What the owner tied to a device or a project does not go elsewhere by itself.
func TestWhatIsTiedToADeviceWaitsForIt(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac, mbp := twoDesks(t)
			d := sorted(t, h)
			d.says(decide.New, "", 0.99)
			begun := tell(t, h, "", "起草发布说明")
			mac.rest(1)
			mac.drop()
			h.SetClock(func() time.Time { return time.Now().Add(2 * justGone) }) // long enough not to be waited for
			before := threadCount(t, h)

			d.where = map[string]string{"在 mac 上": "mac", "app 项目": "app"}
			for words, want := range map[string]string{
				"在 mac 上清理缓存":  "mac 不在线",
				"app 项目里跑一遍回归": "「app」的目录在 mac 上，它现在不在线",
			} {
				if got := toldNo(t, h, name, "", words); !strings.Contains(got, want) {
					t.Errorf("%s: %s", words, got)
				}
			}
			d.says(decide.Say, "起草发布说明", 0.99)
			if got := toldNo(t, h, name, begun.ThreadID, "再加一节"); !strings.Contains(got, "「起草发布说明」用的目录只在 mac 上，它现在不在线") {
				t.Error(got)
			}
			mbp.none(t)
			if n := threadCount(t, h); n != before {
				t.Errorf("%d conversations, there were %d", n, before)
			}
		})
	}
}

// What is set on the page counts as said, and so does a goal of that project.
func TestWhatThePageNamesWaitsForItsDevice(t *testing.T) {
	h, mac, mbp := twoDesks(t, func(d *stopDevice, _ *domain.Node) { d.dirs = []string{} })
	list, err := h.store.ListProjects(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	mid := missionIn(t, h, list[0].ID)
	mac.drop()
	for name, more := range map[string]map[string]any{
		"device":    {"node": "mac"},
		"directory": {"cwd": hostedRepo},
		"scope":     {"scope_roots": []string{hostedRepo}},
		"goal":      {"mission_id": mid},
	} {
		body := map[string]any{"prompt": "清理缓存", "tier": "workhorse"}
		for k, v := range more {
			body[k] = v
		}
		if got := refusedAt(t, h, body); !strings.Contains(got, "不在线") {
			t.Errorf("%s: %s", name, got)
		}
	}
	w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/instruct", map[string]string{"instruction": "接着做"}, viaLocal)
	if !strings.Contains(w.Body.String(), "「app」的目录在 mac 上，它现在不在线") {
		t.Error(w.Code, w.Body)
	}
	mbp.none(t)
}

// The device goes in the instant after it was picked: once it has told of the
// directory, or once the conversation is on record. Nothing holds Alex still
// there, so this tries until it happens. Whatever comes first, the sentence is
// not done elsewhere without a word about it.
func TestDeviceGoesRightAfterItWasPicked(t *testing.T) {
	for name := range ownerEntries {
		for moment, want := range map[string]string{"说完目录": "elsewhere", "建好对话": "refused"} {
			t.Run(name+" "+moment, func(t *testing.T) {
				t.Parallel()
				for range 30 {
					if goesRightAfter(t, name, moment) == want {
						return
					}
				}
				t.Fatal("never went in time")
			})
		}
	}
}

func goesRightAfter(t *testing.T, name, moment string) string {
	t.Helper()
	h, mac, mbp := twoDesks(t)
	if moment == "建好对话" {
		go func() {
			for t.Context().Err() == nil {
				if list, _ := h.store.ListThreads(t.Context(), 1); len(list) > 0 {
					h.nodes.DisconnectNode(mac.id)
					return
				}
			}
		}()
	} else {
		mac.drop()
		mac.dirs, mac.leaves = []string{hostedRepo}, true
		mac.connect()
	}
	res, no := ask(t, h, name, "", "把日志采样率调低")
	if n := threadCount(t, h); n != 1 {
		t.Fatalf("%d conversations", n)
	}
	if no == "" && res.NodeName == "mbp" {
		if mbp.dispatched(1); res.Notice != awayFromHome {
			t.Fatalf("%+v", res)
		}
		mac.none(t)
		return "elsewhere"
	}
	mbp.none(t)
	if no == "" { // on its way by then
		return "sent"
	}
	p, err := h.progress(t.Context())
	if err != nil || !strings.Contains(no, "设备刚刚断开了。等它重新连上后再发一次") || len(p.Owner) != 1 || !strings.Contains(p.Owner[0].Detail, "没能交给设备执行") {
		t.Fatalf("%s\n%+v %v", no, p.Owner, err)
	}
	return "refused"
}

// The owner answers what a goal asks him while the device is away that alone can
// act on it. The answer is kept and goes out once the device is back, in every
// entry, and what the goal waited for cannot set it off a second time.
func TestAnAnswerWaitsForItsDevice(t *testing.T) {
	const words = "不等了，直接部署"
	begin := func(t *testing.T, entry string, ownGoal bool) (h *Hub, mac, mbp *stopDevice, tid domain.ThreadID, mid, target domain.MissionID) {
		h, mac, mbp = twoDesks(t, hasDirs())
		res, no := ask(t, h, entry, "", "支付改造做完后部署到演练站")
		if no != "" {
			t.Fatal(no)
		}
		cmd := mac.dispatched(1)
		target = addMission(t, h, "支付改造")
		q := map[string]any{"action": "wait", "until": "mission", "mission_id": target, "then": "部署到演练站"}
		if ownGoal {
			q["goal"] = "完成支付改造的演练并核对验收回执"
		}
		asks(t, h, cmd, q)
		mac.done(cmd)
		waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to end")
		tid, mid = res.ThreadID, mustThread(t, h, res.ThreadID).MissionID
		c := controlOf(t, h, tid)
		c.AskAt = h.now().Add(-time.Second)
		if _, err := h.store.ChangeControl(t.Context(), mid, store.ControlChange{State: c, Now: h.now()}); err != nil {
			t.Fatal(err)
		}
		h.tickControls(t.Context())
		if lanes, _ := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"等你"}) {
			t.Fatalf("does not ask: %v", lanes)
		}
		mac.drop()
		return h, mac, mbp, tid, mid, target
	}
	// A goal of his waits for him to confirm. A temporary mission made
	// only to queue the next turn closes after the answer. Both may look
	// like a reply before reconciliation has seen the end of the turn.
	for entry := range ownerEntries {
		for _, tc := range []struct {
			name        string
			ownGoal     bool
			phase, lane string
		}{
			{entry, true, "review", "已回复"},
			{"只排队/" + entry, false, "over", "刚完成"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h, mac, mbp, tid, mid, target := begin(t, entry, tc.ownGoal)
				if endsByItself(t.Context(), h, mid) == tc.ownGoal {
					t.Fatal("unexpected ownership of the waiting mission")
				}
				res, no := ask(t, h, entry, tid, words)
				if no != "" || !strings.Contains(res.StatusText, "mac 不在线，等它回来再发") {
					t.Fatalf("not kept: %q %+v", no, res)
				}
				wantWaiting(t, h, tid, "held", "mac 不在线，等它回来再发", words)
				lanes, it := placed(t, h, ofMission(mid))
				if !slices.Equal(lanes, []string{"正在做"}) || !strings.Contains(it.Detail, "已收到你的答复") || !strings.Contains(it.Detail, "mac 不在线") {
					t.Fatalf("%v %+v", lanes, it)
				}
				// What it waited for comes true meanwhile. His word stands.
				if err := h.store.ChangeMission(t.Context(), target, store.MissionChange{Action: "complete", Checked: &[]int{}, Revision: 1}); err != nil {
					t.Fatal(err)
				}
				setTestNow(h, h.now().Add(5*time.Minute))
				h.tickControls(t.Context())
				sendWaiting(t.Context(), h)
				mac.connect()
				sendWaiting(t.Context(), h)
				cmd := mac.dispatched(2)
				if cmd.ThreadID != tid || !strings.HasPrefix(cmd.UserPrompt, words) || !strings.Contains(cmd.UserPrompt, "这句话答复的是") {
					t.Fatalf("%+v", cmd)
				}
				h.tickControls(t.Context())
				mac.done(cmd)
				waitForCondition(t, 3*time.Second, func() bool {
					if !h.AtRest(t.Context(), tid) {
						return false
					}
					h.tickControls(t.Context())
					h.drainPendingMissions(t.Context())
					c := controlOf(t, h, tid)
					return c.Phase == "review" || c.Phase == "over"
				}, "the turn and its mission to settle")
				// A later sweep must not change the final lane or dispatch twice.
				h.tickControls(t.Context())
				h.drainPendingMissions(t.Context())
				mac.noMore(2)
				mbp.none(t)
				if lanes, item := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{tc.lane}) || item.Verified {
					t.Fatalf("want %s without independent verification, got %v %+v", tc.lane, lanes, item)
				}
				if c := controlOf(t, h, tid); c.Phase != tc.phase || c.WaitID != "" {
					t.Fatalf("unexpected final control %+v", c)
				}
			})
		}
	}
	t.Run("撤回了就还在问", func(t *testing.T) {
		h, _, _, tid, mid, _ := begin(t, "本机", false)
		if _, no := ask(t, h, "本机", tid, words); no != "" {
			t.Fatal(no)
		}
		list := wantWaiting(t, h, tid, "held", "", words)
		if w := webCall(t, h, "DELETE", "/api/v1/followups/"+list[0].ID, nil, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"等你"}) || it.WaitID == "" {
			t.Fatalf("%v %+v", lanes, it)
		}
	})
}

// So is what the owner wants next, written on the page of a goal that has nothing
// more to do by itself.
func TestTheNextStepWaitsForItsDevice(t *testing.T) {
	const words = "把第三节补上"
	h, mac, mbp := twoDesks(t, hasDirs())
	res, no := ask(t, h, "本机", "", "接口文档你来写完")
	if no != "" {
		t.Fatal(no)
	}
	cmd := mac.dispatched(1)
	asks(t, h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "写完接口文档"})
	mac.done(cmd)
	rests := func() {
		t.Helper()
		waitForCondition(t, 3*time.Second, func() bool { return h.AtRest(t.Context(), res.ThreadID) }, "the turn to end")
		h.tickControls(t.Context())
	}
	rests()
	mid := mustThread(t, h, res.ThreadID).MissionID
	if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"已回复"}) {
		t.Fatalf("%v %+v", lanes, it)
	}
	mac.drop()
	seen := controlOf(t, h, res.ThreadID).Generation
	for range 2 { // the first time he did not hear that it was taken
		w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/answer", map[string]any{"generation": seen, "instruction": words}, viaDomain)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "已记下这条指令。") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	wantWaiting(t, h, res.ThreadID, "held", "mac 不在线，等它回来再发", words)
	if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"正在做"}) || !strings.Contains(it.Detail, "已收到你的答复") {
		t.Fatalf("%v %+v", lanes, it)
	}
	mac.connect()
	sendWaiting(t.Context(), h)
	if cmd = mac.dispatched(2); cmd.ThreadID != res.ThreadID || !strings.HasPrefix(cmd.UserPrompt, words) {
		t.Fatalf("%+v", cmd)
	}
	mac.done(cmd)
	rests()
	mac.noMore(2)
	mbp.none(t)
}

func TestNoDeviceIsLeftForPlainWords(t *testing.T) {
	for name := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac, mbp := twoDesks(t)
			mac.drop()
			mbp.drop()
			if got := toldNo(t, h, name, "", "把日志采样率调低"); !strings.Contains(got, "mac 不在线。等它连上后再发一次") {
				t.Fatal(got)
			}
			if n := threadCount(t, h); n != 0 {
				t.Fatalf("%d conversations", n)
			}
		})
	}
}

// The device that is left cannot do it. The owner has to know that another one
// was meant to.
func TestTheOtherDeviceCannotDoItEither(t *testing.T) {
	for name := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, mac, _ := twoDesks(t, func(d *stopDevice, _ *domain.Node) { d.runs = []domain.HarnessKind{domain.HarnessPi} })
			mac.drop()
			if got := toldNo(t, h, name, "", "把日志采样率调低"); !strings.Contains(got, "mac 不在线，别的在线设备也做不了。等它连上后再发一次") {
				t.Fatal(got)
			}
		})
	}
}

// The device of the project is away and lacks the label too, so to wait for it would
// lead nowhere. Only one that has it is waited for.
func TestALabelTheFirstDeviceLacksIsNotWaitedFor(t *testing.T) {
	for name, tc := range map[string]struct {
		label, want string
	}{
		"只有 air 有，它也不在线": {"yes", "带「gpu=yes」标签的 air 不在线。等它连上后再发一次"},
		"谁都没有":           {"no", "没有带「gpu=no」标签的设备"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, _ := twoDesks(t)
			newStopDevice(t, h, "air", func(_ *stopDevice, n *domain.Node) { n.Labels = map[string]string{"gpu": "yes"} }).drop()
			mac.drop()
			if got := refusedAt(t, h, map[string]any{"prompt": "跑一下评测", "tier": "workhorse", "labels": map[string]string{"gpu": tc.label}}); !strings.Contains(got, tc.want) {
				t.Error(got)
			}
		})
	}
}

// What is missing is said of all devices, not of the one that comes first. It is
// away only if that is all that is wrong with it.
func TestWhatIsMissingOfAllDevices(t *testing.T) {
	gpu := map[string]any{"labels": map[string]string{"gpu": "yes"}}
	codex := map[string]any{"harness": "codex"}
	const (
		airIsAway = "带「gpu=yes」标签的 air 不在线。等它连上后再发一次"
		signIn    = "air 上的 Codex 还没有登录。登录后再发一次"
	)
	for name, tc := range map[string]struct {
		asked      map[string]any
		with       func(*stopDevice, *domain.Node)
		auth       bool
		airIn, mac bool // which of them are there
		want       string
	}{
		"标签只有 air 有，它不在线，mac 在":       {asked: gpu, with: gpuLabel, mac: true, want: airIsAway},
		"标签只有 air 有，它和 mac 都不在线":      {asked: gpu, with: gpuLabel, want: airIsAway},
		"谁都没有这个标签，mac 不在线":            {asked: gpu, airIn: true, want: "没有带「gpu=yes」标签的设备"},
		"只有 air 装了 Codex，没登录，mac 在":   {asked: codex, with: onlyCodex, auth: true, airIn: true, mac: true, want: signIn},
		"只有 air 装了 Codex，没登录，mac 不在线": {asked: codex, with: onlyCodex, auth: true, airIn: true, want: signIn},
		"只有 air 装了 Codex，它不在线，mac 在":  {asked: codex, with: onlyCodex, mac: true, want: "air 不在线，别的在线设备也做不了。等它连上后再发一次"},
	} {
		t.Run(name, func(t *testing.T) {
			for entry, via := range map[string]func(*http.Request){"本机": viaLocal, "域名": viaDomain} {
				h, mac, _ := twoDesks(t)
				air := newStopDevice(t, h, "air", func(d *stopDevice, n *domain.Node) {
					if tc.with != nil {
						tc.with(d, n)
					}
				})
				if tc.auth {
					n, err := h.store.GetNode(t.Context(), air.id)
					n.Harnesses = []domain.NodeHarness{{NodeID: air.id, Harness: domain.HarnessCodex, Status: "needs_auth"}}
					if err != nil || h.store.UpsertNode(t.Context(), n) != nil {
						t.Fatal(err)
					}
				}
				if !tc.airIn {
					air.drop()
				}
				if !tc.mac {
					mac.drop()
				}
				body := map[string]any{"prompt": "跑一下评测", "tier": "workhorse"}
				maps.Copy(body, tc.asked)
				if w := webCall(t, h, "POST", "/api/v1/chat/send", body, via); w.Code < 400 || !strings.Contains(w.Body.String(), tc.want) {
					t.Errorf("%s: %d %s", entry, w.Code, w.Body)
				}
				if n := threadCount(t, h); n != 0 {
					t.Errorf("%s: %d conversations", entry, n)
				}
			}
		})
	}
}

func gpuLabel(_ *stopDevice, n *domain.Node) { n.Labels = map[string]string{"gpu": "yes"} }

func onlyCodex(d *stopDevice, _ *domain.Node) { d.runs = []domain.HarnessKind{domain.HarnessCodex} }

// What others say never went to the default project, so nothing changes there.
func TestNobodyElseReadsOfTheDefaultProject(t *testing.T) {
	h, mac, mbp := twoDesks(t)
	mbp.answersOthers(repeats)
	mac.drop()
	ask, q := inGroup(t, h, "ou_colleague", "看下构建")
	if given, _ := json.Marshal(q); ask.State != domain.AskAnswered || strings.Contains(string(given), "app") {
		t.Fatalf("%+v %s", ask, given)
	}
	if said := openThread(t, h, ask.ThreadID).said(); strings.Contains(said, "app") {
		t.Fatal(said)
	}
}

func TestAwayFromTheDefaultProjectInEnglish(t *testing.T) {
	t.Cleanup(func() { say.Use("") })
	h, mac, mbp := twoDesks(t)
	mac.drop()
	say.Use("en")
	res := atHome(t, h, "Lower the sampling rate", nil)
	mbp.dispatched(1)
	if want := "mac is offline, so this conversation runs on mbp, outside the directory of the project “app” and without the independent check."; res.Notice != want {
		t.Fatal(res.Notice)
	}
}

// A conversation whose device is away goes on with one that can do the work, and
// Alex says so. It waits only for what is nowhere else.
func TestAConversationDoesNotWaitForADeviceThatIsAway(t *testing.T) {
	h, mac, far := twoDevices(t)
	sharedCheckout(t, h, mac, far, "/work/both")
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
	if said := openThread(t, h, big.ThreadID).said(); !strings.Contains(said, "macbook-pro 不在线，改在 mac 上接着做") || strings.Contains(said+cmd.LedgerBlock, stay) {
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
			sharedCheckout(t, h, mac, far, "/work/both")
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
			select {
			case res := <-sent:
				if res.ThreadID != first.ThreadID || res.NodeName != deviceName(on.id) {
					t.Fatalf("%+v", res)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the return window has elapsed; another wait for this same message is not allowed")
			}
			on.dispatched(turn)
			for len(changes) > 0 {
				if c := <-changes; c.Type == "send.waiting" {
					t.Fatal("one message announced more than one wait")
				}
			}
			on.noMore(turn)
			if back {
				mac.none(t)
			} else {
				far.noMore(1)
			}
		})
	}
}

// The loop that starts what is due also expires approvals and goes on with goals.
// A task that names a device waits for that one, and any other begins elsewhere.
func TestAScheduleDoesNotHoldTheLoopForADevice(t *testing.T) {
	for named, started := range map[string]int{"": 1, "macbook-pro": 0} {
		h, mac, far := twoDevices(t)
		h.startedAt = time.Now().Add(-time.Minute)
		mac.drop() // so that the first run is on the other one
		tr, code, said := schedule(t, h, "POST", "", domain.Trigger{Name: "列大文件", Kind: "interval", ScheduleExpr: "1h", Prompt: "列出最大的几个文件", TargetNode: named, Mode: "enqueue", Enabled: true})
		if code != http.StatusOK {
			t.Fatal(code, said)
		}
		due, _, err := h.FireTriggerByID(t.Context(), tr.ID)
		if err != nil {
			t.Fatal(err)
		}
		far.rest(1)
		mac.connect()
		due.NextRunAt = h.now()
		if err := h.store.UpdateTrigger(t.Context(), due); err != nil {
			t.Fatal(err)
		}
		far.drop()
		began := time.Now()
		if n := h.TickTriggers(t.Context()); n != started || time.Since(began) > 10*time.Second {
			t.Fatalf("%q: started %d after %s", named, n, time.Since(began))
		}
		if started == 0 {
			mac.none(t)
			continue
		}
		mac.dispatched(1)
	}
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
