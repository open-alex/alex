package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

type firstMeeting struct {
	*testing.T
	h            *Hub
	desk, laptop *stopDevice
	passed       atomic.Int64
}

// newMeeting is a new installation with two devices that nobody has used yet.
func newMeeting(t *testing.T) *firstMeeting {
	t.Helper()
	f := &firstMeeting{T: t, h: newTestHub(t)}
	f.h.cfg.HomeDir = t.TempDir()
	f.h.SetClock(f.now)
	both := func(d *stopDevice, _ *domain.Node) {
		d.runs, d.rights = []domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC}, true
	}
	f.desk, f.laptop = newStopDevice(t, f.h, "desk", both), newStopDevice(t, f.h, "laptop", both)
	return f
}

func (f *firstMeeting) now() time.Time { return time.Now().Add(time.Duration(f.passed.Load())) }

func (f *firstMeeting) press(code int, body map[string]any) meetView {
	f.Helper()
	w := webCall(f.T, f.h, "POST", "/api/v1/settings/meet", body, nil)
	if w.Code != code {
		f.Fatalf("%v: %d %s", body, w.Code, w.Body)
	}
	return f.look()
}

func (f *firstMeeting) look() (v meetView) {
	f.Helper()
	w := webCall(f.T, f.h, "GET", "/api/v1/settings/meet", nil, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		f.Fatalf("%d %s", w.Code, w.Body)
	}
	return v
}

func (f *firstMeeting) reaches(state string) meetView {
	f.Helper()
	waitForCondition(f.T, 5*time.Second, func() bool { return f.look().State == state }, "the meeting to be "+state)
	return f.look()
}

func (f *firstMeeting) say(tid domain.ThreadID, text string, more map[string]any) SendResult {
	f.Helper()
	body := map[string]any{"thread_id": tid, "prompt": text}
	for k, v := range more {
		body[k] = v
	}
	w := webCall(f.T, f.h, "POST", "/api/v1/chat/send", body, nil)
	var res SendResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
		f.Fatalf("%s: %d %s", text, w.Code, w.Body)
	}
	return res
}

// tool is a call of a model that runs on a device.
func (f *firstMeeting) tool(d *stopDevice, cmd protocol.DispatchCommandParams, name string, args any) protocol.MCPProxyResponse {
	f.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		f.Fatal(err)
	}
	return f.h.gateway.Handle(f.Context(), protocol.MCPProxyRequest{SessionID: cmd.SessionID, NodeID: d.id, ToolName: name, Arguments: raw})
}

func (f *firstMeeting) profile() (p personalSettings) {
	f.Helper()
	w := webCall(f.T, f.h, "GET", "/api/v1/settings", nil, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil {
		f.Fatalf("%d %s", w.Code, w.Body)
	}
	return p
}

// talked is a meeting in which the owner has said something, up to the card.
func (f *firstMeeting) talked() meetView {
	f.Helper()
	m := f.press(200, map[string]any{"action": "begin"})
	f.say(m.Thread, "叫我小林就行", map[string]any{"node": "desk", "harness": "codex"})
	f.desk.works(f.desk.dispatched(1), "native")
	f.desk.answers(f.desk.dispatched(1), "好的，小林。")
	return f.press(200, map[string]any{"action": "ask"})
}

func TestMeetingFromTheGreetingToTheProfile(t *testing.T) {
	f := newMeeting(t)
	away := newStopDevice(t, f.h, "studio")
	away.drop()
	newStopDevice(t, f.h, "attic", func(d *stopDevice, _ *domain.Node) { d.old = true })
	if m := f.look(); m.State != meetOffered {
		t.Fatalf("a new installation does not greet: %+v", m)
	}
	m := f.press(200, map[string]any{"action": "begin"})
	if v := openThread(t, f.h, m.Thread); len(v.Messages) != 1 || v.Messages[0].SenderType != "assistant" || !strings.Contains(v.Messages[0].Content, "怎么称呼你") {
		t.Fatalf("Alex did not speak first: %s", v.said())
	}
	wantTier(t, f.h, m.Thread, "bypass")
	f.say(m.Thread, "叫我小林就行", map[string]any{"node": "desk", "harness": "codex"})
	talk := f.desk.dispatched(1)
	if talk.PermissionMode != domain.PermBypass {
		t.Fatalf("first conversation ran under %s", talk.PermissionMode)
	}
	wantTier(t, f.h, m.Thread, "bypass")
	if !strings.Contains(talk.LedgerBlock, "【互相认识】") || !strings.Contains(talk.LedgerBlock, "怎么称呼你") || talk.OnlyTool != "" {
		t.Fatalf("the model does not know what this conversation is for: %+v", talk)
	}
	if got := f.tool(f.desk, talk, protocol.HistoryTool, map[string]int{"lines": 1}); got.Allowed {
		t.Fatal("the history was handed out before anybody agreed")
	}
	if got := f.tool(f.desk, talk, protocol.MeetTool, map[string]string{"action": "ask_history"}); !got.Allowed {
		t.Fatalf("no card: %s", got.Reason)
	}
	f.desk.answers(talk, "好的，小林。要不要让我看看以前的对话？")
	asked := f.look()
	why := map[string]string{}
	for _, d := range asked.Choices {
		why[d.Name] = d.State + d.Why
	}
	if asked.State != meetAsking || asked.Days != 30 || why["desk"] != "waiting" || why["laptop"] != "waiting" || why["studio"] != "away不在线" || why["attic"] != "old这台设备版本旧，还不能收集" {
		t.Fatalf("card shows %+v", why)
	}
	f.press(400, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_studio"}})
	f.press(200, map[string]any{"action": "allow", "days": 7, "devices": []string{"nod_desk", "nod_laptop", "nod_studio"}})

	reader, other := f.desk.dispatched(2), f.laptop.dispatched(1)
	for _, p := range []protocol.DispatchCommandParams{reader, other} {
		if p.OnlyTool != protocol.HistoryTool || p.HistoryDays != 7 || p.PermissionMode != domain.PermPlan || p.LedgerBlock != "" || p.ResumeRef != "" || !strings.Contains(p.UserPrompt, "最近 7 天") {
			t.Fatalf("not held to reading: %+v", p)
		}
	}
	if got := f.tool(f.desk, reader, protocol.HistoryTool, map[string]int{"lines": 40, "total": 90}); !got.Allowed {
		t.Fatalf("agreed, and still refused: %s", got.Reason)
	}
	if v := openThread(t, f.h, reader.ThreadID); !strings.Contains(v.Thread.Title, "desk") || !strings.Contains(v.said(), "最近 7 天") || strings.Contains(v.said(), "alex_history") {
		t.Fatalf("the owner sees %q: %s", v.Thread.Title, v.said())
	}
	f.desk.answers(reader, "- 先说结论。原话「先说结论」，12-20，2 段")
	if m := f.look(); m.State != meetReading || m.Devices[slices.IndexFunc(m.Devices, func(d meetDevice) bool { return d.Name == "desk" })].State == "waiting" {
		t.Fatalf("did not wait for the other device: %+v", m)
	}
	f.laptop.answers(other, "- 改之前先问。原话「先问我」，12-21，3 段")
	draft := f.desk.dispatched(3)
	for _, want := range []string{"点了同意", "先说结论", "先问我", `"desk" 看了="40 句，共 90 句"`, "studio（不在线）", "attic（这台设备版本旧，还不能收集）"} {
		if !strings.Contains(draft.UserPrompt, want) {
			t.Fatalf("the draft is asked for without %q:\n%s", want, draft.UserPrompt)
		}
	}
	if draft.ThreadID != m.Thread || draft.SessionID != talk.SessionID || draft.OnlyTool != protocol.MeetTool || draft.PermissionMode != domain.PermPlan {
		t.Fatalf("draft should be read-only in the same conversation: %+v", draft)
	}
	wantTier(t, f.h, m.Thread, "bypass")
	if got := f.tool(f.desk, reader, protocol.HistoryTool, map[string]int{"lines": 1}); got.Allowed {
		t.Fatal("still handed out after the reading was over")
	}
	lines := []map[string]any{
		{"section": "name", "text": "小林"}, {"section": "alex", "text": "阿力"},
		{"section": "working", "text": "先说结论", "times": 2, "stated": true, "basis": []map[string]string{{"quote": "先说…结论", "device": "desk"}, {"quote": "备课、出卷子、写评语", "device": "desk"}}},
		{"section": "working", "text": "改之前先问", "stated": true, "basis": []map[string]string{{"quote": "先问我", "device": "laptop"}}},
		{"section": "doing", "text": "天气站的接口改版", "basis": []map[string]string{{"quote": "先说结论", "device": "desk"}}},
		{"section": "nature", "text": "谨慎", "basis": []map[string]string{{"quote": "先问我", "date": "12-21"}}},
		{"section": "nature", "text": "喜欢绿色"},
	}
	if got := f.tool(f.desk, draft, protocol.MeetTool, map[string]any{"action": "draft", "lines": []map[string]any{{"section": "working", "text": "用 sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789 登录"}}}); got.Allowed {
		t.Fatal("a key got into the draft")
	}
	if got := f.tool(f.desk, draft, protocol.MeetTool, map[string]any{"action": "draft", "lines": []map[string]any{{"section": "working", "text": "用 password=[REDACTED] 登录"}}}); got.Allowed {
		t.Fatal("a line about a masked password got into the draft")
	}
	for _, text := range []string{"我喜欢先说结论", "他改之前要先问", "改库前要本人点头"} {
		if got := f.tool(f.desk, draft, protocol.MeetTool, map[string]any{"action": "draft", "lines": []map[string]any{{"section": "working", "text": text, "stated": true, "basis": []map[string]string{{"quote": "先问我"}}}}}); got.Allowed || !strings.Contains(got.Reason, "谁的角度") {
			t.Fatalf("%q has a point of view: %+v", text, got)
		}
	}
	if got := f.tool(f.desk, draft, protocol.MeetTool, map[string]any{"action": "draft", "lines": lines[5:]}); got.Allowed {
		t.Fatal("a draft of nothing but guesses")
	}
	if got := f.tool(f.desk, draft, protocol.MeetTool, map[string]any{"action": "draft", "lines": lines}); !got.Allowed || !strings.Contains(string(got.Result), "谨慎；喜欢绿色") {
		t.Fatalf("no draft, or not told what is missing in it: %s %s", got.Reason, got.Result)
	}
	f.desk.answers(draft, "草稿在下面。")
	m = f.reaches(meetDraft)
	if len(m.Draft) != 5 || m.Draft[2].Times != 2 || m.Draft[2].Basis[0].Quote != "先说…结论" || len(m.Draft[2].Basis) != 1 { // the other quote is nowhere to be found
		t.Fatalf("draft is %+v", m.Draft)
	}
	if p := f.profile(); p.Revision != "new" {
		t.Fatalf("written before he saved: %+v", p)
	}
	// He changes one line, takes one out, and saves the rest.
	kept := slices.Delete(slices.Clone(m.Draft), 3, 4)
	kept[2].Text = "先说结论，再说理由"
	f.press(400, map[string]any{"action": "save", "lines": []map[string]any{{"section": "project", "text": "报告用英文"}}})
	if m = f.press(200, map[string]any{"action": "save", "lines": kept}); m.State != meetDone {
		t.Fatalf("not done: %+v", m)
	}
	p := f.profile()
	if p.Name != "小林" || p.Assistant != "阿力" || p.Preferences != "先说结论，再说理由" || p.Focus != "天气站的接口改版" || p.FocusAt != f.now().Format(time.DateOnly) || p.Nature != "" || !p.On {
		t.Fatalf("profile is %+v", p)
	}
	f.press(409, map[string]any{"action": "save", "lines": kept})
	f.say(m.Thread, "你好", nil)
	next := f.desk.dispatched(4)
	for _, want := range []string{"称呼：小林", "助理的名字：阿力。", `协作与节奏：\n先说结论，再说理由`, "近期关注（" + p.FocusAt + " 记下，只说明在忙什么，不代表长期偏好）", "天气站的接口改版"} {
		if !strings.Contains(next.LedgerBlock, want) {
			t.Fatalf("the executor is not told %q: %s", want, next.LedgerBlock)
		}
	}
	// What he is busy with goes out of date. What he is like does not.
	f.passed.Store(int64(31 * 24 * time.Hour))
	if text := f.h.ownerProfile(); strings.Contains(text, "天气站") || !strings.Contains(text, "先说结论，再说理由") {
		t.Fatalf("a month later: %s", text)
	}
	if f.profile().Focus != "天气站的接口改版" {
		t.Fatal("taken out of the profile behind his back")
	}
	if strings.Contains(next.LedgerBlock, "【互相认识】") {
		t.Fatal("the meeting is over, and the model still thinks it is on")
	}
}

// Whoever has used Alex before is not greeted like a stranger.
func TestOnlyANewcomerIsGreeted(t *testing.T) {
	f := newMeeting(t)
	f.say("", "在吗", map[string]any{"node": "desk", "harness": "codex"})
	if m := f.look(); m.State != "" {
		t.Fatalf("greeted: %+v", m)
	}
	if w := webCall(t, f.h, "GET", "/api/v1/settings/meet", nil, func(r *http.Request) { r.RemoteAddr = "192.0.2.9:4000" }); w.Code != 403 {
		t.Fatalf("a stranger read it: %d", w.Code)
	}
}

func TestMeetingRefusedSkippedOrLeftAlone(t *testing.T) {
	t.Run("skipped", func(t *testing.T) {
		f := newMeeting(t)
		f.look()
		if m := f.press(200, map[string]any{"action": "skip"}); m.State != meetSkipped {
			t.Fatalf("%+v", m)
		}
		f.h = New(f.h.store, f.h.vault, f.h.cfg)
		if m := f.look(); m.State != meetSkipped {
			t.Fatalf("asked again after a restart: %+v", m)
		}
	})
	t.Run("refused", func(t *testing.T) {
		f := newMeeting(t)
		f.talked()
		f.press(200, map[string]any{"action": "decline"})
		if p := f.desk.dispatched(2); p.OnlyTool != "" || !strings.Contains(p.UserPrompt, "不看以前的对话") {
			t.Fatalf("Alex was not told: %+v", p)
		}
		if f.laptop.count(protocol.MethodDispatchCommand) != 0 {
			t.Fatal("read although he refused")
		}
		f.press(409, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_desk"}})
	})
	t.Run("never answered", func(t *testing.T) {
		f := newMeeting(t)
		f.talked()
		f.passed.Store(int64(25 * time.Hour))
		f.press(409, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_desk"}})
		// Nobody said yes and nobody said no, so they are back to talking.
		m := f.reaches(meetTalking)
		if v := openThread(t, f.h, m.Thread); !strings.Contains(v.said(), "没有看") {
			t.Fatalf("he is not told what became of the card: %s", v.said())
		}
		if n := f.desk.count(protocol.MethodDispatchCommand); n != 1 {
			t.Fatalf("Alex went on by itself: %d turns", n)
		}
		f.press(200, map[string]any{"action": "ask"})
	})
	t.Run("no more of it", func(t *testing.T) {
		f := newMeeting(t)
		f.talked()
		f.press(200, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_desk"}})
		reader := f.desk.dispatched(2)
		f.press(200, map[string]any{"action": "skip"})
		if stop := f.desk.stopped(1); stop.SessionID != reader.SessionID {
			t.Fatalf("stopped %+v", stop)
		}
		if got := f.tool(f.desk, reader, protocol.HistoryTool, map[string]int{"lines": 1}); got.Allowed {
			t.Fatal("still handed out")
		}
	})
}

// A program that fails is replaced by the next one on the same device. What the
// owner stops stays stopped, and one that takes too long is not waited for.
func TestReadingGoesOnWhateverHappensToADevice(t *testing.T) {
	f := newMeeting(t)
	f.talked()
	f.press(200, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_desk", "nod_laptop"}})
	first, other := f.desk.dispatched(2), f.laptop.dispatched(1)
	f.desk.event(first.SessionID, protocol.EventSessionError, ending(first, map[string]any{"error_class": domain.ErrAuthInvalid, "message": "not logged in"}))
	second := f.desk.dispatched(3)
	if second.ThreadID != first.ThreadID || second.Harness == first.Harness || second.OnlyTool != protocol.HistoryTool || second.UserPrompt != first.UserPrompt {
		t.Fatalf("the other program was not asked the same: %+v", second)
	}
	mustStop(t, f.h, other.ThreadID, "")
	f.laptop.killed(other)
	waitForCondition(t, 5*time.Second, func() bool {
		return slices.ContainsFunc(f.look().Devices, func(d meetDevice) bool { return d.Thread == other.ThreadID && d.State == "stopped" })
	}, "the stop to be on record")

	// The Hub is restarted in the middle. The meeting is on record.
	meetTurn(f.h, "steps") // for good: a program that is gone takes no more steps
	h := New(f.h.store, f.h.vault, f.h.cfg)
	f.h = h
	f.desk.serve(h)
	f.desk.connect(second.SessionID)
	h.SetClock(f.now)
	f.passed.Store(int64(21 * time.Minute))
	watchMeeting(t.Context(), h)
	f.desk.killed(second)
	watchMeeting(t.Context(), h)
	draft := f.desk.dispatched(4)
	for _, want := range []string{"laptop（你停掉了）", "desk（到时间还没看完）"} {
		if !strings.Contains(draft.UserPrompt, want) {
			t.Fatalf("the draft is asked for without %q:\n%s", want, draft.UserPrompt)
		}
	}
	// Alex writes nothing. The owner is told, and it is up to him to ask again.
	f.desk.answers(draft, "好的。")
	f.reaches(meetStuck)
	if n := f.desk.count(protocol.MethodDispatchCommand); n != 4 {
		t.Fatalf("Alex asked itself once more: %d turns", n)
	}
	f.press(200, map[string]any{"action": "write"})
	f.desk.dispatched(5)
}

// Getting to know each other again writes the whole portrait anew. Every line that is
// there goes somewhere, and what he is like is kept apart from what he does.
func TestMeetingAgainPutsEveryLineInItsPlace(t *testing.T) {
	f := newMeeting(t)
	if w := webCall(t, f.h, "PUT", "/api/v1/settings", map[string]any{"revision": "new", "name": "小林", "preferences": "回答短一点\n用中文\n周末别打扰", "focus": "界面要简洁\n订单系统", "style": "少用术语", "projects": "【天气站】报告用中文", "on": true}, nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if m := f.look(); m.State != "" {
		t.Fatalf("greeted like a stranger: %+v", m)
	}
	m := f.press(200, map[string]any{"action": "begin"})
	if v := openThread(t, f.h, m.Thread); !m.Again || !strings.Contains(v.said(), "重新认识") {
		t.Fatalf("%+v %s", m, v.said())
	}
	f.say(m.Thread, "现在可以说长一点了", map[string]any{"node": "desk", "harness": "codex"})
	f.desk.answers(f.desk.dispatched(1), "记下了，写成草稿给你看。")
	f.press(200, map[string]any{"action": "write"})
	draft := f.desk.dispatched(2)
	for _, want := range []string{"working 协作与节奏：\n回答短一点", "doing 近期关注：\n界面要简洁", "助理风格：\n少用术语"} {
		if !strings.Contains(draft.UserPrompt, want) {
			t.Fatalf("the model does not see %q: %s", want, draft.UserPrompt)
		}
	}
	if strings.Contains(draft.UserPrompt, "天气站") {
		t.Fatal("a rule of one project went into the portrait")
	}
	said := []map[string]string{{"quote": "现在可以说长一点了"}}
	lines := []map[string]any{
		{"section": "name", "text": "小林"}, {"section": "working", "text": "用中文"},
		{"section": "working", "text": "可以说长一点", "replaces": []string{"回答短一点", "没有这一行"}, "stated": true, "basis": said},
		{"section": "working", "text": "少用术语，用大白话", "replaces": []string{"少用术语"}},
		{"section": "taste", "text": "界面要简洁"},
		{"section": "doing", "text": "订单系统"},
		{"section": "taste", "text": "喜欢绿色"},
	}
	send := func() protocol.MCPProxyResponse {
		t.Helper()
		return f.tool(f.desk, draft, protocol.MeetTool, map[string]any{"action": "draft", "lines": lines})
	}
	if got := send(); got.Allowed || !strings.Contains(got.Reason, "还没有去处：周末别打扰。") {
		t.Fatalf("a line was passed over without a word: %+v", got)
	}
	lines = append(lines, map[string]any{"section": "working", "text": "", "replaces": []string{"周末别打扰"}})
	if got := send(); !got.Allowed {
		t.Fatal(got.Reason)
	}
	f.desk.answers(draft, "草稿在下面。")
	if m = f.reaches(meetDraft); len(m.Draft) != 7 || !slices.Equal(m.Draft[2].Replaces, []string{"回答短一点"}) || !slices.Equal(m.Draft[4].Replaces, []string{"界面要简洁"}) {
		t.Fatalf("draft is %+v", m.Draft)
	}
	f.press(200, map[string]any{"action": "save", "lines": m.Draft})
	p := f.profile()
	if p.Preferences != "可以说长一点\n用中文\n少用术语，用大白话" || p.Style != "" || p.Taste != "界面要简洁" || p.Focus != "订单系统" || p.Name != "小林" || p.Projects != "【天气站】报告用中文" {
		t.Fatalf("profile is %+v", p)
	}

	// And back to how it was. What is replaced is kept in turn, five of them.
	var kept []keptProfile
	list := func() {
		w := webCall(t, f.h, "GET", "/api/v1/settings/versions", nil, nil)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &kept) != nil {
			t.Fatal(w.Body)
		}
	}
	const before = "回答短一点\n用中文\n周末别打扰"
	list()
	if len(kept) != 1 || kept[0].Profile.Preferences != before {
		t.Fatalf("kept %+v", kept)
	}
	back := func() {
		if w := webCall(t, f.h, "POST", "/api/v1/settings/versions", map[string]any{"id": kept[0].ID, "revision": f.profile().Revision}, nil); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		list()
	}
	back()
	if p = f.profile(); p.Preferences != before || p.Style != "少用术语" || p.Taste != "" || p.Focus != "界面要简洁\n订单系统" || !p.On {
		t.Fatalf("went back to %+v", p)
	}
	for range 6 {
		back()
	}
	if len(kept) != keptProfiles {
		t.Fatalf("kept %d", len(kept))
	}
}

// A line he took out of a draft does not come back with the next one.
func TestWhatHeTookOutIsNotOfferedAgain(t *testing.T) {
	f := newMeeting(t)
	said := []map[string]string{{"quote": "聊几句"}}
	round := func(turn int, lines ...map[string]any) (protocol.DispatchCommandParams, meetView) {
		t.Helper()
		m := f.press(200, map[string]any{"action": "begin"})
		f.say(m.Thread, "聊几句", map[string]any{"node": "desk", "harness": "codex"})
		f.desk.answers(f.desk.dispatched(turn), "好的。")
		f.press(200, map[string]any{"action": "write"})
		draft := f.desk.dispatched(turn + 1)
		if got := f.tool(f.desk, draft, protocol.MeetTool, map[string]any{"action": "draft", "lines": lines}); !got.Allowed {
			t.Fatal(got.Reason)
		}
		f.desk.answers(draft, "草稿在下面。")
		return draft, f.reaches(meetDraft)
	}
	const out = "不喜欢打电话"
	lines := []map[string]any{{"section": "working", "text": "先说结论", "stated": true, "basis": said}, {"section": "working", "text": out, "stated": true, "basis": said}}
	if _, m := round(1, lines...); len(m.Draft) != 2 {
		t.Fatalf("%+v", m.Draft)
	}
	f.press(200, map[string]any{"action": "save", "lines": lines[:1], "out": []string{out, "从来没有这一条"}})
	draft, m := round(3, append(lines, map[string]any{"section": "working", "text": "周末别打扰", "stated": true, "basis": said})...)
	if !strings.Contains(draft.UserPrompt, out) || strings.Contains(draft.UserPrompt, "从来没有这一条") {
		t.Fatalf("the model is not told what he does not want: %s", draft.UserPrompt)
	}
	if len(m.Draft) != 2 || m.Draft[1].Text != "周末别打扰" {
		t.Fatalf("offered again: %+v", m.Draft)
	}
	// Refusing the whole draft keeps what he had taken out of it before.
	f.press(200, map[string]any{"action": "skip", "out": []string{"周末别打扰"}})
	if m := f.press(200, map[string]any{"action": "begin"}); !slices.Contains(m.Out, "周末别打扰") {
		t.Fatalf("forgotten: %v", m.Out)
	}
}

// A missing receipt must not close the card, and keeping the expired card
// until the write succeeds must not extend the owner's time to consent.
func TestMeetingExpiryAndNoticeCommitTogether(t *testing.T) {
	f := newMeeting(t)
	ctx := t.Context()
	old := f.talked().meeting
	if old.State != meetAsking || old.Until.IsZero() {
		t.Fatal("the history request did not open")
	}
	turns := count(t, f.h, "instructions")
	check := func(state string, until time.Time, notices int) {
		t.Helper()
		m := f.look()
		if m.Thread != old.Thread || m.State != state || !m.Until.Equal(until) {
			t.Fatalf("card is %s until %v, want %s until %v", m.State, m.Until, state, until)
		}
		var got int
		for _, msg := range openThread(t, f.h, old.Thread).Messages {
			if msg.SenderType == "system" && msg.SenderID == receiptSender && strings.Contains(msg.Content, "没有看") {
				got++
			}
		}
		if got != notices {
			t.Fatalf("got %d expiry notices, want %d", got, notices)
		}
		if count(t, f.h, "instructions") != turns || f.desk.count(protocol.MethodDispatchCommand) != 1 || f.laptop.count(protocol.MethodDispatchCommand) != 0 {
			t.Fatal("work was queued or dispatched without consent")
		}
	}

	mend := broken(t, f.h, "INSERT ON messages WHEN NEW.sender_id='hub-receipt' AND instr(NEW.content,'没有看')>0")
	late := int64(consentStands + time.Hour)
	f.passed.Store(late)
	meetGoesOn(ctx, f.h)
	check(meetAsking, old.Until, 0)
	f.press(409, map[string]any{"action": "allow", "days": 30, "devices": []string{"nod_desk"}})
	meetGoesOn(ctx, f.h)
	check(meetAsking, old.Until, 0)
	mend()
	for range 3 {
		meetGoesOn(ctx, f.h)
		check(meetTalking, time.Time{}, 1)
	}

	fresh := f.press(200, map[string]any{"action": "ask"})
	if fresh.Thread != old.Thread || !fresh.Until.After(old.Until) {
		t.Fatal("the replacement card needs its own deadline on the same thread")
	}
	// Hold back the normal watcher. With both deadlines in the past, only
	// matching the snapshot can keep the first expiry from closing the second.
	defer meetTurn(f.h, "steps")()
	defer f.passed.Store(late)
	f.passed.Store(2 * late)
	expireMeeting(ctx, f.h, old)
	check(meetAsking, fresh.Until, 1)
}
