package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// What Alex goes on with by itself is still the owner's conversation. It keeps
// its memory and his instructions, but nobody took it for something he said.
func TestAWaitWakesUpInTheSameConversation(t *testing.T) {
	for name, tell := range ownerEntries {
		t.Run(name, func(t *testing.T) {
			h, cmds := ownerSite(t)
			if w := webCall(t, h, "PUT", "/api/v1/settings/instructions", map[string]any{"revision": 0, "markdown": "回答一律用中文", "on": true}, nil); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			res := tell(t, h, "", "先定下端口用 8080，两分钟后接着部署")
			first := nextDispatch(t, cmds)
			if _, refused := calls(t, h, first, "alex_extension_list", map[string]any{}); refused != "" {
				t.Fatalf("%s: %q", name, refused)
			}
			asks(t, h, first, map[string]any{"action": "wait", "until": "time", "seconds": 120, "then": "接着部署"})
			finishReply(t, h, first)
			setTestNow(h, h.now().Add(3*time.Minute))
			h.tickControls(t.Context())
			woken := nextDispatch(t, cmds)
			if woken.SessionID != first.SessionID || woken.ResumeRef != "native-"+string(first.SessionID) {
				t.Fatalf("woke up in %s resuming %q, not in %s", woken.SessionID, woken.ResumeRef, first.SessionID)
			}
			if !strings.Contains(first.PrefixBlock, "回答一律用中文") || woken.PrefixBlock != first.PrefixBlock {
				t.Fatalf("%q\nis not\n%q", woken.PrefixBlock, first.PrefixBlock)
			}
			// What he connected can send things out. Only he sends them.
			if _, refused := calls(t, h, woken, "alex_extension_list", map[string]any{}); refused == "" {
				t.Fatal("a step that nobody watches can use what he connected")
			}
			if turn, err := h.store.SpokenTurn(t.Context(), woken.SessionID); err != nil || turn.Entry != "" {
				t.Fatalf("taken for his word: %+v %v", turn, err)
			}
			finishReply(t, h, woken)
			// Nor does his next sentence there begin all over again.
			tell(t, h, res.ThreadID, "端口是多少")
			if next := nextDispatch(t, cmds); next.SessionID != first.SessionID {
				t.Fatalf("%s goes on in %s", first.SessionID, next.SessionID)
			}
		})
	}
}

// openDesk is the owner's Alex with one device and work that is left open there.
type openDesk struct {
	t    *testing.T
	h    *Hub
	mac  *stopDevice
	seen int                            // turns that reached the device and were looked at
	said protocol.DispatchCommandParams // the turn in which he named pieces
}

func newOpenDesk(t *testing.T) *openDesk {
	h, mac := ownerDesk(t)
	inSettings(t, h, "auto")
	setTestNow(h, time.Now())
	return &openDesk{t: t, h: h, mac: mac}
}

func (d *openDesk) next() protocol.DispatchCommandParams {
	d.t.Helper()
	d.seen++
	return d.mac.dispatched(d.seen)
}

func (d *openDesk) later(by time.Duration) {
	setTestNow(d.h, d.h.now().Add(by))
}

// carries lets Alex see to what was handed over and returns the next turn.
func (d *openDesk) carries() protocol.DispatchCommandParams {
	d.t.Helper()
	carryOn(d.t.Context(), d.h)
	return d.next()
}

// rests checks that Alex begins nothing, however often it looks.
func (d *openDesk) rests() {
	d.t.Helper()
	for range 3 {
		carryOn(d.t.Context(), d.h)
		d.h.tickControls(d.t.Context())
		d.h.drainPendingMissions(d.t.Context())
	}
	d.mac.noMore(d.seen)
}

func (d *openDesk) breaks(cmd protocol.DispatchCommandParams) {
	d.t.Helper()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	d.mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "exit 1"}))
}

func (d *openDesk) finishes(cmd protocol.DispatchCommandParams, text string) {
	d.t.Helper()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	d.mac.answers(cmd, text)
	d.h.tickControls(d.t.Context())
}

func (d *openDesk) asksApproval(cmd protocol.DispatchCommandParams) {
	d.t.Helper()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	d.mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"command_id": cmd.CommandID, "approval_id": domain.NewID("apr"), "payload": `{"command":"git push origin main"}`})
}

// broken is a conversation whose last turn failed, answered one that is a goal
// and only has an answer.
func (d *openDesk) broken(text string, more map[string]string) domain.ThreadID {
	d.t.Helper()
	id := chat(d.t, d.h, text, withCC(more)).ThreadID
	d.breaks(d.next())
	return id
}

func (d *openDesk) answered(text string, more map[string]string) domain.ThreadID {
	d.t.Helper()
	id := chat(d.t, d.h, text, withCC(more)).ThreadID
	cmd := d.next()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	asks(d.t, d.h, cmd, map[string]any{"action": "goal", "hold": true, "goal": text})
	d.finishes(cmd, "先看了一遍。")
	return id
}

func withCC(more map[string]string) map[string]string {
	out := map[string]string{"harness": "cc"}
	for k, v := range more {
		out[k] = v
	}
	return out
}

// handOver is the owner saying it, and the model doing what he said.
func (d *openDesk) handOver(id domain.ThreadID, tell sayFunc, args map[string]any) (domain.ThreadID, string) {
	d.t.Helper()
	id = tell(d.t, d.h, id, "没完成的都做掉").ThreadID
	cmd := d.next()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	if args == nil {
		args = map[string]any{}
	}
	args["action"] = "take_over"
	out := asks(d.t, d.h, cmd, args)
	d.finishes(cmd, "好，我一件件来。")
	return id, out["receipt"].(string)
}

type handedOver struct {
	State string `json:"state"`
	Note  string `json:"note"`
	Items []struct {
		Mission domain.MissionID `json:"mission_id"`
		Thread  domain.ThreadID  `json:"thread_id"`
		Title   string           `json:"title"`
		State   string           `json:"state"`
		Note    string           `json:"note"`
	} `json:"items"`
}

func (d *openDesk) list(id domain.ThreadID) handedOver {
	d.t.Helper()
	w := webCall(d.t, d.h, "GET", "/api/v1/threads/"+string(id), nil, viaDomain)
	var v struct {
		Handover handedOver `json:"handover"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		d.t.Fatal(w.Code, w.Body)
	}
	return v.Handover
}

// stands checks how the work called title is listed.
func (d *openDesk) stands(id domain.ThreadID, title, state, note string) {
	d.t.Helper()
	list := d.list(id)
	for _, it := range list.Items {
		if strings.Contains(it.Title, title) {
			if it.State != state || !strings.Contains(it.Note, note) {
				d.t.Fatalf("%q is %s, %q; want %s, %q", it.Title, it.State, it.Note, state, note)
			}
			return
		}
	}
	d.t.Fatalf("%q is not on the list: %+v", title, list)
}

// goesOnIn is where the page says that Alex goes through what was handed over.
func (d *openDesk) goesOnIn() domain.ThreadID {
	d.t.Helper()
	var p Progress
	if w := webCall(d.t, d.h, "GET", "/api/v1/progress", nil, viaDomain); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
		d.t.Fatal(w.Code, w.Body)
	}
	at := domain.ThreadID("")
	for _, it := range p.Doing {
		if it.Phase == "handover" {
			at = it.Thread
		}
	}
	if slices.ContainsFunc(p.Done, func(it ProgressItem) bool { return it.Thread == at }) {
		d.t.Fatalf("what goes on is also listed as done: %+v", p.Done)
	}
	summary, _ := d.h.progressSummary(d.t.Context(), true)
	for _, text := range []string{p.Summary, summary} {
		if strings.Contains(text, "正在接着做没完成的") != (at != "") {
			d.t.Fatalf("asked how things stand, Alex says\n%s", text)
		}
	}
	return at
}

func (d *openDesk) over(id domain.ThreadID) string {
	d.t.Helper()
	carryOn(d.t.Context(), d.h)
	if v := d.list(id); v.State != "ended" {
		d.t.Fatalf("not over: %+v", v)
	}
	list := receipts(d.t, d.h, id)
	return list[len(list)-1]
}

// Each piece of work gets one turn in its own conversation, and then it is the
// owner's again. Nothing is closed for him, and nothing gets a second turn.
func TestWhatIsHandedOverIsDoneOnceEach(t *testing.T) {
	for name, tell := range newEntries {
		t.Run(name, func(t *testing.T) {
			d := newOpenDesk(t)
			failed, replied := d.broken("整理值班手册", nil), d.answered("核对发布清单", nil)
			never := addMission(t, d.h, "写一页说明")

			id, said := d.handOver("", tell, nil)
			for _, want := range []string{"整理值班手册", "核对发布清单", "写一页说明", "3 件", "只做一轮"} {
				if !strings.Contains(said, want) {
					t.Fatalf("no %q in\n%s", want, said)
				}
			}
			first, second := d.carries(), d.next()
			if a, b := threadOf(t, d.h, first), threadOf(t, d.h, second); a != failed || b != replied {
				t.Fatalf("in %s and %s, not in %s and %s", a, b, failed, replied)
			}
			if !strings.Contains(first.UserPrompt, "整理值班手册") || !strings.Contains(first.UserPrompt, "只做这一轮") {
				t.Fatal(first.UserPrompt)
			}
			d.rests() // no more than two at a time
			if at := d.goesOnIn(); at != id {
				t.Fatalf("the page says that it goes on in %q", at)
			}
			d.stands(id, "整理值班手册", "doing", "")
			d.stands(id, "写一页说明", "queued", "")
			d.finishes(first, "手册整理好了。\n联系人要不要也核对？")
			third := d.carries()
			begun := threadOf(t, d.h, third)
			if o := originIn(t, d.h, begun); o.By != store.ByOwner.By || o.From != id {
				t.Fatalf("%+v", o)
			}
			d.finishes(second, "清单对过了。")
			d.breaks(third)

			receipt := d.over(id)
			if at := d.goesOnIn(); at != "" {
				t.Fatalf("the page says that it still goes on in %q", at)
			}
			for _, want := range []string{"做了一轮，等你看 · 2", "联系人要不要也核对？", "没做成 · 1", "写一页说明"} {
				if !strings.Contains(receipt, want) {
					t.Fatalf("no %q in\n%s", want, receipt)
				}
			}
			for _, tid := range []domain.ThreadID{failed, replied, begun} {
				if m, _, err := d.h.store.GetMission(t.Context(), mustThread(t, d.h, tid).MissionID); err != nil || m.Status != domain.MissionActive {
					t.Fatalf("%+v %v", m, err)
				}
			}
			if m := mustThread(t, d.h, begun).MissionID; m != never {
				t.Fatalf("worked for %s, not for %s", m, never)
			}
			d.later(24 * time.Hour)
			d.rests()
			if n := len(receipts(t, d.h, id)); n != 2 {
				t.Fatalf("%d receipts", n)
			}
		})
	}
}

func threadOf(t *testing.T, h *Hub, cmd protocol.DispatchCommandParams) domain.ThreadID {
	t.Helper()
	s, err := h.store.GetSession(t.Context(), cmd.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	return s.ThreadID
}

// What needs the owner's yes stops there and waits for him. The next piece does
// not wait with it, and nobody says that it was done.
func TestAHandoverStopsWhereTheOwnerDecides(t *testing.T) {
	d := newOpenDesk(t)
	d.broken("发布新版本", nil)
	d.broken("整理值班手册", nil)
	d.broken("核对发布清单", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	first, second := d.carries(), d.next()
	d.asksApproval(first)
	third := d.carries()
	d.stands(id, "发布新版本", "owner", "批准")
	if v := d.list(id); !strings.Contains(v.Note, "做过 0 件，正在做 2 件") { // it only waits for his yes
		t.Fatal(v.Note)
	}
	d.finishes(second, "好了。")
	d.finishes(third, "好了。")
	receipt := d.over(id)
	if !strings.Contains(receipt, "等你 · 1") || !strings.Contains(receipt, "做了一轮，等你看 · 2") {
		t.Fatal(receipt)
	}
	d.rests()
	if a, _ := d.h.store.ListApprovals(t.Context(), "pending"); len(a) != 1 {
		t.Fatalf("%+v", a)
	}
}

// Only what is stuck and nobody holds is taken up. The rest is listed as it is.
func TestAHandoverLeavesWhatIsNotItsOwn(t *testing.T) {
	d := newOpenDesk(t)
	ctx := t.Context()
	waits := chat(t, d.h, "等 CI 过了接着部署", withCC(nil)).ThreadID
	cmd := d.next()
	asks(t, d.h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 7200, "then": "接着部署"})
	d.finishes(cmd, "好。")
	chat(t, d.h, "清理旧分支", withCC(nil))
	d.asksApproval(d.next())
	stopped := chat(t, d.h, "搬迁数据", withCC(nil)).ThreadID
	cmd = d.next()
	asks(t, d.h, cmd, map[string]any{"action": "goal", "goal": "搬迁数据"})
	mustStop(t, d.h, stopped, "正在停止")
	d.mac.killed(cmd)
	d.h.tickControls(ctx)
	unknown := chat(t, d.h, "汇总反馈", withCC(nil)).ThreadID
	cmd = d.next()
	if err := d.h.store.UpdateSessionStatus(ctx, cmd.SessionID, domain.SessionOutcomeUnknown, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := d.h.store.UpdateThreadState(ctx, cmd.SessionID, domain.SlotReleased, "outcome_unknown"); err != nil {
		t.Fatal(err)
	}
	group := d.answered("群里问的事", nil)
	oc, err := d.h.store.UpsertChat(ctx, domain.Chat{Channel: "feishu", ExternalChatID: "oc_group", AgentID: mustThread(t, d.h, group).AgentID})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.h.store.SetChatTrustDomain(ctx, oc.ID, domain.ExternalTrustDomain("oc_group"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err = d.h.store.Writer().ExecContext(ctx, `UPDATE threads SET chat_id=? WHERE id=?`, oc.ID, group); err != nil {
		t.Fatal(err)
	}

	id, said := d.handOver("", newOnWeb(viaLocal), nil)
	if only := d.carries(); threadOf(t, d.h, only) != unknown {
		t.Fatal(only.UserPrompt)
	}
	d.rests()
	if strings.Contains(said, "群里问的事") {
		t.Fatal(said)
	}
	for _, title := range []string{"接着部署", "清理旧分支", "搬迁数据"} {
		d.stands(id, title, "left", "")
		if !strings.Contains(said, title) {
			t.Fatalf("no %q in\n%s", title, said)
		}
	}
	if c, err := d.h.store.Control(ctx, mustThread(t, d.h, waits).MissionID); err != nil || c.WaitID == "" {
		t.Fatalf("the wait is gone: %+v %v", c, err)
	}
}

// A failure he has read does not wait for him any more, and is still not done.
// What was only set up, or what he no longer waits for, is not begun for him.
func TestAHandoverKnowsWhatIsStillOpen(t *testing.T) {
	d := newOpenDesk(t)
	ctx := t.Context()
	chat(t, d.h, "搬迁数据", withCC(nil))
	cmd := d.next()
	asks(t, d.h, cmd, map[string]any{"action": "goal", "hold": true, "goal": "搬迁数据"})
	d.breaks(cmd)
	d.h.tickControls(ctx)
	if w := webCall(t, d.h, "POST", "/api/v1/progress/seen", map[string]string{"message_id": board(t, d.h).Owner[0].Message}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	quiet := chat(t, d.h, "等 CI 过了接着部署", withCC(nil)).ThreadID
	cmd = d.next()
	asks(t, d.h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 7200, "then": "接着部署"})
	d.finishes(cmd, "好。")
	tell(t, d.h, quiet, "不用等了", nil)
	cmd = d.next()
	asks(t, d.h, cmd, map[string]any{"action": "cancel_wait"})
	d.finishes(cmd, "好，不等了。")
	setUp := addMission(t, d.h, "支付项目")
	if _, err := d.h.store.Writer().ExecContext(ctx, `UPDATE missions SET ledger_json=json_set(ledger_json,'$.objective',?) WHERE id=?`, projectSetupGoal, setUp); err != nil {
		t.Fatal(err)
	}

	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	if step := d.carries(); !strings.Contains(step.UserPrompt, "搬迁数据") || !strings.Contains(step.UserPrompt, "中途断了") {
		t.Fatal(step.UserPrompt)
	}
	d.rests()
	d.stands(id, "接着部署", "left", "")
	d.stands(id, "支付项目", "left", "")
}

// Work in the same directory is done one after the other. While the owner is
// asked about one, what lies elsewhere goes on.
func TestAHandoverWorksInADirectoryOnce(t *testing.T) {
	d := newOpenDesk(t)
	desk := newStopDevice(t, d.h, "desk", func(s *stopDevice, _ *domain.Node) { s.dirs = []string{"/work/a", "/work/b"} })
	d.mac.drop()
	d.mac = desk
	a, b := map[string]string{"node": "desk", "cwd": "/work/a"}, map[string]string{"node": "desk", "cwd": "/work/b"}
	first, second, other := d.broken("改甲", a), d.broken("改乙", a), d.broken("改丙", b)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	one, two := d.carries(), d.next()
	if threadOf(t, d.h, one) != first || threadOf(t, d.h, two) != other {
		t.Fatalf("%q and %q at once", one.UserPrompt, two.UserPrompt)
	}
	d.finishes(two, "好了。")
	d.rests()
	d.finishes(one, "好了。")
	three := d.carries()
	if threadOf(t, d.h, three) != second {
		t.Fatal(three.UserPrompt)
	}
	d.finishes(three, "好了。")
	d.over(id)
}

// What he had written down for another time is done where he said it: on that device and in
// that directory, also if it belongs to no project that Alex commits for, and one after
// the other.
func TestWhatHeWroteDownIsDoneWhereHeSaidIt(t *testing.T) {
	const repo, other = "/work/calendar", "/work/notes"
	folder := func(path, id string) store.ProjectFolder {
		return store.ProjectFolder{NodeID: "nod_desk", Path: path, VCS: "git", RepositoryID: id}
	}
	for _, tc := range []struct {
		how     string
		folders []store.ProjectFolder
		pinned  bool // nothing but what he said leads there
	}{
		{"没有项目的目录", nil, true},
		{"没托管的项目", []store.ProjectFolder{folder(repo, "calendar")}, false},
		{"项目里的第二个仓库", []store.ProjectFolder{folder(other, "notes"), folder(repo, "calendar")}, true},
	} {
		t.Run(tc.how, func(t *testing.T) {
			d := newOpenDesk(t)
			mac := d.mac
			d.mac = newStopDevice(t, d.h, "desk", func(s *stopDevice, _ *domain.Node) { s.dirs, s.git = []string{repo, other}, true })
			project := ""
			if tc.folders != nil {
				var err error
				if project, err = d.h.store.SaveProject(t.Context(), store.Project{Name: "日历", Folders: tc.folders}); err != nil {
					t.Fatal(err)
				}
			}
			chat(t, d.h, "记三件事，先别开工", withCC(map[string]string{"node": "desk", "cwd": repo}))
			cmd := d.next()
			d.mac.works(cmd, "a")
			var noted []domain.MissionID
			for _, goal := range []string{"month 加 --json", "week 加 --csv", "day 加 --text"} {
				id := domain.MissionID(asks(t, d.h, cmd, map[string]any{"action": "later", "goal": goal})["mission_id"].(string))
				w, err := d.h.store.MissionWorkspace(t.Context(), id, 0)
				_, revs, e := d.h.store.GetMission(t.Context(), id)
				if err != nil || e != nil || w.ProjectID != project || (w.CWD == repo && w.Node == d.mac.id) != tc.pinned || (len(revs[0].Constraints) == 1) != tc.pinned {
					t.Fatalf("%+v %+v %v %v", w, revs, err, e)
				}
				noted = append(noted, id)
			}
			d.finishes(cmd, "记下了。")

			there := func(cmd protocol.DispatchCommandParams, goal string) {
				t.Helper()
				if cmd.CWD != repo || cmd.WorktreeMode != "none" || !strings.Contains(cmd.UserPrompt, goal) {
					t.Fatalf("%q in %q, %s", cmd.UserPrompt, cmd.CWD, cmd.WorktreeMode)
				}
			}
			// He can begin with one on its page, where he need not say it again either.
			if w := webCall(t, d.h, "POST", "/api/v1/missions/"+string(noted[2])+"/instruct", map[string]any{"request_id": "a", "instruction": "开始吧：day 加 --text", "tier": "default"}, viaDomain); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			begun := d.next()
			there(begun, "day 加 --text")
			d.finishes(begun, "加好了。")

			id, _ := d.handOver("", func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
				return chat(t, h, text, withCC(map[string]string{"node": "desk"}))
			}, nil)
			for _, goal := range []string{"day 加 --text", "month 加 --json"} {
				first := d.carries()
				there(first, goal)
				d.rests()
				d.stands(id, "week 加 --csv", "queued", "等同一目录里的另一件做完")
				d.finishes(first, "加好了。")
			}
			d.mac.drop()
			d.rests()
			if d.stands(id, "week 加 --csv", "queued", ""); mac.count(protocol.MethodDispatchCommand) != 0 {
				t.Fatal("it went to another device, which does not have the directory")
			}
			d.mac.connect()
			last := d.carries()
			there(last, "week 加 --csv")
			d.finishes(last, "加好了。")
			d.over(id)
		})
	}
}

// The owner can call the whole thing off, wherever he says so. What runs is
// stopped and nothing else begins, not even after a restart.
func TestAHandoverIsCalledOff(t *testing.T) {
	for _, how := range []string{"停止按钮", "/stop", "对模型说"} {
		t.Run(how, func(t *testing.T) {
			d := newOpenDesk(t)
			d.broken("整理值班手册", nil)
			d.broken("核对发布清单", nil)
			d.broken("写一页说明", nil)
			id, _ := d.handOver("", newOnWeb(viaDomain), nil)
			first, second := d.carries(), d.next()
			d.mac.works(first, "a")
			d.mac.works(second, "b")
			switch how {
			case "停止按钮":
				mustStop(t, d.h, id, "不再接着做")
			case "/stop":
				if res := sayInFeishu(t, d.h, "", "/stop"); !strings.Contains(res.StatusText, "不再接着做") {
					t.Fatalf("%+v", res)
				}
			case "对模型说":
				tell(t, d.h, id, "先别做了", nil)
				cmd := d.next()
				out := asks(t, d.h, cmd, map[string]any{"action": "cancel_wait"})
				if !strings.Contains(out["receipt"].(string), "不再接着做") {
					t.Fatal(out)
				}
				d.finishes(cmd, "停了。")
			}
			asked := []domain.SessionID{d.mac.stopped(1).SessionID, d.mac.stopped(2).SessionID}
			if !slices.Contains(asked, first.SessionID) || !slices.Contains(asked, second.SessionID) {
				t.Fatalf("stopped %v", asked)
			}
			d.rests()
			d.mac.killed(first)
			d.mac.killed(second)
			receipt := d.over(id)
			if !strings.Contains(receipt, "你叫停") || !strings.Contains(receipt, "停下了 · 2") || !strings.Contains(receipt, "写一页说明") {
				t.Fatal(receipt)
			}
			if _, err := d.h.RecoverMissionMailboxes(t.Context()); err != nil {
				t.Fatal(err)
			}
			d.later(time.Hour)
			d.rests()
		})
	}
}

// One of them can be taken out, before or while it is done. The others go on.
func TestOnePieceIsTakenOut(t *testing.T) {
	d := newOpenDesk(t)
	a, b := d.broken("整理值班手册", nil), d.broken("核对发布清单", nil)
	c := d.broken("写一页说明", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	first, second := d.carries(), d.next()
	drop := func(tid domain.ThreadID) {
		t.Helper()
		if w := webCall(t, d.h, "POST", "/api/v1/threads/"+string(id)+"/handover", map[string]any{"action": "drop", "thread_id": tid}, viaDomain); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	drop(c)
	d.mac.works(first, "a")
	mustStop(t, d.h, a, "正在停止") // in its own conversation
	d.mac.killed(first)
	d.rests()
	d.stands(id, "整理值班手册", "stopped", "")
	d.stands(id, "写一页说明", "left", "你说了不做")
	d.finishes(second, "好了。")
	if receipt := d.over(id); !strings.Contains(receipt, "停下了 · 1") || !strings.Contains(receipt, "没动 · 1") {
		t.Fatal(receipt)
	}
	_ = b
}

// A restart in between begins nothing a second time and forgets nothing.
func TestAHandoverOutlivesARestart(t *testing.T) {
	d := newOpenDesk(t)
	d.broken("整理值班手册", nil)
	d.broken("核对发布清单", nil)
	third := d.broken("写一页说明", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	first, second := d.carries(), d.next()
	d.mac.works(first, "a")
	d.mac.works(second, "b")
	before := d.list(id)
	now := d.h.now()
	d.mac.drop()
	d.h = restarted(t, d.h)
	setTestNow(d.h, now)
	d.mac.serve(d.h)
	d.mac.connect(first.SessionID, second.SessionID)
	d.rests()
	if after := d.list(id); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("%+v\nwas\n%+v", after, before)
	}
	d.finishes(first, "好了。")
	last := d.carries()
	if threadOf(t, d.h, last) != third {
		t.Fatal(last.UserPrompt)
	}
	d.finishes(second, "好了。")
	d.finishes(last, "好了。")
	if receipt := d.over(id); !strings.Contains(receipt, "做了一轮，等你看 · 3") {
		t.Fatal(receipt)
	}
}

// Said twice, in the same conversation or in another one, it is still one list,
// and what is under way is not begun again.
func TestSayingItTwiceBeginsNothingTwice(t *testing.T) {
	for _, same := range []bool{true, false} {
		t.Run(fmt.Sprint("same conversation ", same), func(t *testing.T) {
			d := newOpenDesk(t)
			d.broken("整理值班手册", nil)
			d.broken("核对发布清单", nil)
			id, _ := d.handOver("", newOnWeb(viaDomain), nil)
			first, second := d.carries(), d.next()
			d.broken("写一页说明", nil)
			again := domain.ThreadID("")
			if same {
				again = id
			}
			id2, said := d.handOver(again, newOnWeb(viaLocal), nil)
			if same != (id == id2) || !strings.Contains(said, "写一页说明") {
				t.Fatalf("%s %s %s", id, id2, said)
			}
			d.rests()
			if !same {
				if v := d.list(id); v.State != "moved" || len(v.Items) != 0 {
					t.Fatalf("%+v", v)
				}
			}
			d.finishes(first, "好了。")
			last := d.carries()
			if !strings.Contains(last.UserPrompt, "写一页说明") {
				t.Fatal(last.UserPrompt)
			}
			d.finishes(second, "好了。")
			d.finishes(last, "好了。")
			if receipt := d.over(id2); !strings.Contains(receipt, "做了一轮，等你看 · 3") {
				t.Fatal(receipt)
			}
			// Once more, and there is nothing Alex may do before he has looked.
			id3, _ := d.handOver("", newOnWeb(viaDomain), nil)
			d.rests()
			d.stands(id3, "整理值班手册", "left", "还没看")
		})
	}
}

// Said again while the last piece ends, the sentence is taken up after the receipt
// is written. He had not read that, so what failed does not get another turn.
func TestASentenceOlderThanTheReceiptBeginsNothing(t *testing.T) {
	d := newOpenDesk(t)
	d.broken("整理值班手册", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	step := d.carries()
	again := tell(t, d.h, "", "没完成的都做掉", nil).ThreadID
	asked := d.next()
	d.mac.works(asked, "b")
	d.breaks(step)
	d.over(id)
	if out := asks(t, d.h, asked, map[string]any{"action": "take_over"}); !strings.Contains(out["receipt"].(string), "没有再做第二遍") {
		t.Fatal(out)
	}
	d.finishes(asked, "已经过完一遍了。")
	d.rests()
	if v := d.list(again); v.State != "" {
		t.Fatalf("%+v", v)
	}
	// Now that it is there, he can ask for another one.
	d.handOver("", newOnWeb(viaDomain), nil)
	d.breaks(d.carries())
}

// While he is being answered where he handed the work over, he may be calling it
// off, so nothing begins before the answer is there.
func TestNothingBeginsWhileHeIsAnswered(t *testing.T) {
	d := newOpenDesk(t)
	for _, title := range []string{"整理值班手册", "核对发布清单", "写一页说明"} {
		d.broken(title, nil)
	}
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	first := d.carries()
	d.next()
	tell(t, d.h, id, "先等一下，我想想", nil)
	asked := d.next()
	d.mac.works(asked, "a")
	d.finishes(first, "好了。")
	d.rests()
	d.finishes(asked, "好，那我接着往下做。")
	if last := d.carries(); !strings.Contains(last.UserPrompt, "写一页说明") {
		t.Fatal(last.UserPrompt)
	}
}

// As soon as the owner speaks in one of the conversations, it is his.
func TestTheOwnersWordTakesOnePieceBack(t *testing.T) {
	d := newOpenDesk(t)
	d.broken("整理值班手册", nil)
	d.broken("核对发布清单", nil)
	mine := d.broken("写一页说明", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	first, second := d.carries(), d.next()
	tell(t, d.h, mine, "这件改成两页", nil)
	his := d.next()
	d.finishes(first, "好了。")
	d.finishes(second, "好了。")
	d.rests()
	d.finishes(his, "改成两页了。")
	d.rests()
	// What Alex never began does not count as gone on with.
	if receipt := d.over(id); !strings.Contains(receipt, "你自己接着做 · 1") || !strings.Contains(receipt, "接着做了 2 件") {
		t.Fatal(receipt)
	}
}

// What has lain about for long may not be meant. Alex asks once, for all of it,
// how far back to go, and leaves it alone until he hears.
func TestOldWorkIsAskedAboutOnce(t *testing.T) {
	for _, how := range []string{"说", "点"} {
		t.Run(how, func(t *testing.T) { oldWorkIsAskedAboutOnce(t, how == "点") })
	}
}

func oldWorkIsAskedAboutOnce(t *testing.T, taps bool) {
	d := newOpenDesk(t)
	d.ages(d.broken("很久以前的手册", nil))
	d.ages(d.broken("很久以前的清单", nil))
	d.broken("昨天的说明", nil)
	id, said := d.handOver("", newOnWeb(viaDomain), nil)
	if strings.Count(said, "多久") != 1 || !strings.Contains(said, "很久以前的手册") || !strings.Contains(said, "很久以前的清单") {
		t.Fatal(said)
	}
	only := d.carries()
	if !strings.Contains(only.UserPrompt, "昨天的说明") {
		t.Fatal(only.UserPrompt)
	}
	d.rests()
	d.finishes(only, "好了。")
	d.stands(id, "很久以前的手册", "ask", "")
	if receipt := d.over(id); !strings.Contains(receipt, "很久以前的手册") {
		t.Fatal(receipt)
	}
	if taps {
		d.presses(id, map[string]any{"action": "take", "days": 31})
	} else {
		d.handOver(id, sayOnWeb(viaDomain), map[string]any{"seconds": 30 * 24 * 3600})
	}
	first, second := d.carries(), d.next()
	if !strings.Contains(first.UserPrompt+second.UserPrompt, "很久以前的手册") || !strings.Contains(first.UserPrompt+second.UserPrompt, "很久以前的清单") {
		t.Fatal(first.UserPrompt, second.UserPrompt)
	}
	d.rests()
}

// ages puts work so far back that Alex asks whether it is still meant.
func (d *openDesk) ages(id domain.ThreadID) {
	d.t.Helper()
	for _, set := range []string{`UPDATE threads SET updated_at=?1 WHERE id=?2`, `UPDATE instructions SET updated_at=?1 WHERE session_id IN (SELECT id FROM sessions WHERE thread_id=?2)`} {
		if _, err := d.h.store.Writer().ExecContext(d.t.Context(), set, time.Now().Add(-20*24*time.Hour).UTC().Format(time.RFC3339Nano), id); err != nil {
			d.t.Fatal(err)
		}
	}
}

// presses is a button on the list.
func (d *openDesk) presses(id domain.ThreadID, body map[string]any) {
	d.t.Helper()
	if w := webCall(d.t, d.h, "POST", "/api/v1/threads/"+string(id)+"/handover", body, viaDomain); w.Code != 200 {
		d.t.Fatal(w.Code, w.Body)
	}
}

// There is no button on the list to drop what he is asked about, so he archives it.
func TestWhatHeArchivedIsNotTakenUp(t *testing.T) {
	const waits, taps, says = "排着的时候", "再点范围", "再说范围"
	for _, how := range []string{waits, taps, says} {
		t.Run(how, func(t *testing.T) {
			d := newOpenDesk(t)
			var ids []domain.ThreadID
			for _, s := range []string{"整理值班手册", "核对发布清单", "写一页说明"} {
				id := d.broken(s, nil)
				if ids = append(ids, id); how != waits {
					d.ages(id)
				}
			}
			hand, _ := d.handOver("", newOnWeb(viaDomain), nil)
			archive := func(id domain.ThreadID) {
				if w := webCall(t, d.h, "PATCH", "/api/v1/threads/"+string(id), map[string]any{"archived": true}, viaDomain); w.Code != 200 {
					t.Fatal(w.Code, w.Body)
				}
			}
			gone := ids[0]
			switch how {
			case waits:
				a, b := d.carries(), d.next()
				gone = ids[slices.IndexFunc(ids, func(id domain.ThreadID) bool {
					return id != threadOf(t, d.h, a) && id != threadOf(t, d.h, b)
				})]
				archive(gone)
				d.finishes(a, "好了。")
				d.finishes(b, "好了。")
			case taps:
				archive(gone)
				d.presses(hand, map[string]any{"action": "take", "days": 92})
			case says:
				archive(gone)
				d.handOver(hand, sayOnWeb(viaDomain), map[string]any{"seconds": 92 * 24 * 3600})
			}
			carryOn(t.Context(), d.h)
			for _, it := range d.list(hand).Items {
				if it.Thread == gone && (it.State == "queued" || it.State == "doing") {
					t.Fatalf("goes on with it: %+v", it)
				}
			}
		})
	}
}

// What he took out or goes on with himself stays so when he says how far back the
// old work still counts, which is only about that, and when he says it all again.
func TestWhatIsHisStaysHisWhenHeSaysMore(t *testing.T) {
	const taps, says, later = "点范围", "再说一次", "回执以后点范围"
	for _, how := range []string{taps, says, later} {
		t.Run(how, func(t *testing.T) {
			d := newOpenDesk(t)
			d.ages(d.broken("很久以前的手册", nil))
			d.broken("整理值班手册", nil)
			d.broken("核对发布清单", nil)
			no, his, both := d.broken("写一页说明", nil), d.answered("补一张附表", nil), d.answered("画一张配图", nil)
			id, _ := d.handOver("", newOnWeb(viaDomain), nil)
			first, second := d.carries(), d.next()
			d.presses(id, map[string]any{"action": "drop", "thread_id": no})
			d.presses(id, map[string]any{"action": "drop", "mission_id": mustThread(t, d.h, both).MissionID})
			for _, his := range []domain.ThreadID{his, both} {
				tell(t, d.h, his, "这件我自己来，你先别动", nil)
				d.finishes(d.next(), "好的，我不动。")
			}
			d.stands(id, "补一张附表", "yours", "")
			if how != says {
				d.broken("后来才坏的一件", nil)
			}
			if how != later {
				if how == taps {
					d.presses(id, map[string]any{"action": "take", "days": 92})
				} else {
					d.handOver(id, sayOnWeb(viaDomain), map[string]any{"seconds": 92 * 24 * 3600})
				}
				d.stands(id, "写一页说明", "left", "你说了不做")
				d.stands(id, "画一张配图", "left", "你说了不做")
				d.stands(id, "补一张附表", "yours", "")
			}
			d.finishes(first, "好了。")
			d.finishes(second, "好了。")
			if how == later {
				d.over(id)
				d.presses(id, map[string]any{"action": "take", "days": 92})
			}
			for _, it := range d.list(id).Items {
				if strings.Contains(it.Title, "后来") {
					t.Fatal("he only answered about the old ones")
				}
			}
			old := d.carries()
			if !strings.Contains(old.UserPrompt, "很久以前的手册") {
				t.Fatal(old.UserPrompt)
			}
			d.rests()
			d.finishes(old, "好了。")
			d.rests()
			d.over(id)
			// Nor does it come back when he hands it all over anew.
			id, _ = d.handOver("", newOnWeb(viaLocal), nil)
			d.stands(id, "写一页说明", "left", "你说了不做")
		})
	}
}

// Two of them can be taken out in one sentence.
func TestTwoPiecesAreTakenOutInOneSentence(t *testing.T) {
	d := newOpenDesk(t)
	for _, title := range []string{"整理值班手册", "核对发布清单", "写一页说明"} {
		d.answered(title, nil)
	}
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	tell(t, d.h, id, "核对发布清单和写一页说明都不用做了", nil)
	cmd := d.next()
	d.mac.works(cmd, "x")
	for _, it := range d.list(id).Items {
		if !strings.Contains(it.Title, "整理") {
			asks(t, d.h, cmd, map[string]any{"action": "cancel_wait", "mission_id": it.Mission})
		}
	}
	d.finishes(cmd, "好，这两件不做了。")
	d.stands(id, "核对发布清单", "left", "你说了不做")
	d.stands(id, "写一页说明", "left", "你说了不做")
	if only := d.carries(); !strings.Contains(only.UserPrompt, "整理值班手册") {
		t.Fatal(only.UserPrompt)
	}
	d.rests()
}

// He closes the lid of the laptop on which two pieces run. The others get done all
// the same, and he is told about it all as soon as a device would have been back.
func TestAHandoverGoesOnWithoutTheLaptop(t *testing.T) {
	d := newOpenDesk(t)
	laptop := newStopDevice(t, d.h, "laptop", func(s *stopDevice, _ *domain.Node) { s.dirs = []string{"/work/far", "/work/off"} })
	for i, dir := range []string{"/work/far", "/work/off"} {
		chat(t, d.h, []string{"笔记本上的甲", "笔记本上的乙"}[i], withCC(map[string]string{"node": "laptop", "cwd": dir}))
		cmd := laptop.dispatched(i + 1)
		laptop.works(cmd, "far"+dir)
		laptop.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "exit 1"}))
	}
	mac := map[string]string{"node": "mac"}
	d.broken("整理值班手册", mac)
	d.broken("核对发布清单", mac)
	id, _ := d.handOver("", func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
		return chat(t, h, text, withCC(mac))
	}, nil)
	carryOn(t.Context(), d.h)
	a, b := laptop.dispatched(3), laptop.dispatched(4)
	laptop.works(a, "a")
	laptop.works(b, "b")
	d.rests()
	laptop.drop()
	first, second := d.carries(), d.next()
	d.later(9 * time.Minute)
	d.rests()
	d.stands(id, "笔记本上的甲", "doing", "laptop 不在线")
	d.later(2 * time.Hour) // by then a turn counts as one that does not get on
	d.stands(id, "笔记本上的甲", "doing", "laptop 不在线")
	d.finishes(first, "好了。")
	d.finishes(second, "好了。")
	d.rests()
	if v := d.list(id); v.State != "going" {
		t.Fatalf("it gave up at once: %+v", v)
	}
	d.later(11 * time.Minute)
	receipt := d.over(id)
	for _, want := range []string{"结果不明 · 2", "laptop 不在线", "做了一轮，等你看 · 2"} {
		if !strings.Contains(receipt, want) {
			t.Fatalf("no %q in\n%s", want, receipt)
		}
	}
	// What they came to is still on record once the lid is open again.
	laptop.connect(a.SessionID, b.SessionID)
	laptop.answers(a, "甲做完了。")
	d.stands(id, "笔记本上的甲", "answered", "甲做完了")
}

// Once he has looked at what a round came to, he can ask for another one. Until
// then the first one is enough.
func TestAnotherRoundOnceHeHasSeenTheFirst(t *testing.T) {
	d := newOpenDesk(t)
	piece := d.broken("整理值班手册", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	d.finishes(d.carries(), "做了三页，还差两页没写。")
	d.over(id)
	id, _ = d.handOver("", newOnWeb(viaDomain), nil)
	d.rests()
	d.stands(id, "整理值班手册", "left", "还没看")
	if !mustThread(t, d.h, piece).Unread {
		t.Fatal("nothing tells him that there is something to look at")
	}
	if w := webCall(t, d.h, "POST", "/api/v1/threads/"+string(piece)+"/seen", nil, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	d.later(20 * time.Hour)
	d.handOver("", newOnWeb(viaDomain), nil)
	if again := d.carries(); threadOf(t, d.h, again) != piece {
		t.Fatal(again.UserPrompt)
	}
}

// stops has him stop the turn of a conversation himself.
func (d *openDesk) stops(text string, more map[string]string) domain.ThreadID {
	d.t.Helper()
	id := chat(d.t, d.h, text, withCC(more)).ThreadID
	cmd := d.next()
	d.mac.works(cmd, "cli-"+string(cmd.SessionID))
	mustStop(d.t, d.h, id, "正在停止")
	d.mac.killed(cmd)
	return id
}

// finds is what the device says of the copies on it: in which of them something was changed.
// Before that its program is one that cannot say.
func (d *openDesk) finds(changed ...string) {
	d.t.Helper()
	d.mac.mu.Lock()
	d.mac.changed = append([]string{}, changed...)
	d.mac.mu.Unlock()
	if d.mac.version == "" {
		d.mac.version = "test"
		d.mac.drop()
		d.mac.connect()
	}
}

func (d *openDesk) sets(query string, id domain.ThreadID) {
	d.t.Helper()
	if _, err := d.h.store.Writer().ExecContext(d.t.Context(), query, id); err != nil {
		d.t.Fatal(err)
	}
}

// What he stopped himself and what still lies in a copy is told, and left alone until
// he asks for that very one. A copy with nothing in it is not work that is left.
func TestAHandoverTellsWhatHeStoppedAndWhatLiesInACopy(t *testing.T) {
	const copied, inCopy = `UPDATE sessions SET worktree_path='/copies/'||thread_id WHERE thread_id=?`, "改动在副本里，还没放回你的目录"
	d := newOpenDesk(t)
	laptop := newStopDevice(t, d.h, "laptop", func(s *stopDevice, _ *domain.Node) { s.dirs = []string{"/work/far"} })
	far := chat(t, d.h, "笔记本上改的", withCC(map[string]string{"node": "laptop", "cwd": "/work/far"})).ThreadID
	cmd := laptop.dispatched(1)
	laptop.works(cmd, "far")
	laptop.answers(cmd, "改好了。")
	d.sets(copied, far)
	laptop.drop()
	stopped := d.stops("搬迁数据", withCC(map[string]string{"node": "mac"}))
	at := func(dir string) map[string]string {
		return withCC(map[string]string{"node": "mac", "cwd": "/work/" + dir})
	}
	both, neither := d.stops("改首页文案", at("site")), d.stops("看一眼页脚", at("site"))
	d.sets(copied, both)
	d.sets(copied, neither)
	again := d.stops("清理旧分支", withCC(map[string]string{"node": "mac"}))
	tell(t, d.h, again, "接着清理", nil)
	d.finishes(d.next(), "清理好了。")
	d.ages(d.stops("上个月叫停的", withCC(map[string]string{"node": "mac"})))
	var ready, away, only domain.ThreadID
	for title, id := range map[string]*domain.ThreadID{"加一个导出按钮": &ready, "收起来的": &away, "只问了一句": &only} {
		*id = chat(t, d.h, title, at(title)).ThreadID
		d.finishes(d.next(), "改好了。")
		d.sets(copied, *id)
	}
	d.sets(`UPDATE threads SET archived_at=updated_at WHERE id=?`, away)
	d.finds("/copies/"+string(both), "/copies/"+string(ready), "/copies/"+string(away))

	id, said := d.handOver("", newOnWeb(viaDomain), nil)
	for _, want := range []string{"没完成的有 5 件", "没有我能接着做的", "](/c/" + string(stopped) + ") · 你叫停的\n", "](/c/" + string(neither) + ") · 你叫停的\n", "](/c/" + string(both) + ") · 你叫停的 · " + inCopy,
		"](/c/" + string(ready) + ") · " + inCopy, "](/c/" + string(far) + ") · 在副本里做的，设备 laptop 不在线，看不到有没有改动", "要接着做哪件，说一声"} {
		if !strings.Contains(said, want) {
			t.Fatalf("no %q in\n%s", want, said)
		}
	}
	if strings.Contains(said, "只问了一句") {
		t.Fatal(said)
	}
	d.rests()

	// He names one of them, by the number the model finds in its link.
	d.names(id, "搬迁数据那件接着做吧", stopped)
	if _, no := calls(t, d.h, d.said, ownerRequestTool, map[string]any{"action": "take_over", "mission_id": away}); !strings.Contains(no, "名单里没有这一件") {
		t.Fatal(no)
	}
	d.finishes(d.said, "好，接着做。")
	step := d.carries()
	if threadOf(t, d.h, step) != stopped || !strings.Contains(step.UserPrompt, "本人叫停的") {
		t.Fatal(step.UserPrompt)
	}
	d.rests()
	d.finishes(step, "搬好了。")
	if receipt := d.over(id); !strings.Contains(receipt, "接着做了 1 件") {
		t.Fatal(receipt)
	}
}

// names is him asking for pieces that were left alone, in one sentence.
func (d *openDesk) names(id domain.ThreadID, sentence string, pieces ...domain.ThreadID) {
	d.t.Helper()
	tell(d.t, d.h, id, sentence, nil)
	d.said = d.next()
	d.mac.works(d.said, "cli-"+string(d.said.SessionID))
	for _, tid := range pieces {
		if out := asks(d.t, d.h, d.said, map[string]any{"action": "take_over", "mission_id": tid})["receipt"].(string); !strings.Contains(out, "接着做，只做一轮") {
			d.t.Fatal(out)
		}
	}
}

// He names as many as he likes, in one sentence or one after the other, also when the list
// on which he saw them has given way to another. The receipt is about those he named.
func TestHeNamesOneAfterTheOther(t *testing.T) {
	const both, meanwhile, then, batch, old = "一句话点两件", "做着一件再点一件", "做完一件再点一件", "过完一批再点两件", "点过时间范围再点两件"
	for _, how := range []string{both, meanwhile, then, batch, old} {
		t.Run(how, func(t *testing.T) {
			d := newOpenDesk(t)
			d.ages(d.broken("很久以前的手册", nil))
			a, b := d.stops("搬迁数据", nil), d.stops("改首页文案", nil)
			if how == batch {
				d.broken("整理值班手册", nil)
			}
			id, _ := d.handOver("", newOnWeb(viaDomain), nil)
			switch how {
			case batch:
				d.finishes(d.carries(), "手册整理好了。")
				d.over(id)
			case old:
				d.presses(id, map[string]any{"action": "take", "days": 92})
				d.finishes(d.carries(), "旧的好了。")
				d.over(id)
			}
			want, first := "交给我的 2 件过了一遍，接着做了 2 件", []domain.ThreadID{a, b}
			if how == meanwhile || how == then {
				first = first[:1]
			}
			d.names(id, "接着做吧", first...)
			d.finishes(d.said, "好。")
			one := d.carries()
			if how == then {
				want = "交给我的 1 件过了一遍，接着做了 1 件"
				d.finishes(one, "搬好了。")
				if receipt := d.over(id); !strings.Contains(receipt, want) {
					t.Fatal(receipt)
				}
			}
			if how == meanwhile || how == then {
				d.names(id, "改首页文案那件也接着做", b)
				d.finishes(d.said, "好。")
				carryOn(t.Context(), d.h)
			}
			two := d.next()
			if x, y := threadOf(t, d.h, one), threadOf(t, d.h, two); x != a || y != b {
				t.Fatalf("goes on in %s and %s, not in %s and %s", x, y, a, b)
			}
			if how != then {
				d.finishes(one, "搬好了。")
			}
			d.finishes(two, "改好了。")
			d.rests()
			if receipt := d.over(id); !strings.Contains(receipt, want) || strings.Contains(receipt, "很久以前") || strings.Contains(receipt, "你叫停的") {
				t.Fatal(receipt)
			}
			if how == old {
				return
			}
			// What he was asked about on the first list still waits for his answer.
			d.presses(id, map[string]any{"action": "take", "days": 92})
			if step := d.carries(); !strings.Contains(step.UserPrompt, "很久以前的手册") {
				t.Fatal(step.UserPrompt)
			}
		})
	}
}

// A new list takes the place of the last one, but not of what he said about that: what he
// took out stays out, and what only stopped with the rest is gone on with.
func TestWhatHeSaidOfAListOutlivesIt(t *testing.T) {
	d := newOpenDesk(t)
	no, halted, a := d.broken("写一页说明", nil), d.broken("整理值班手册", nil), d.stops("搬迁数据", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	d.presses(id, map[string]any{"action": "drop", "thread_id": no})
	step := d.carries()
	if threadOf(t, d.h, step) != halted {
		t.Fatal(step.UserPrompt)
	}
	d.mac.works(step, "b")
	mustStop(t, d.h, id, "不再接着做了")
	d.mac.killed(step)
	d.over(id)
	for range 2 { // each time the list is another one
		d.names(id, "搬迁数据那件接着做", a)
		d.finishes(d.said, "好。")
		d.finishes(d.carries(), "搬了一部分。")
		if receipt := d.over(id); !strings.Contains(receipt, "交给我的 1 件过了一遍") {
			t.Fatal(receipt)
		}
	}
	id, _ = d.handOver("", newOnWeb(viaLocal), nil)
	d.stands(id, "写一页说明", "left", "你说了不做")
	d.stands(id, "整理值班手册", "queued", "")
}

// Nothing is said to be open only if there is nothing at all.
func TestNothingIsOpen(t *testing.T) {
	d := newOpenDesk(t)
	chat(t, d.h, "核对发布清单", withCC(nil))
	d.finishes(d.next(), "都对。")
	if _, said := d.handOver("", newOnWeb(viaDomain), nil); !strings.HasPrefix(said, "没有没完成的事") {
		t.Fatal(said)
	}
}

// restarts is the device losing what it was at.
func (d *openDesk) restarts() {
	d.t.Helper()
	d.mac.drop()
	d.later(time.Minute)
	d.mac.connect()
	waitForCondition(d.t, 5*time.Second, func() bool {
		open, err := d.h.store.OpenDeliveries(d.t.Context())
		return err == nil && len(open) == 0
	}, "the turn is still open")
	d.h.tickControls(d.t.Context())
}

// Nobody decided that a turn breaks off with its device. That is not done, so it is
// gone on with, and the next turn is told to look first how far it got.
func TestWhatBrokeOffWithItsDeviceIsGoneOnWith(t *testing.T) {
	d := newOpenDesk(t)
	plain := chat(t, d.h, "汇总反馈", withCC(nil)).ThreadID
	d.mac.works(d.next(), "a")
	d.restarts()
	id, said := d.handOver("", newOnWeb(viaDomain), nil)
	if !strings.Contains(said, "汇总反馈") || !strings.Contains(said, "上次做到一半断了") {
		t.Fatal(said)
	}
	// So is a round that Alex gave it, once he says it again. It is not repeated by itself.
	for range 2 {
		step := d.carries()
		if threadOf(t, d.h, step) != plain || !strings.Contains(step.UserPrompt, "设备断开或者重启了") || !strings.Contains(step.UserPrompt, "已经推送、发布、部署或者发出去的") {
			t.Fatal(step.UserPrompt)
		}
		d.mac.works(step, "b")
		d.restarts()
		d.rests()
		if receipt := d.over(id); !strings.Contains(receipt, "结果不明 · 1") {
			t.Fatal(receipt)
		}
		id, _ = d.handOver("", newOnWeb(viaDomain), nil)
	}
	d.finishes(d.carries(), "核对过了，补上了剩下的两条。")
	d.over(id)
	d.stands(id, "汇总反馈", "answered", "补上了")
}

// He stopped it, and the device went before it could say that it did. That is still his
// decision and not something that broke off, even if the device stays away for so long that
// Alex gives it up. What he stopped earlier in the same conversation does not count.
func TestWhatHeStoppedBeforeTheDeviceWentStaysStopped(t *testing.T) {
	const back, gone, earlier = "设备回来了", "设备一天没回来", "说过接着做以后才断的"
	for _, how := range []string{back, gone, earlier} {
		for _, goal := range []bool{false, true} {
			t.Run(how+map[bool]string{false: " 对话", true: " 事项"}[goal], func(t *testing.T) {
				d := newOpenDesk(t)
				mac, id := d.mac, domain.ThreadID("")
				if goal { // Alex was at it already, and he goes on with it himself
					addMission(t, d.h, "搬迁数据")
					first, _ := d.handOver("", newOnWeb(viaDomain), nil)
					cmd := d.carries()
					d.finishes(cmd, "搬了一半。")
					d.over(first)
					id = tell(t, d.h, threadOf(t, d.h, cmd), "搬另一半", nil).ThreadID
				} else {
					id = chat(t, d.h, "搬迁数据", withCC(nil)).ThreadID
				}
				cmd := d.next()
				mac.works(cmd, "a")
				mustStop(t, d.h, id, "正在停止")
				switch how {
				case back:
					d.restarts()
				case earlier:
					d.mac.killed(cmd)
					tell(t, d.h, id, "接着搬，跳过日志表", nil)
					d.mac.works(d.next(), "b")
					d.restarts()
				case gone:
					d.mac.drop()
					d.later(25 * time.Hour)
					if n, err := d.h.ReconcileOfflineOrphans(t.Context(), 0); n != 1 || err != nil {
						t.Fatal(n, err)
					}
					d.mac, d.seen = newStopDevice(t, d.h, "laptop", func(s *stopDevice, _ *domain.Node) { s.dirs = []string{"/work/far"} }), 0
				}
				hand, said := d.handOver("", newOnWeb(viaDomain), nil)
				if how == earlier {
					if !strings.Contains(said, "上次做到一半断了") || threadOf(t, d.h, d.carries()) != id {
						t.Fatal(said)
					}
					return
				}
				if !strings.Contains(said, "没有我能接着做的") || strings.Contains(said, "断了") || !goal && !strings.Contains(said, "你叫停的") {
					t.Fatal(said)
				}
				d.rests()
				if !goal {
					d.names(hand, "接着搬吧", id)
					d.finishes(d.said, "好。")
					if how == gone { // it goes on where it was, once that is back
						d.mac, d.seen = mac, 1
						mac.connect()
					}
					if step := d.carries(); threadOf(t, d.h, step) != id || !strings.Contains(step.UserPrompt, "本人叫停的") {
						t.Fatal(step.UserPrompt)
					}
				}
			})
		}
	}
}

// A round seemed to have broken off, and its device comes back and is still at it. For as
// long as it is, nobody begins with the same thing a second time.
func TestNothingIsGoneOnWithThatStillRuns(t *testing.T) {
	d := newOpenDesk(t)
	tid := d.broken("汇总反馈", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	step := d.carries()
	d.mac.works(step, "a")
	d.restarts()
	if receipt := d.over(id); !strings.Contains(receipt, "结果不明 · 1") {
		t.Fatal(receipt)
	}
	id, said := d.handOver("", newOnWeb(viaDomain), nil)
	if !strings.Contains(said, "上次做到一半断了") {
		t.Fatal(said)
	}
	d.mac.drop()
	d.mac.connect(step.SessionID)
	d.rests()
	items, err := d.h.store.ListMissionMailbox(t.Context(), mustThread(t, d.h, tid).MissionID)
	if err != nil || len(items) != 1 || !items[0].InDoubt() {
		t.Fatalf("%+v %v", items, err)
	}
	d.stands(id, "汇总反馈", "left", "没能开始：设备仍在执行")
}

// A device can be back before it is noted what it was at when it dropped off. Its turn is
// over all the same, and what he says next goes out.
func TestADeviceIsBackBeforeItIsNotedThatItLeft(t *testing.T) {
	d := newOpenDesk(t)
	tid := chat(t, d.h, "汇总反馈", withCC(nil)).ThreadID
	d.mac.works(d.next(), "a")
	d.mac.drop()
	waitForCondition(t, 5*time.Second, func() bool {
		d.h.mu.Lock()
		defer d.h.mu.Unlock()
		noted := len(d.h.recoveries) > 0
		clear(d.h.recoveries)
		return noted
	}, "it to be noted")
	d.later(time.Minute)
	d.mac.connect()
	waitForCondition(t, 5*time.Second, func() bool {
		open, err := d.h.store.OpenDeliveries(t.Context())
		return err == nil && len(open) == 0
	}, "the turn to be over")
	tell(t, d.h, tid, "接着汇总", nil)
	if next := d.next(); next.UserPrompt != "接着汇总" {
		t.Fatal(next.UserPrompt)
	}
}

// It means all of it wherever he says so, also where something waits, and that goes on
// waiting.
func TestAllOfItIsCalledOffFromWhereSomethingWaits(t *testing.T) {
	d := newOpenDesk(t)
	d.broken("整理值班手册", nil)
	waits := chat(t, d.h, "等 CI 过了接着部署", withCC(nil)).ThreadID
	cmd := d.next()
	asks(t, d.h, cmd, map[string]any{"action": "wait", "until": "time", "seconds": 7200, "then": "接着部署"})
	d.finishes(cmd, "好。")
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	step := d.carries()
	all := map[string]any{"action": "cancel_wait", "everything": true}
	tell(t, d.h, waits, "没完成的那些先都别做了", nil)
	cmd = d.next()
	d.mac.works(cmd, "off")
	if out := asks(t, d.h, cmd, all)["receipt"].(string); !strings.Contains(out, "不再接着做了") {
		t.Fatal(out)
	}
	d.finishes(cmd, "好，都停了。")
	d.mac.killed(step)
	d.over(id)
	if c, err := d.h.store.Control(t.Context(), mustThread(t, d.h, waits).MissionID); err != nil || c.WaitID == "" {
		t.Fatalf("the wait went with it: %+v %v", c, err)
	}
	tell(t, d.h, waits, "都别做了", nil)
	cmd = d.next()
	if _, no := calls(t, d.h, cmd, ownerRequestTool, all); !strings.Contains(no, "没有在接着做的一批") {
		t.Fatal(no)
	}
	if out := asks(t, d.h, cmd, map[string]any{"action": "cancel_wait"})["receipt"].(string); !strings.Contains(out, "已取消等待") {
		t.Fatal(out)
	}
	d.finishes(cmd, "好，不等了。")
}

// What he goes on with in his terminal is his, whether he took it there before he
// handed the work over or while it was in line.
func TestAHandoverLeavesWhatHeHasInTheTerminal(t *testing.T) {
	d := newOpenDesk(t)
	d.broken("整理值班手册", nil)
	d.broken("核对发布清单", nil)
	before, while := d.broken("写一页说明", nil), d.broken("补一张附表", nil)
	takes := func(id domain.ThreadID) {
		t.Helper()
		s, err := d.h.store.GetLatestSessionByThread(t.Context(), id)
		if err == nil {
			err = d.h.store.UpdateSessionStatusOnly(t.Context(), s.ID, domain.SessionDetachedExternal)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	takes(before)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	first, second := d.carries(), d.next()
	d.stands(id, "写一页说明", "left", "你在终端里接着做")
	takes(while)
	d.finishes(first, "好了。")
	d.finishes(second, "好了。")
	d.rests()
	d.stands(id, "补一张附表", "left", "你在终端里接着做")
	d.over(id)
}

// A task runs again when it is due, so nobody goes on with a run that failed.
func TestAHandoverLeavesWhatRunsWhenItIsDue(t *testing.T) {
	r := started(t)
	r.everyHour()
	r.breaks(r.run(), domain.ErrProtocol, "exit 1")
	r.fail(r.say("", "整理值班手册"), domain.ErrProtocol, "exit 1")
	id := r.handsOverAll()
	v, err := handoverView(r.Context(), r.h, id)
	if err != nil || len(v.Items) != 2 || v.Items[0].State != "doing" || v.Items[1].State != "left" || !strings.Contains(v.Items[1].Title, "看新提交") {
		t.Fatalf("%+v %v", v, err)
	}
}

// Somebody who stops things picks from all that runs. What he took back himself is not
// part of the handover any more, so it has a line of its own.
func TestStopNamesWhatHeTookBack(t *testing.T) {
	for name, over := range map[string]bool{"那一轮还在跑": false, "那一轮做完了": true} {
		t.Run(name, func(t *testing.T) {
			d := newOpenDesk(t)
			d.broken("整理值班手册", nil)
			mine := d.broken("写一页说明", nil)
			id, _ := d.handOver("", newOnWeb(viaDomain), nil)
			d.carries()
			step := d.next()
			if d.mac.works(step, "step"); over {
				d.finishes(step, "写了一页。")
			}
			if tell(t, d.h, mine, "改成两页", nil); over {
				d.mac.works(d.next(), "his")
			}
			said := sayInFeishu(t, d.h, "", "/stop").StatusText
			if !strings.Contains(said, "有 2 件在跑") || !strings.Contains(said, "/c/"+string(mine)) || !strings.Contains(said, "/c/"+string(id)) || strings.Contains(said, "整理值班手册") {
				t.Fatal(said)
			}
		})
	}
}

// While a piece works in the directory of the conversation he handed the work over in,
// what he says there is heard at once. He may want to call something off. That sentence
// only reads, and nothing else about the conversation changes.
func TestHeIsHeardWhileAPieceHasTheDirectory(t *testing.T) {
	repo := map[string]string{"cwd": "/work/site"}
	for name, tier := range map[string]string{"没有选权限": "", "每次都带着权限": string(domain.PermAuto)} {
		t.Run(name, func(t *testing.T) {
			d := newOpenDesk(t)
			ctx := t.Context()
			d.broken("改首页文案", repo)
			no := d.broken("更新 CHANGELOG", nil)
			d.broken("写一页说明", nil)
			id, _ := d.handOver("", func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
				return chat(t, h, text, withCC(repo))
			}, nil)
			before, err := d.h.store.GetLatestSessionByThread(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			first, second := d.carries(), d.next()
			d.mac.works(first, "a")
			d.mac.works(second, "b")
			says := func(text string) protocol.DispatchCommandParams {
				t.Helper()
				tell(t, d.h, id, text, map[string]any{"permission_mode": tier})
				return d.next()
			}
			for _, text := range []string{"现在到哪了", "CHANGELOG 那件先不做了"} { // the second one no less than the first
				cmd := says(text)
				if cmd.PermissionMode != domain.PermPlan || cmd.SessionID != before.ID || !strings.Contains(cmd.UserPrompt, "这一轮只读") {
					t.Fatalf("%s in %s, not %s\n%s", cmd.PermissionMode, cmd.SessionID, before.ID, cmd.UserPrompt)
				}
				d.mac.works(cmd, "his")
				if strings.HasPrefix(text, "CHANGELOG") {
					asks(t, d.h, cmd, map[string]any{"action": "cancel_wait", "mission_id": mustThread(t, d.h, no).MissionID})
				} else if _, refused := calls(t, d.h, cmd, "alex_kb_write", map[string]any{"title": "x", "content": "y"}); refused == "" {
					t.Fatal("a sentence that only reads may write")
				}
				d.finishes(cmd, "好。")
			}
			if told := systemSays(t, d.h, id, "hub"); !strings.Contains(strings.Join(told, "\n"), "这一轮不等它，只看不改，这条对话仍是「自动」") {
				t.Fatalf("%q", told)
			}
			for _, cmd := range []protocol.DispatchCommandParams{first, second} {
				if threadOf(t, d.h, cmd) == no {
					d.mac.killed(cmd)
				} else {
					d.finishes(cmd, "好了。")
				}
			}
			d.finishes(d.carries(), "好了。")
			d.over(id)
			// Then it is as he left it.
			if cmd := says("把标题也改了"); cmd.PermissionMode != domain.PermAuto || cmd.SessionID != before.ID || strings.Contains(cmd.UserPrompt, "这一轮只读") {
				t.Fatalf("%s in %s\n%s", cmd.PermissionMode, cmd.SessionID, cmd.UserPrompt)
			}
		})
	}
}

// It ends after half a day, and at the daily limit, and says why.
func TestAHandoverHasItsLimits(t *testing.T) {
	for _, why := range []string{"时间", "花费"} {
		t.Run(why, func(t *testing.T) {
			d := newOpenDesk(t)
			d.broken("整理值班手册", nil)
			d.broken("核对发布清单", nil)
			d.broken("写一页说明", nil)
			id, _ := d.handOver("", newOnWeb(viaDomain), nil)
			first, second := d.carries(), d.next()
			want := "12 小时"
			if why == "时间" {
				d.later(13 * time.Hour)
			} else {
				want = "上限"
				spendAll(t, d.h)
			}
			d.finishes(first, "好了。")
			d.rests()
			d.finishes(second, "好了。")
			receipt := d.over(id)
			if !strings.Contains(receipt, want) || !strings.Contains(receipt, "没轮到 · 1") {
				t.Fatal(receipt)
			}
			d.rests()
		})
	}
}

// A list from before Alex went on by itself is only a list.
func TestAnOldHandoverBeginsNothing(t *testing.T) {
	d := newOpenDesk(t)
	tid := d.broken("整理值班手册", nil)
	id := chat(t, d.h, "没完成的都给你", withCC(nil)).ThreadID
	d.finishes(d.next(), "好。")
	if err := d.h.store.SetCoverage(t.Context(), id, json.RawMessage(`{"at":"2026-12-01T00:00:00Z","missions":null,"threads":["`+string(tid)+`"]}`)); err != nil {
		t.Fatal(err)
	}
	d.rests()
	if w := webCall(t, d.h, "GET", "/api/v1/threads/"+string(id), nil, nil); !strings.Contains(w.Body.String(), "整理值班手册") {
		t.Fatal(w.Body)
	}
}

// Without its device a piece waits, and what can be done elsewhere is done
// first. After a while the receipt says what is missing.
func TestAHandoverDoesNotHangOnADevice(t *testing.T) {
	d := newOpenDesk(t)
	other := newStopDevice(t, d.h, "laptop", func(s *stopDevice, _ *domain.Node) { s.dirs = []string{"/work/far"} })
	chat(t, d.h, "只能在笔记本上做", withCC(map[string]string{"node": "laptop", "cwd": "/work/far"}))
	cmd := other.dispatched(1)
	other.works(cmd, "far")
	other.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "exit 1"}))
	other.drop()
	d.broken("整理值班手册", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	here := d.carries()
	if !strings.Contains(here.UserPrompt, "整理值班手册") {
		t.Fatal(here.UserPrompt)
	}
	d.finishes(here, "好了。")
	d.rests()
	if v := d.list(id); v.State != "going" {
		t.Fatalf("it gave up at once: %+v", v)
	}
	d.later(11 * time.Minute)
	if receipt := d.over(id); !strings.Contains(receipt, "没轮到 · 1") || !strings.Contains(receipt, "laptop") {
		t.Fatal(receipt)
	}
}

// A piece goes on in the tier of its conversation, or in the one from the settings, like
// any other turn there. Where the owner had switched all limits off, he was there
// himself. Alex has them again when it goes on alone, and he finds his setting as he
// left it.
func TestAHandoverKeepsToTheTierOfItsConversation(t *testing.T) {
	const ask, auto, all = string(domain.PermDefault), string(domain.PermAuto), string(domain.PermBypass)
	for _, tc := range []struct{ setting, there, runs, begins string }{
		{"", "", auto, auto}, {"", ask, ask, auto}, {"", all, auto, auto}, {ask, "", ask, ask}, {all, "", auto, auto}, {all, ask, ask, auto}, {all, all, auto, auto},
	} {
		t.Run("设置 "+tc.setting+"，对话 "+tc.there, func(t *testing.T) {
			d := newOpenDesk(t)
			cfg := d.h.GetRuntimeConfig(t.Context())
			cfg.DefaultPermission = tc.setting
			if _, err := d.h.UpdateRuntimeConfig(t.Context(), cfg); err != nil {
				t.Fatal(err)
			}
			tid := d.broken("整理值班手册", map[string]string{"permission_mode": tc.there})
			has := openThread(t, d.h, tid).Session.PermissionMode
			unbegun := addMission(t, d.h, "写一页说明")
			id, said := d.handOver("", newOnWeb(viaDomain), nil)
			if !strings.Contains(said, "要你批准的也停下等你") || !strings.Contains(said, "发布、推送、部署、删除、付费和对外发送都不做") {
				t.Fatal(said)
			}
			cmd := d.carries()
			if string(cmd.PermissionMode) != tc.runs || !strings.Contains(cmd.UserPrompt, "发布、推送、部署、删除数据、付费和对外发送，这一轮一律不做") {
				t.Fatalf("runs with %s\n%s", cmd.PermissionMode, cmd.UserPrompt)
			}
			// One that has no conversation yet goes by the settings.
			if first := d.next(); threadOf(t, d.h, first) == tid || mustThread(t, d.h, threadOf(t, d.h, first)).MissionID != unbegun || string(first.PermissionMode) != tc.begins {
				t.Fatalf("begins with %s\n%s", first.PermissionMode, first.UserPrompt)
			} else {
				d.finishes(first, "好了。")
			}
			d.finishes(cmd, "好了。")
			if now := openThread(t, d.h, tid).Session.PermissionMode; now != has {
				t.Fatalf("he had it on %s, now it is %s", has, now)
			}
			d.over(id)
		})
	}
}

// A Hub that ends right after it wrote a step down has not sent it. The step
// still counts as open work, and goes out once.
func TestAStepThatWasWrittenDownGoesOutOnce(t *testing.T) {
	const speaks, stops = "他自己接着说了", "他叫停了"
	for _, then := range []string{"没有别的事", speaks, stops} {
		t.Run(then, func(t *testing.T) {
			d := newOpenDesk(t)
			ctx := t.Context()
			piece := d.broken("整理值班手册", nil)
			id, _ := d.handOver("", newOnWeb(viaDomain), nil)
			_, c, _ := goingOn(ctx, d.h)
			goal, err := asGoal(ctx, d.h, c.Run.Items[0])
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := editPiece(ctx, d.h, c.Run.ID, string(piece), func(_ *coverageRun, it *coverageItem) bool {
				it.Mission, it.Step = goal, "hnd_written"
				return true
			}); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if then == stops { // between the two writes
				mustStop(t, d.h, id, "不再接着做")
			}
			if _, _, err := d.h.store.EnqueueMissionMailbox(ctx, goal, store.MissionMailboxItem{RequestID: "hnd_written", AuthorID: handoverAuthor, ThreadID: piece, Instruction: "接着做"}); err != nil {
				t.Fatal(err)
			}
			switch then {
			case stops:
				d.rests()
				if receipt := d.over(id); !strings.Contains(receipt, "没轮到 · 1") {
					t.Fatal(receipt)
				}
				return
			case speaks:
				tell(t, d.h, piece, "我自己来", nil)
				d.finishes(d.next(), "好的。")
				d.rests()
				d.over(id)
				d.stands(id, "整理值班手册", "yours", "")
				return
			}
			carryOn(ctx, d.h)
			d.stands(id, "整理值班手册", "queued", "")
			if v := d.list(id); v.State != "going" {
				t.Fatalf("%+v", v)
			}
			d.h.drainPendingMissions(ctx)
			cmd := d.next()
			d.rests()
			d.finishes(cmd, "好了。")
			if receipt := d.over(id); !strings.Contains(receipt, "做了一轮，等你看 · 1") {
				t.Fatal(receipt)
			}
		})
	}
}

// What stopped along with everything else may be handed over again. What he
// stopped for itself stays stopped.
func TestWhatHeStoppedForItselfStaysStopped(t *testing.T) {
	d := newOpenDesk(t)
	piece := d.broken("整理值班手册", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	cmd := d.carries()
	d.mac.works(cmd, "a")
	mustStop(t, d.h, id, "不再接着做")
	d.mac.killed(cmd)
	d.over(id)

	id, _ = d.handOver("", newOnWeb(viaDomain), nil)
	cmd = d.carries()
	if !strings.Contains(cmd.UserPrompt, "中途断了") {
		t.Fatal(cmd.UserPrompt)
	}
	d.mac.works(cmd, "a")
	mustStop(t, d.h, piece, "正在停止")
	d.mac.killed(cmd)
	d.over(id)

	id, _ = d.handOver("", newOnWeb(viaDomain), nil)
	d.rests()
	d.stands(id, "整理值班手册", "left", "")
}

// To the owner it is one thing that runs, whether a step is out just now or not.
// The classifier hears that he wants it stopped, from any entry.
func TestStoppingItInOtherWordsStopsItAll(t *testing.T) {
	for _, between := range []bool{false, true} {
		t.Run(fmt.Sprint("between two steps ", between), func(t *testing.T) {
			d := newOpenDesk(t)
			hears := sorted(t, d.h)
			d.broken("整理值班手册", nil)
			d.broken("核对发布清单", nil)
			d.broken("写一页说明", nil)
			hears.says(decide.New, "", 1)
			id, _ := d.handOver("", newOnWeb(viaDomain), nil)
			first, second := d.carries(), d.next()
			d.mac.works(first, "a")
			d.mac.works(second, "b")
			if between {
				d.finishes(first, "好了。")
				d.finishes(second, "好了。")
			}
			if hears.says(decide.StopAll, "", 1); between { // it is the only one then
				hears.says(decide.Stop, "没完成的都做掉", 1)
			}
			res := sayInFeishu(t, d.h, "", "先都别弄了")
			if res.ThreadID != id || strings.Count(res.StatusText, "不再接着做") != 1 || strings.Contains(res.StatusText, "整理值班手册") {
				t.Fatalf("%+v", res)
			}
			if !between {
				d.mac.stopped(2)
				d.mac.killed(first)
				d.mac.killed(second)
			}
			d.rests()
			if receipt := d.over(id); !strings.Contains(receipt, "你叫停") || !strings.Contains(receipt, "没轮到 · 1") {
				t.Fatal(receipt)
			}
		})
	}
}

// What has its turn but still waits for room on the device has cost nothing
// yet. At the daily limit it does not go out any more.
func TestTheDailyLimitHoldsForWhatWaitsForRoom(t *testing.T) {
	d := newOpenDesk(t)
	oneAtATime(t, d.h)
	d.broken("整理值班手册", nil)
	d.broken("核对发布清单", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	first := d.carries()
	d.rests()
	spendAll(t, d.h)
	carryOn(t.Context(), d.h)
	d.finishes(first, "好了。")
	d.rests()
	if receipt := d.over(id); !strings.Contains(receipt, "上限") || !strings.Contains(receipt, "没轮到 · 1") {
		t.Fatal(receipt)
	}
}

// Changes to a hosted project are checked and committed one after the other,
// so the next one waits for the check as well.
func TestAHandoverWaitsForTheCheckOfAProject(t *testing.T) {
	d := newOpenDesk(t)
	p := d.hosts()
	a := d.broken("改甲", map[string]string{"cwd": hostedRepo})
	d.broken("改乙", map[string]string{"cwd": hostedRepo})
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	first := d.carries()
	if threadOf(t, d.h, first) != a {
		t.Fatal(first.UserPrompt)
	}
	d.rests()
	d.changes(first)
	d.rests()
	d.stands(id, "改甲", "doing", "")
	d.stands(id, "改乙", "queued", "同一目录")
	if w, err := d.h.store.MissionWorkspace(t.Context(), mustThread(t, d.h, a).MissionID, 0); err != nil || w.ProjectID != p {
		t.Fatalf("%+v %v", w, err)
	}
}

// A check that fails has the same conversation mend it, which belongs to its one
// turn. When he does not want it any more the check stops, and at the day's limit
// what failed is his to read. Nothing goes out for it either way.
func TestNothingIsMendedOnceItIsCalledOff(t *testing.T) {
	const drop, limit = "这件不做", "到上限"
	for _, how := range []string{"整批叫停", drop, limit} {
		t.Run(how, func(t *testing.T) {
			d := newOpenDesk(t)
			d.hosts()
			piece := d.broken("改甲", map[string]string{"cwd": hostedRepo})
			id, _ := d.handOver("", newOnWeb(viaDomain), nil)
			d.changes(d.carries())
			mid := mustThread(t, d.h, piece).MissionID
			switch how {
			case drop:
				w := webCall(t, d.h, "POST", "/api/v1/threads/"+string(id)+"/handover", map[string]any{"action": "drop", "mission_id": mid}, viaDomain)
				if w.Code != 200 || !strings.Contains(w.Body.String(), "已停下检查") {
					t.Fatal(w.Code, w.Body)
				}
			case limit:
				spendAll(t, d.h)
			default:
				mustStop(t, d.h, id, "不再接着做")
			}
			why := "你停下了检查"
			if how == limit {
				d.checkFails(mid)
				why = wentWrong
			}
			d.rests()
			if receipt := d.over(id); !strings.Contains(receipt, "等你 · 1") || !strings.Contains(receipt, why) {
				t.Fatal(receipt)
			}
			d.later(time.Hour)
			d.rests()
		})
	}
}

// A turn that is on its way out when he says so is too late to be taken back
// and too early to be stopped. It is stopped as soon as it is there.
func TestWhatGoesOutWhileHeStopsItIsStopped(t *testing.T) {
	for _, all := range []bool{true, false} {
		d := newOpenDesk(t)
		d.broken("整理值班手册", nil)
		id, _ := d.handOver("", newOnWeb(viaDomain), nil)
		d.h.missionDispatchFn = func(ctx context.Context, req SendRequest) (SendResult, error) {
			if all {
				mustStop(t, d.h, id, "不再接着做")
			} else if w := webCall(t, d.h, "POST", "/api/v1/threads/"+string(id)+"/handover", map[string]any{"action": "drop", "mission_id": req.MissionID}, viaDomain); !strings.Contains(w.Body.String(), "正在停止") {
				t.Error(w.Body)
			}
			return d.h.Send(ctx, req)
		}
		cmd := d.carries()
		d.mac.works(cmd, "a")
		carryOn(t.Context(), d.h)
		if got := d.mac.stopped(1); got.SessionID != cmd.SessionID {
			t.Fatalf("stopped %+v", got)
		}
		d.rests()
		d.mac.killed(cmd)
		if receipt := d.over(id); !strings.Contains(receipt, "停下了 · 1") {
			t.Fatal(receipt)
		}
	}
}

func TestWhatIsBeingMendedIsStoppedToo(t *testing.T) {
	d := newOpenDesk(t)
	d.hosts()
	cfg := d.h.GetRuntimeConfig(t.Context())
	cfg.DefaultPermission = string(domain.PermBypass)
	if _, err := d.h.UpdateRuntimeConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	piece := d.broken("改甲", map[string]string{"cwd": hostedRepo})
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	d.changes(d.carries())
	d.checkFails(mustThread(t, d.h, piece).MissionID)
	mends := d.next()
	if mends.PermissionMode != domain.PermAuto { // it is the same round, and he is just as far away
		t.Fatalf("mends with %s", mends.PermissionMode)
	}
	d.mac.works(mends, "a")
	d.rests()
	d.stands(id, "改甲", "doing", "")
	if v := openThread(t, d.h, piece); v.Session.PermissionMode != domain.PermBypass {
		t.Fatalf("he had it on bypass, now it is %s", v.Session.PermissionMode)
	}
	mustStop(t, d.h, id, "在跑的 1 件正在停下")
	d.mac.killed(mends)
	d.rests()
	if receipt := d.over(id); !strings.Contains(receipt, "停下了 · 1") {
		t.Fatal(receipt)
	}
}

// hosts has Alex look after a project, whose changes it checks and commits.
func (d *openDesk) hosts() (id string) {
	d.t.Helper()
	id, err := d.h.store.SaveProject(d.t.Context(), store.Project{Name: "app", Folders: []store.ProjectFolder{{NodeID: d.mac.id, Path: hostedRepo, VCS: "git"}}})
	if err == nil {
		err = d.h.store.SetProjectPolicy(d.t.Context(), id, &store.ProjectPolicy{NodeID: d.mac.id, Repository: hostedRepo, Check: "regression", Finish: "commit", Branch: "main"})
	}
	if err != nil {
		d.t.Fatal(err)
	}
	return id
}

// changes ends a turn that changed something in that project.
func (d *openDesk) changes(cmd protocol.DispatchCommandParams) {
	d.t.Helper()
	d.mac.works(cmd, "a")
	d.mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{"project_change": protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: "a", Before: "b", After: "c"}}))
	d.h.tickControls(d.t.Context())
}

func (d *openDesk) checkFails(mid domain.MissionID) {
	d.t.Helper()
	c, err := d.h.store.Control(d.t.Context(), mid)
	if err != nil || c.Phase != "checking" {
		d.t.Fatalf("not checked: %+v %v", c, err)
	}
	d.h.recordProjectResult(d.t.Context(), mid, c, protocol.ProjectResult{Status: "failed", Summary: wentWrong})
}

// Nobody but the owner starts or stops it, and a step of it starts nothing.
func TestOnlyTheOwnerHandsOver(t *testing.T) {
	d := newOpenDesk(t)
	d.broken("整理值班手册", nil)
	id, _ := d.handOver("", newOnWeb(viaDomain), nil)
	step := d.carries()
	d.mac.works(step, "a")
	_, c, _ := goingOn(t.Context(), d.h)
	for _, action := range []string{"take_over", "cancel_wait"} {
		if _, refused := calls(t, d.h, step, ownerRequestTool, map[string]any{"action": action}); refused == "" {
			t.Fatalf("a step may %s", action)
		}
	}
	if w := webCall(t, d.h, "POST", "/api/v1/threads/"+string(id)+"/handover", map[string]any{"action": "drop", "mission_id": c.Run.Items[0].Mission}, noOwner); w.Code == 200 {
		t.Fatal(w.Body)
	}
	d.stands(id, "整理值班手册", "doing", "")
}

// spendAll uses up what automatic work may cost today.
func spendAll(t *testing.T, h *Hub) {
	t.Helper()
	if _, err := h.UpdateBudgetConfig(t.Context(), BudgetConfig{DailyCostLimitUSD: 1}); err != nil {
		t.Fatal(err)
	}
	spend(t, h, 2)
	if paused, _ := h.IsBudgetPaused(t.Context()); !paused {
		t.Fatal("nothing is used up")
	}
}

// handsOverAll is the owner away from home handing over everything that is
// open, of which the first pieces are begun.
func (r *awayRig) handsOverAll() domain.ThreadID {
	r.Helper()
	at := r.say("", "没完成的都做掉")
	r.finish(at)
	if _, err := takeOver(r.Context(), r.h, at.ThreadID, time.Time{}, true); err != nil {
		r.Fatal(err)
	}
	carryOn(r.Context(), r.h)
	return at.ThreadID
}

// ends finishes the turn that runs in a conversation as a step of a goal.
func (r *awayRig) ends(tid domain.ThreadID) {
	r.Helper()
	live, err := r.h.store.LiveTurns(r.Context(), tid)
	if err != nil || len(live) != 1 {
		r.Fatalf("%d turns run in %s: %v", len(live), tid, err)
	}
	r.device(SendResult{SessionID: live[0].Item.SessionID}, protocol.EventSessionCompleted, map[string]any{"mission_item_id": live[0].Item.ID})
}

// The receipt reaches him in private as one card, and says the same as the one
// in the conversation. Nothing rings while the work goes on.
func TestFeishuBringsOneReceiptForEverythingHandedOver(t *testing.T) {
	r := started(t)
	a, b := r.say("", "整理值班手册"), r.say("", "核对发布清单")
	r.fail(a, domain.ErrProtocol, "exit 1")
	r.fail(b, domain.ErrProtocol, "exit 1")
	r.wait(time.Minute)
	r.want(1, "整理值班手册", "核对发布清单", "2 件事")
	id := r.handsOverAll()
	r.ends(a.ThreadID)
	carryOn(t.Context(), r.h)
	r.wait(time.Minute)
	r.want(1, "整理值班手册", "核对发布清单", "2 件事")
	r.ends(b.ThreadID)
	carryOn(t.Context(), r.h)
	r.wait(0)
	r.want(2, "回执", "交给我的 2 件过了一遍", "整理值班手册", "核对发布清单", linkTo(a), linkTo(b), linkTo(SendResult{ThreadID: id}))
	if card := r.cards()[1]; strings.Contains(card, "](/") {
		t.Fatalf("a link that leads nowhere from Feishu: %s", card)
	}
	r.restart()
	r.wait(time.Hour)
	r.want(2)
}

// Said in Feishu, the stop of it all is told in one line that agrees with itself.
func TestFeishuTellsHowAHandoverStops(t *testing.T) {
	r := started(t)
	a := r.say("", "整理值班手册")
	r.fail(a, domain.ErrProtocol, "exit 1")
	r.handsOverAll()
	req := SendRequest{Prompt: "停", feishuRoute: &OutboxPayload{}}
	at, _, _ := goingOn(t.Context(), r.h)
	if _, _, err := stopOne(t.Context(), r.h, req, at, nil); err != nil {
		t.Fatal(err)
	}
	if text, _ := howStopsGo(t.Context(), r.h, req.feishuRoute.Stops); !strings.HasSuffix(text, "」。不再接着做了，在跑的 1 件正在停下。") {
		t.Fatal(text)
	}
}

// Where nobody goes on with anything there is no receipt, and an old one does
// not come up when he switches the cards on later.
func TestFeishuBringsNoReceiptForNothing(t *testing.T) {
	r := started(t)
	r.handsOverAll()
	r.wait(time.Hour)
	r.want(0)

	r = newAwayRig(t)
	a := r.say("", "整理值班手册")
	r.fail(a, domain.ErrProtocol, "exit 1")
	r.handsOverAll()
	r.ends(a.ThreadID)
	carryOn(t.Context(), r.h)
	r.forward(time.Hour)
	r.wait(0)
	r.wait(time.Hour)
	r.want(0)
}

// A backup taken in the middle of it does not go on with anything on the new
// computer. It says so once.
func TestAHandoverFromABackupBeginsNothing(t *testing.T) {
	r := started(t)
	for _, text := range []string{"整理值班手册", "核对发布清单", "写一页说明"} {
		r.fail(r.say("", text), domain.ErrProtocol, "exit 1")
	}
	id := r.handsOverAll()
	dir := t.TempDir()
	if err := r.h.store.Backup(t.Context(), filepath.Join(dir, "backup.db")); err != nil {
		t.Fatal(err)
	}
	st, err := store.Restore(t.Context(), filepath.Join(dir, "backup.db"), filepath.Join(dir, "new", "alex.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r.h.store = st
	r.restart()
	before := 0
	if err := st.Reader().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sessions`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		carryOn(t.Context(), r.h)
		r.h.drainPendingMissions(t.Context())
		r.wait(time.Hour)
	}
	after := 0
	if err := st.Reader().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sessions`).Scan(&after); err != nil || after != before {
		t.Fatalf("%d turns, then %d: %v", before, after, err)
	}
	// Nor when he says it here: what was under way may go on where the backup was made.
	r.wait(0)
	again := r.handsOverAll()
	v, err := handoverView(t.Context(), r.h, again)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(slices.DeleteFunc(slices.Clone(v.Items), func(it HandoverRow) bool { return it.State != pieceLeft })); n != 2 {
		t.Fatalf("%d of two are left alone: %+v", n, v.Items)
	}
	list := receipts(t, r.h, id)
	if len(list) != 1 || !strings.Contains(list[0], "从备份恢复") || !strings.Contains(list[0], "结果不明 · 2") || !strings.Contains(list[0], "没轮到 · 1") {
		t.Fatalf("%q", list)
	}
}
