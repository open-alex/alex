package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// aCheckout is the hosted checkout of a test: what is committed there, and how its
// files are. Trees are named by a letter.
type aCheckout struct{ head, committed, now string }

var checkouts sync.Map // by store, so that it outlives a restart

func checkoutOf(h *Hub, now string) *aCheckout {
	c, _ := checkouts.LoadOrStore(h.store, &aCheckout{"a", now, now})
	return c.(*aCheckout)
}

// seenBy is what a device says at the end of a turn, by the rules of the real
// one: a turn that begins over files that are not committed says so.
func seenBy(h *Hub, before, after string) protocol.ProjectReport {
	c := checkoutOf(h, before)
	c.now = after
	lies := func(is bool) []string {
		if is {
			return []string{"login.go"}
		}
		return nil
	}
	return protocol.ProjectReport{
		Change: &protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: c.head, Before: before, After: after, DirtyStart: before != c.committed},
		Files:  &protocol.ProjectFiles{Head: c.head, Branch: "main", Found: lies(before != c.committed), Made: lies(before != after), Left: lies(after != c.committed)},
	}
}

// unchanged is what it says of a turn that touched nothing.
func unchanged(h *Hub, cmd protocol.DispatchCommandParams) protocol.ProjectReport {
	if cmd.ObserveRepo != hostedRepo {
		return protocol.ProjectReport{}
	}
	now := checkoutOf(h, "b").now
	return seenBy(h, now, now)
}

// edited ends a turn that edited the hosted checkout, with its files before and after.
func edited(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams, before, after string) {
	t.Helper()
	if cmd.ObserveRepo != hostedRepo {
		t.Fatalf("nobody looks at what this turn changes: %q", cmd.ObserveRepo)
	}
	if now := checkoutOf(h, before).now; now != before {
		t.Fatalf("this turn begins with the files as they are at %q, not %q", now, before)
	}
	r := seenBy(h, before, after)
	finishWith(t, h, cmd, map[string]any{"project_change": r.Change, "project_files": r.Files})
}

// goalReached is a goal of the owner's with one change checked and committed.
func goalReached(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, tell sayFunc, more map[string]any) (domain.ThreadID, domain.MissionID) {
	t.Helper()
	tid := tell(t, h, "", "登录页你盯到上线").ThreadID
	cmd := nextDispatch(t, cmds)
	args := map[string]any{"action": "goal", "hold": true, "goal": "登录页上线"}
	for k, v := range more {
		args[k] = v
	}
	mid := domain.MissionID(asks(t, h, cmd, args)["mission_id"].(string))
	edited(t, h, cmd, "b", "c")
	passes(t, h, mid)
	waitsForWord(t, h, mid, "只做完一步")
	return tid, mid
}

const committed = "检查通过，已提交到 TestNode 的 main，没有推送（login.go）"

// waitsForWord wants a goal to wait for the owner's word, with what proves how
// far it got.
func waitsForWord(t *testing.T, h *Hub, mid domain.MissionID, when string) ProgressItem {
	t.Helper()
	lanes, it := placed(t, h, ofMission(mid))
	proven := 0
	for _, ev := range it.Evidence {
		if ev.Passed && !ev.Missing {
			proven++
		}
	}
	if !slices.Equal(lanes, []string{"等你"}) || it.Phase != "confirm" || !strings.Contains(it.Detail, committed) || it.Revision == 0 || proven != 2 {
		t.Fatalf("%s：栏=%v phase=%q detail=%q 证据=%d", when, lanes, it.Phase, it.Detail, proven)
	}
	return it
}

func confirms(t *testing.T, h *Hub, mid domain.MissionID, revision int) (int, string) {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/workspace", map[string]any{"revision": revision, "action": "complete", "checked": []int{}}, nil)
	return w.Code, strings.TrimSpace(w.Body.String())
}

func latestGoal(t *testing.T, h *Hub, mid domain.MissionID) (domain.Mission, domain.MissionRevision) {
	t.Helper()
	m, revs, err := h.store.GetMission(t.Context(), mid)
	if err != nil {
		t.Fatal(err)
	}
	return m, revs[len(revs)-1]
}

// Alex opens a thing of its own for a small change. What the owner then wants to
// see through is his goal, and is not over when that change is.
func TestAGoalSetAfterASmallChangeIsTheOwners(t *testing.T) {
	const goal = "登录页上线：接口、文档、部署"
	set := func(t *testing.T, h *Hub, tell sayFunc, cmds <-chan protocol.DispatchCommandParams, tid domain.ThreadID) protocol.DispatchCommandParams {
		tell(t, h, tid, "接下来把登录页整个做上线，你盯着：接口、文档、部署")
		cmd := nextDispatch(t, cmds)
		out := asks(t, h, cmd, map[string]any{"action": "goal", "hold": true, "goal": goal, "milestones": []string{"文档写好"}})
		if !strings.Contains(out["receipt"].(string), "已接手目标「"+goal+"」") {
			t.Fatalf("not taken on: %v", out["receipt"])
		}
		return cmd
	}
	isTheirs := func(t *testing.T, h *Hub, tid domain.ThreadID, after string) {
		t.Helper()
		mid := mustThread(t, h, tid).MissionID
		m, rev := latestGoal(t, h, mid)
		if m.Title != goal || rev.Goal != goal || rev.AuthorID != "owner" || !slices.Equal(rev.Milestones, []string{"文档写好"}) {
			t.Fatalf("not what the owner wants: %+v %+v", m, rev)
		}
		c := controlOf(t, h, tid)
		if c.Phase != "checking" || c.Job == nil || c.Job.Change.After != after || c.Job.Change.DirtyStart || c.Asked {
			t.Fatalf("what was made is not checked: %+v %+v", c, c.Job)
		}
		passes(t, h, mid)
		if m, _ = latestGoal(t, h, mid); m.Status != domain.MissionActive {
			t.Fatalf("closed without the owner: %s", m.Status)
		}
		waitsForWord(t, h, mid, "第一步做完")
	}
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			t.Run("小修还在检查", func(t *testing.T) {
				h, cmds := ownerSite(t)
				tid := tell(t, h, "", "README 里有个错别字，改一下").ThreadID
				edited(t, h, nextDispatch(t, cmds), "b", "c")
				edited(t, h, set(t, h, tell, cmds, tid), "c", "d")
				isTheirs(t, h, tid, "d")
			})
			t.Run("定目标的那一轮没再改", func(t *testing.T) {
				h, cmds := ownerSite(t)
				tid := tell(t, h, "", "README 里有个错别字，改一下").ThreadID
				edited(t, h, nextDispatch(t, cmds), "b", "c")
				edited(t, h, set(t, h, tell, cmds, tid), "c", "c")
				isTheirs(t, h, tid, "c")
			})
			t.Run("小修没通过检查", func(t *testing.T) {
				h, cmds := ownerSite(t)
				tid, c := failsForGood(t, h, cmds, tell)
				edited(t, h, set(t, h, tell, cmds, tid), c.Job.Change.After, "e")
				isTheirs(t, h, tid, "e")
			})
			t.Run("小修已经做完", func(t *testing.T) {
				h, cmds := ownerSite(t)
				tid := tell(t, h, "", "README 里有个错别字，改一下").ThreadID
				edited(t, h, nextDispatch(t, cmds), "b", "c")
				small := mustThread(t, h, tid).MissionID
				passes(t, h, small)
				cmd := set(t, h, tell, cmds, tid)
				if mustThread(t, h, tid).MissionID == small {
					t.Fatal("reopened what was done")
				}
				edited(t, h, cmd, "c", "d")
				isTheirs(t, h, tid, "d")
			})
		})
	}
}

// A question, or a turn that leads nowhere, changes nothing about how far a goal
// got. It goes on waiting for the owner's word with the same proof.
func TestAQuestionLeavesAGoalWaitingForItsWord(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid, mid := goalReached(t, h, cmds, tell, nil)
			before := waitsForWord(t, h, mid, "问之前")
			for i, end := range []func(protocol.DispatchCommandParams){
				func(cmd protocol.DispatchCommandParams) { finishReply(t, h, cmd) },
				func(cmd protocol.DispatchCommandParams) { edited(t, h, cmd, "c", "c") },
			} {
				tell(t, h, tid, "改了哪些文件？")
				cmd := nextDispatch(t, cmds)
				if lanes, _ := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"正在做"}) {
					t.Fatalf("while it answers: %v", lanes)
				}
				end(cmd)
				h.tickControls(t.Context())
				after := waitsForWord(t, h, mid, fmt.Sprintf("第 %d 次问完", i+1))
				if after.Detail != before.Detail || fmt.Sprint(after.Evidence) != fmt.Sprint(before.Evidence) {
					t.Fatalf("%+v\nwas\n%+v", after, before)
				}
			}
			if code, body := confirms(t, h, mid, before.Revision); code != 200 {
				t.Fatalf("%d %s", code, body)
			}
			if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"刚完成"}) || !it.Verified || it.Detail != "你已确认做完 · "+committed {
				t.Fatalf("%v %+v", lanes, it)
			}
		})
	}
	for name, ask := range map[string]func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, tid domain.ThreadID, mid domain.MissionID){
		"只读": func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, tid domain.ThreadID, _ domain.MissionID) {
			tell(t, h, tid, "改了哪些文件？", map[string]any{"permission_mode": "plan"})
			finishReply(t, h, nextDispatch(t, cmds))
		},
		"在事项页直接干预": func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, _ domain.ThreadID, mid domain.MissionID) {
			_, it := placed(t, h, ofMission(mid))
			if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/answer", map[string]any{"generation": it.Generation, "instruction": "说说改了哪些文件"}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			finishReply(t, h, nextDispatch(t, cmds))
		},
		"在另一个对话": func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, _ domain.ThreadID, mid domain.MissionID) {
			if w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "登录页用的哪个接口？", "mission_id": mid, "external_chat_id": "second"}, nil); w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			finishReply(t, h, nextDispatch(t, cmds))
		},
		"等过一个条件": func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, tid domain.ThreadID, mid domain.MissionID) {
			tell(t, h, tid, "五分钟后看一眼日志", nil)
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 300, "then": "看一眼日志", "answer_only": true})
			finishReply(t, h, cmd)
			h.tickControls(t.Context())
			if lanes, _ := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"等条件"}) {
				t.Fatalf("waiting: %v", lanes)
			}
			setTestNow(h, h.now().Add(6*time.Minute))
			h.tickControls(t.Context())
			finishReply(t, h, nextDispatch(t, cmds))
		},
		"登记了等待又取消": func(t *testing.T, h *Hub, cmds <-chan protocol.DispatchCommandParams, tid domain.ThreadID, _ domain.MissionID) {
			tell(t, h, tid, "五分钟后看一眼日志", nil)
			cmd := nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 300, "then": "看一眼日志"})
			finishReply(t, h, cmd)
			tell(t, h, tid, "不用看了", nil)
			cmd = nextDispatch(t, cmds)
			asks(t, h, cmd, map[string]any{"action": "cancel_wait"})
			finishReply(t, h, cmd)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid, mid := goalReached(t, h, cmds, ownerEntries["本机"], nil)
			ask(t, h, cmds, tid, mid)
			h.tickControls(t.Context())
			waitsForWord(t, h, mid, name)
		})
	}
}

// Another change undoes it, and is proven anew.
func TestAnotherChangeIsCheckedAnew(t *testing.T) {
	h, cmds := ownerSite(t)
	tid, mid := goalReached(t, h, cmds, ownerEntries["本机"], nil)
	tell(t, h, tid, "再加一个找回密码", nil)
	edited(t, h, nextDispatch(t, cmds), "c", "d")
	if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"正在做"}) || it.Phase != "checking" {
		t.Fatalf("%v %+v", lanes, it)
	}
	h.recordProjectResult(t.Context(), mid, controlOf(t, h, tid), protocol.ProjectResult{Status: "review", Summary: "没有检查工具"})
	if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"等你"}) || it.Phase == "confirm" {
		t.Fatalf("%v %+v", lanes, it)
	}
	tell(t, h, tid, "为什么没过？", nil)
	finishReply(t, h, nextDispatch(t, cmds))
	h.tickControls(t.Context())
	if _, it := placed(t, h, ofMission(mid)); it.Phase == "confirm" {
		t.Fatalf("the change that was not checked is forgotten: %+v", it)
	}
}

// A turn that breaks off may have left files behind. What was checked before it
// still is, and the page says that these were not.
func TestAfterATurnBrokeOffTheProofStands(t *testing.T) {
	const left = "之后有一轮没能从头看到尾，它改过的文件没有检查"
	h, cmds := ownerSite(t)
	tid, mid := goalReached(t, h, cmds, ownerEntries["本机"], nil)
	tell(t, h, tid, "再加一个找回密码", nil)
	cmd := nextDispatch(t, cmds)
	mustStop(t, h, tid, "")
	fails(t, h, cmd, domain.ErrProtocol, "signal: killed")
	h.tickControls(t.Context())
	if it := waitsForWord(t, h, mid, "叫停之后"); !strings.Contains(it.Detail, left) {
		t.Fatalf("%q", it.Detail)
	}
	tell(t, h, tid, "接着做", nil)
	fails(t, h, nextDispatch(t, cmds), domain.ErrAPI5xx, "503")
	h.tickControls(t.Context())
	lanes, it := placed(t, h, ofMission(mid))
	if !slices.Equal(lanes, []string{"等你"}) || it.Phase != "failed" {
		t.Fatalf("the failure is hidden: %v %+v", lanes, it)
	}
	if w := webCall(t, h, "POST", "/api/v1/progress/seen", map[string]string{"message_id": it.Message}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if it = waitsForWord(t, h, mid, "看过失败之后"); !strings.Contains(it.Detail, left) {
		t.Fatalf("%q", it.Detail)
	}
}

var toConfirm = regexp.MustCompile(`confirm_done，generation 填 (gen_\w+)`)

// The owner may say that a goal is done instead of pressing the button. The model
// reads that from one sentence of his, and the record says which.
func TestTheOwnerSaysThatAGoalIsDone(t *testing.T) {
	const words = "登录页就到这里吧"
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid, mid := goalReached(t, h, cmds, tell, map[string]any{"milestones": []string{"能登录", "有文档"}})
			tell(t, h, tid, words)
			cmd := nextDispatch(t, cmds)
			told := toConfirm.FindStringSubmatch(cmd.LedgerBlock)
			if told == nil || !strings.Contains(cmd.LedgerBlock, committed) || !strings.Contains(cmd.LedgerBlock, "等本人确认") || !strings.Contains(cmd.LedgerBlock, strings.Repeat("a", 12)) {
				t.Fatalf("the model does not know: %s", cmd.LedgerBlock)
			}
			if report, _ := calls(t, h, cmd, "alex_mission_status", nil); !strings.Contains(fmt.Sprint(report["state"]), told[1]) {
				t.Fatalf("%v", report)
			}
			for _, wrong := range []string{"", "gen_wrong"} {
				if _, refused := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "confirm_done", "generation": wrong}); !strings.Contains(refused, "generation") {
					t.Fatalf("%q: %q", wrong, refused)
				}
			}
			out := asks(t, h, cmd, map[string]any{"action": "confirm_done", "generation": told[1]})
			if out["receipt"] != "" || !strings.Contains(fmt.Sprint(out["note"]), "还没有关") || missionStatus(t, h, mid) != domain.MissionActive {
				t.Fatalf("closed while its turn may still change files: %v", out)
			}
			finishReply(t, h, cmd)
			all := receipts(t, h, tid)
			receipt := all[len(all)-1]
			for _, want := range []string{"目标「登录页上线」已算做完", "你说「" + words + "」", committed, "能登录；有文档", "/missions/" + string(mid)} {
				if !strings.Contains(receipt, want) {
					t.Fatalf("no %q in %q", want, receipt)
				}
			}
			h.tickControls(t.Context())
			lanes, it := placed(t, h, ofMission(mid))
			if !slices.Equal(lanes, []string{"刚完成"}) || !it.Verified || it.Detail != "你说「"+words+"」，确认做完 · "+committed {
				t.Fatalf("%v %+v", lanes, it)
			}
			if !slices.Contains(receipts(t, h, tid), receipt) {
				t.Fatalf("not told: %q", receipts(t, h, tid))
			}
			// It can be opened again like any other.
			if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/workspace", map[string]any{"revision": 1, "action": "reopen"}, nil); w.Code != 200 || missionStatus(t, h, mid) != domain.MissionActive {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		})
	}
}

// Speaking again takes back only his word that it is done. What was checked and
// committed stays on record, also in the answer to whether it is, and he can call it
// done again.
func TestHisNextWordsKeepWhatWasCommitted(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			tid, mid := goalReached(t, h, cmds, tell, nil)
			for _, closed := range []bool{false, true} { // before he has called it done, and after
				if closed {
					if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/workspace", map[string]any{"revision": 1, "action": "complete", "checked": []int{}}, nil); w.Code != 200 {
						t.Fatal(w.Code, w.Body)
					}
				}
				tell(t, h, tid, "这件事做完了吗")
				cmd := nextDispatch(t, cmds)
				out, _ := calls(t, h, cmd, "alex_mission_status", nil)
				report := fmt.Sprint(out["report"])
				for _, want := range []string{committed, "独立检查 · 已满足", "分支集成 · 已满足"} {
					if !strings.Contains(report, want) {
						t.Errorf("closed %v: no %q in %s", closed, want, report)
					}
				}
				if strings.Contains(report, "没有独立检查记录") || strings.Contains(report, "已标记完成") != closed {
					t.Errorf("closed %v: %s", closed, report)
				}
				finishReply(t, h, cmd)
				waitsForWord(t, h, mid, "问过之后")
			}
			tell(t, h, tid, "嗯，做完了")
			cmd := nextDispatch(t, cmds)
			told := toConfirm.FindStringSubmatch(cmd.LedgerBlock)
			if told == nil {
				t.Fatalf("the model does not know: %s", cmd.LedgerBlock)
			}
			asks(t, h, cmd, map[string]any{"action": "confirm_done", "generation": told[1]})
			finishReply(t, h, cmd)
			if got := missionStatus(t, h, mid); got != domain.MissionCompleted {
				t.Errorf("he said that it is done: %s", got)
			}
		})
	}
}

// The model cannot come to that by itself, and not over a change that was made
// since he was told.
func TestOnlyTheOwnersWordCloses(t *testing.T) {
	h, cmds := ownerSite(t)
	tid, mid := goalReached(t, h, cmds, ownerEntries["本机"], nil)
	done := map[string]any{"action": "confirm_done", "generation": controlOf(t, h, tid).Generation}

	t.Run("到点自己接着做的一轮", func(t *testing.T) {
		tell(t, h, tid, "五分钟后看一眼日志", nil)
		cmd := nextDispatch(t, cmds)
		asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 300, "then": "看一眼日志"})
		if _, refused := calls(t, h, cmd, ownerRequestTool, done); refused == "" {
			t.Fatal("closed while it waits for something")
		}
		finishReply(t, h, cmd)
		setTestNow(h, h.now().Add(6*time.Minute))
		h.tickControls(t.Context())
		cmd = nextDispatch(t, cmds)
		if _, refused := calls(t, h, cmd, ownerRequestTool, done); !strings.Contains(refused, "只有本人") {
			t.Fatalf("%q", refused)
		}
		finishReply(t, h, cmd)
		h.tickControls(t.Context())
	})
	t.Run("又改过，还在检查", func(t *testing.T) {
		before := waitsForWord(t, h, mid, "看过日志")
		tell(t, h, tid, "再加一个找回密码", nil)
		edited(t, h, nextDispatch(t, cmds), "c", "d")
		tell(t, h, tid, "好了，就这样", nil)
		cmd := nextDispatch(t, cmds)
		if toConfirm.MatchString(cmd.LedgerBlock) {
			t.Fatalf("%s", cmd.LedgerBlock)
		}
		for _, generation := range []string{before.Generation, controlOf(t, h, tid).Generation} {
			if _, refused := calls(t, h, cmd, ownerRequestTool, map[string]any{"action": "confirm_done", "generation": generation}); refused == "" {
				t.Fatal("closed over a change nobody checked")
			}
		}
		finishReply(t, h, cmd)
		h.tickControls(t.Context())
		if c := controlOf(t, h, tid); c.Phase != "checking" || c.Job.Change.After != "d" {
			t.Fatalf("%+v", c)
		}
	})
}

// looked is the device having said what lies there now, which it does before a check
// that the owner wants.
func looked(t *testing.T, h *Hub, mid domain.MissionID) {
	t.Helper()
	c, err := h.store.Control(t.Context(), mid)
	if err != nil || !c.Uncommitted.Look {
		t.Fatalf("%v, nothing to look at: %+v", err, c)
	}
	c.Uncommitted.Look = false
	project, _, err := h.projectAt(t.Context(), c.Uncommitted.Node, c.Uncommitted.Change.Repository)
	if err == nil {
		h.checkNext(t.Context(), mid, &c, project)
		_, err = h.store.ChangeControl(t.Context(), mid, store.ControlChange{State: c, Now: h.now()})
	}
	if err != nil {
		t.Fatal(err)
	}
}

// What is still being checked or committed cannot be called done: the goal would
// close over files that then stay in the checkout for good.
func TestNothingIsDoneWhileAChangeIsUnderWay(t *testing.T) {
	h, cmds := ownerSite(t)
	tid, mid := goalReached(t, h, cmds, ownerEntries["域名"], nil)
	_, seen := placed(t, h, ofMission(mid)) // what an open page still shows
	refused := func(why string) {
		t.Helper()
		code, body := confirms(t, h, mid, seen.Revision)
		if code != http.StatusConflict || !strings.Contains(body, why) || missionStatus(t, h, mid) != domain.MissionActive {
			t.Fatalf("%d %q, want %q", code, body, why)
		}
		w := webCall(t, h, "GET", "/api/v1/missions/"+string(mid), nil, nil)
		var page struct {
			Delivery struct {
				Unfinished string `json:"unfinished"`
			} `json:"delivery"`
		}
		if json.Unmarshal(w.Body.Bytes(), &page) != nil || !strings.Contains(page.Delivery.Unfinished, why) {
			t.Fatalf("the page cannot tell: %s", w.Body)
		}
	}
	put := func(phase string) {
		t.Helper()
		c := controlOf(t, h, tid)
		c.Phase = phase
		if _, err := h.store.ChangeControl(t.Context(), mid, store.ControlChange{State: c, Now: h.now()}); err != nil {
			t.Fatal(err)
		}
	}
	tell(t, h, tid, "再加一个找回密码", nil)
	edited(t, h, nextDispatch(t, cmds), "c", "d")
	refused("正在检查")
	h.recordProjectResult(t.Context(), mid, controlOf(t, h, tid), protocol.ProjectResult{Status: "failed", Summary: "calculation mismatch"})
	finishReply(t, h, nextDispatch(t, cmds))
	put("repairing")
	refused("正在返修")
	put("queued")
	refused("还没开始做")
	put("review")
	tell(t, h, tid, "重新检查", nil)
	refused("正在检查")
	looked(t, h, mid)
	h.recordProjectResult(t.Context(), mid, controlOf(t, h, tid), protocol.ProjectResult{Status: "passed", Summary: "检查通过", Commit: strings.Repeat("a", 40), BinaryHash: strings.Repeat("b", 64)})
	refused("正在提交")
	passes(t, h, mid)
	waitsForWord(t, h, mid, "提交之后")
	if code, body := confirms(t, h, mid, seen.Revision); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
}

// noticesIn lists what Alex wrote for a conversation in Feishu by itself.
func noticesIn(t *testing.T, h *Hub, tid domain.ThreadID) (out []string) {
	t.Helper()
	for _, status := range []string{"pending", "sent"} {
		rows, err := h.store.ListOutbox(t.Context(), status)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			var p OutboxPayload
			if row.ThreadID == tid && strings.HasPrefix(row.IdempotencyKey, "feishu-check-") && json.Unmarshal([]byte(row.PayloadJSON), &p) == nil {
				out = append(out, p.Text)
			}
		}
	}
	return out
}

// toldIn lists what Alex says in a conversation by itself.
func toldIn(t *testing.T, h *Hub, tid domain.ThreadID) []string {
	t.Helper()
	return systemSays(t, h, tid, "hub-result")
}

func systemSays(t *testing.T, h *Hub, tid domain.ThreadID, sender string) (out []string) {
	t.Helper()
	for _, m := range messagesIn(t, h, tid) {
		if m.SenderType == "system" && m.SenderID == sender {
			out = append(out, m.Content)
		}
	}
	return out
}

// What came of a change is said where it was made, and in Feishu too if that is
// where the owner said it.
func TestTheConversationHearsWhatCameOfAChange(t *testing.T) {
	heard := func(t *testing.T, h *Hub, entry string, tid domain.ThreadID, want ...string) {
		t.Helper()
		if said := toldIn(t, h, tid); !slices.Equal(said, want) {
			t.Fatalf("in the conversation: %q, want %q", said, want)
		}
		if entry != "飞书" {
			want = nil
		}
		if got := noticesIn(t, h, tid); !slices.Equal(got, want) {
			t.Fatalf("in Feishu: %q, want %q", got, want)
		}
	}
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			t.Run("本人的目标", func(t *testing.T) {
				h, cmds := ownerSite(t)
				tid, mid := goalReached(t, h, cmds, tell, nil)
				want := committed + "。目标「登录页上线」是否做完由你确认，在这里说做完了，或者到[事项页](/missions/" + string(mid) + ")确认。"
				heard(t, h, name, tid, want)
				tell(t, h, tid, "改了哪些文件？")
				finishReply(t, h, nextDispatch(t, cmds))
				h.tickControls(t.Context())
				heard(t, h, name, tid, want) // once is enough
			})
			// There may have been more to the request than this one change.
			t.Run("没定目标的一处改动", func(t *testing.T) {
				h, cmds := ownerSite(t)
				tid := tell(t, h, "", "先修接口，再补文档，最后部署").ThreadID
				edited(t, h, nextDispatch(t, cmds), "b", "c")
				mid := mustThread(t, h, tid).MissionID
				passes(t, h, mid)
				if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"刚完成"}) || it.Detail != "这一处改动"+committed {
					t.Fatalf("%v %q", lanes, it.Detail)
				}
				if report, err := h.auditAnswer(t.Context(), mid); err != nil || !strings.HasPrefix(report, "**这一处改动检查通过") {
					t.Fatalf("%s %v", report, err)
				}
				heard(t, h, name, tid, "这一处改动"+committed+"。")
			})
			t.Run("检查没通过", func(t *testing.T) {
				h, cmds := ownerSite(t)
				tid, _ := failsForGood(t, h, cmds, tell)
				if got := toldIn(t, h, tid); len(got) != 1 || !strings.Contains(got[0], "独立检查尚未通过") || !strings.Contains(got[0], "在这里说一声") {
					t.Fatalf("%q", got)
				}
			})
			t.Run("没法检查", func(t *testing.T) {
				h, cmds := ownerSite(t)
				tid := tell(t, h, "", "把标题改短").ThreadID
				finishWith(t, h, nextDispatch(t, cmds), map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "b", After: "c", DirtyStart: true}})
				if got := toldIn(t, h, tid); len(got) != 1 || !strings.Contains(got[0], "本轮开始前已有未提交的文件") {
					t.Fatalf("%q", got)
				}
			})
		})
	}
}

// A goal that waits for something takes no change to be checked. What is made in
// its conversation in the meantime is checked and committed all the same, and
// the goal goes on waiting.
func TestAChangeWhileItsGoalWaits(t *testing.T) {
	begin := func(t *testing.T, tell sayFunc) (*Hub, <-chan protocol.DispatchCommandParams, domain.ThreadID, domain.MissionID) {
		h, cmds := ownerSite(t)
		tid := tell(t, h, "", "一小时后再看日志").ThreadID
		cmd := nextDispatch(t, cmds)
		asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3000, "then": "再看日志"})
		finishReply(t, h, cmd)
		h.tickControls(t.Context())
		return h, cmds, tid, mustThread(t, h, tid).MissionID
	}
	other := func(t *testing.T, h *Hub, goal domain.MissionID) (domain.MissionID, store.MissionControl) {
		t.Helper()
		all, err := h.store.Controls(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for mid, c := range all {
			if mid != goal && c.Job != nil {
				return mid, c
			}
		}
		t.Fatalf("the change is not checked: %+v", all)
		return "", store.MissionControl{}
	}
	stillWaits := func(t *testing.T, h *Hub, goal domain.MissionID) {
		t.Helper()
		if lanes, _ := placed(t, h, ofMission(goal)); !slices.Equal(lanes, []string{"等条件"}) {
			t.Fatalf("the goal: %v", lanes)
		}
	}
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds, tid, goal := begin(t, tell)
			tell(t, h, tid, "顺便把 README 的错别字改了")
			edited(t, h, nextDispatch(t, cmds), "b", "c")
			mid, c := other(t, h, goal)
			if c.Phase != "checking" || c.Job.Change.After != "c" || mustThread(t, h, tid).MissionID != goal {
				t.Fatalf("%+v", c)
			}
			if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"正在做"}) || it.Title != "顺便把 README 的错别字改了" || it.Thread != tid {
				t.Fatalf("%v %+v", lanes, it)
			}
			stillWaits(t, h, goal)
			passes(t, h, mid)
			if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"刚完成"}) || !it.Verified {
				t.Fatalf("%v %+v", lanes, it)
			}
			want := "「顺便把 README 的错别字改了」这一处改动" + committed + "。"
			if got := toldIn(t, h, tid); !slices.Equal(got, []string{want}) {
				t.Fatalf("not told: %q", got)
			}
			if got := noticesIn(t, h, tid); name == "飞书" && !slices.Equal(got, []string{want}) {
				t.Fatalf("not told in Feishu: %q", got)
			}
			stillWaits(t, h, goal)
			// Its time comes, and it goes on where it was.
			setTestNow(h, h.now().Add(51*time.Minute))
			h.tickControls(t.Context())
			if cmd := nextDispatch(t, cmds); cmd.ThreadID != tid || !strings.Contains(cmd.UserPrompt, "再看日志") {
				t.Fatalf("%+v", cmd)
			}
		})
	}
	t.Run("没通过检查，说一声就接着改", func(t *testing.T) {
		h, cmds, tid, goal := begin(t, ownerEntries["本机"])
		tell(t, h, tid, "顺便把 README 的错别字改了", nil)
		edited(t, h, nextDispatch(t, cmds), "b", "c")
		mid, c := other(t, h, goal)
		h.recordProjectResult(t.Context(), mid, c, protocol.ProjectResult{Status: "failed", Summary: wentWrong})
		if lanes, it := placed(t, h, ofMission(mid)); !slices.Equal(lanes, []string{"等你"}) || !strings.Contains(it.Detail, "尚未通过") {
			t.Fatalf("%v %+v", lanes, it)
		}
		if got := toldIn(t, h, tid); len(got) != 1 || !strings.Contains(got[0], "「顺便把 README 的错别字改了」独立检查尚未通过") {
			t.Fatalf("not told: %q", got)
		}
		stillWaits(t, h, goal)
		tell(t, h, tid, "接着修", nil)
		cmd := nextDispatch(t, cmds)
		if !strings.Contains(cmd.LedgerBlock, wentWrong) {
			t.Fatalf("the model does not know what went wrong: %s", cmd.LedgerBlock)
		}
		finishWith(t, h, cmd, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "c", After: "d", DirtyStart: true}})
		again, c := other(t, h, goal)
		if again != mid || c.Phase != "checking" || c.Job.Change.After != "d" || c.Job.Change.DirtyStart || c.Asked {
			t.Fatalf("%v %+v", again == mid, c)
		}
		passes(t, h, mid)
		if missionStatus(t, h, mid) != domain.MissionCompleted {
			t.Fatal("not committed")
		}
	})
	t.Run("没通过检查，在事项页接着改", func(t *testing.T) {
		h, cmds, tid, goal := begin(t, ownerEntries["本机"])
		tell(t, h, tid, "顺便把 README 的错别字改了", nil)
		edited(t, h, nextDispatch(t, cmds), "b", "c")
		mid, c := other(t, h, goal)
		h.recordProjectResult(t.Context(), mid, c, protocol.ProjectResult{Status: "failed", Summary: wentWrong})
		_, it := placed(t, h, ofMission(mid))
		if w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/answer", map[string]any{"generation": it.Generation, "instruction": "按失败的结果修"}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		cmd := nextDispatch(t, cmds)
		if cmd.ThreadID == tid || cmd.CWD != hostedRepo || !strings.Contains(cmd.LedgerBlock, wentWrong) {
			t.Fatalf("%+v", cmd)
		}
		finishWith(t, h, cmd, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "c", After: "d", DirtyStart: true}})
		passes(t, h, mid)
		if missionStatus(t, h, mid) != domain.MissionCompleted {
			t.Fatalf("%+v", controlOf(t, h, cmd.ThreadID))
		}
		stillWaits(t, h, goal)
	})
	t.Run("改完才登记等待", func(t *testing.T) {
		h, cmds := ownerSite(t)
		tid := ownerEntries["本机"](t, h, "", "把标题改短，一小时后再看日志").ThreadID
		cmd := nextDispatch(t, cmds)
		asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3000, "then": "再看日志"})
		edited(t, h, cmd, "b", "c")
		goal := mustThread(t, h, tid).MissionID
		mid, _ := other(t, h, goal)
		passes(t, h, mid)
		stillWaits(t, h, goal)
	})
	t.Run("上一处还在检查就登记等待", func(t *testing.T) {
		h, cmds := ownerSite(t)
		tid := ownerEntries["本机"](t, h, "", "把标题改短").ThreadID
		edited(t, h, nextDispatch(t, cmds), "b", "c")
		tell(t, h, tid, "一小时后再看日志", nil)
		cmd := nextDispatch(t, cmds)
		asks(t, h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 3000, "then": "再看日志"})
		edited(t, h, cmd, "c", "c")
		goal := mustThread(t, h, tid).MissionID
		mid, c := other(t, h, goal)
		if c.Job.Change.After != "c" {
			t.Fatalf("%+v", c.Job)
		}
		passes(t, h, mid)
		stillWaits(t, h, goal)
	})
	t.Run("取消等待后接着改", func(t *testing.T) {
		h, cmds, tid, goal := begin(t, ownerEntries["本机"])
		tell(t, h, tid, "不等了，直接把标题改短", nil)
		cmd := nextDispatch(t, cmds)
		asks(t, h, cmd, map[string]any{"action": "cancel_wait"})
		edited(t, h, cmd, "b", "c")
		if c := controlOf(t, h, tid); c.Phase != "checking" || c.Job.Change.After != "c" {
			t.Fatalf("not checked: %+v", c)
		}
		passes(t, h, goal)
		waitsForWord(t, h, goal, "改完")
	})
	t.Run("还在检查时到点", func(t *testing.T) {
		h, cmds, tid, goal := begin(t, ownerEntries["本机"])
		tell(t, h, tid, "顺便把 README 的错别字改了", nil)
		edited(t, h, nextDispatch(t, cmds), "b", "c")
		mid, _ := other(t, h, goal)
		setTestNow(h, h.now().Add(51*time.Minute))
		h.tickControls(t.Context())
		select {
		case cmd := <-cmds:
			t.Fatalf("goes on over files that are being checked: %+v", cmd)
		case <-time.After(200 * time.Millisecond):
		}
		passes(t, h, mid)
		h.tickControls(t.Context())
		if cmd := nextDispatch(t, cmds); cmd.ThreadID != tid {
			t.Fatalf("%+v", cmd)
		}
	})
}
