package hub

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// The owner names a device wherever they talk to Alex.
func TestOwnerNamesTheDevice(t *testing.T) {
	for name, tell := range map[string]func(t *testing.T, h *Hub, tid domain.ThreadID, text string) SendResult{
		"home page": func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult { return atHome(t, h, text, nil) },
		"a new conversation": func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
			return chat(t, h, text, nil)
		},
		"an open conversation": func(t *testing.T, h *Hub, tid domain.ThreadID, text string) SendResult {
			// The page sends along where the conversation is.
			return chat(t, h, text, map[string]string{"thread_id": string(tid), "node": "mac", "harness": "fake"})
		},
		"private site": func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
			return speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": text, "tier": "workhorse"}, viaDomain)
		},
		"Feishu": func(t *testing.T, h *Hub, _ domain.ThreadID, text string) SendResult {
			return tellFeishu(t, h, "om_told", text)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, far := twoDevices(t)
			d := sorted(t, h)
			d.says(decide.New, "", 0.99)
			d.where = map[string]string{"派发到 mbp 上去": "mbp"}
			first := chat(t, h, "整理值班手册", nil)
			mac.rest(1)
			res := tell(t, h, first.ThreadID, "跑一遍压测，派发到 mbp 上去")
			far.dispatched(1)
			if res.NodeID != far.id {
				t.Fatalf("%+v", res)
			}
			if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
				t.Fatalf("mac got %d turns", n)
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			for _, q := range d.wards {
				for _, m := range q {
					if strings.Contains(m, "macbook-pro") && (!strings.Contains(m, "银色那台") || !strings.Contains(m, "display=yes") || !strings.Contains(m, "silver.local")) {
						t.Errorf("the option does not tell what the device is known by: %s", m)
					}
				}
			}
		})
	}
}

// Asked which conversation they mean, the owner does not have to name the
// device again.
func TestNamedDeviceOutlivesTheQuestion(t *testing.T) {
	h, mac, far := twoDevices(t)
	d := sorted(t, h)
	d.says(decide.Say, "整理值班手册", 0.5)
	d.where = map[string]string{"派给 mbp": "mbp"}
	chat(t, h, "整理值班手册", nil)
	mac.rest(1)
	res := atHome(t, h, "把这一轮派给 mbp，跑一遍压测", nil)
	if res.Asking == nil {
		t.Fatalf("%+v", res)
	}
	far.none(t)
	if code, body := pick(t, h, res.Asking.ID, decide.New, nil); code != 200 {
		t.Fatal(code, body)
	}
	far.dispatched(1)
	if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
		t.Fatalf("mac got %d turns", n)
	}
}

// What the owner set is certain. It is not up for a guess, nor is the guess
// allowed to undo it.
func TestWhatIsSetIsNotGuessed(t *testing.T) {
	h, mac, far := twoDevices(t)
	d := sorted(t, h)
	d.says(decide.New, "", 0.99)
	d.where = map[string]string{"mbp": "mbp", "账单服务": "账单服务"}
	project(t, h, "账单服务", store.ProjectFolder{NodeID: far.id, Path: "/work/far"})
	atHome(t, h, "写一段介绍 mbp 的文案", map[string]string{"node": "mac"})
	mac.rest(1)
	atHome(t, h, "看看账单服务的接口文档写得对不对", map[string]string{"cwd": "/work/near"})
	if cmd := mac.rest(2); cmd.CWD != "/work/near" {
		t.Fatalf("%+v", cmd)
	}
	far.none(t)
	// Words for a turn that runs stay with it.
	run := chat(t, h, "整理值班手册", map[string]string{"node": "mac"})
	mac.dispatched(3)
	d.mu.Lock()
	d.wards = nil
	d.mu.Unlock()
	mustSteer(t, h, chat(t, h, "提一下 mbp 的充电器", map[string]string{"thread_id": string(run.ThreadID), "node": "mac"}))
	d.mu.Lock()
	defer d.mu.Unlock()
	// Asynchronous filing of the previous conversation can also ask about
	// projects. Only the device/repository/project naming questions have "unsaid".
	for _, options := range d.wards {
		if _, naming := options["unsaid"]; naming {
			t.Fatalf("asked where to run a manual steer: %v", options)
		}
	}
}

func TestOwnerNamesTheProject(t *testing.T) {
	h, mac, far := twoDevices(t)
	d := sorted(t, h)
	d.says(decide.New, "", 0.99)
	d.where = map[string]string{"账单服务项目": "账单服务"}
	project(t, h, "账单服务", store.ProjectFolder{NodeID: far.id, Path: "/work/far"})
	res := atHome(t, h, "账单服务项目里跑一下测试", nil)
	if cmd := far.dispatched(1); cmd.CWD != "/work/far" || res.NodeID != far.id {
		t.Fatalf("%+v %+v", cmd, res)
	}
	far.rest(1)
	// It is the rule no more once the classifier is off, and nobody is asked.
	setClassifier(t, h, false, nil, d.candidate())
	d.mu.Lock()
	d.wards = nil
	d.mu.Unlock()
	if res = another(t, h, "账单服务项目里跑一下测试", nil); res.NodeID != mac.id || res.Asking != nil {
		t.Fatalf("%+v", res)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.wards) != 0 {
		t.Fatal("asked while it is off")
	}
}

// In a conversation it is certain where a sentence goes. It does not wait for a
// classifier that hangs, nor for the next one after that, and is sent once. The sentence
// after it is for that next one.
func TestConversationDoesNotWaitForThePlace(t *testing.T) {
	h, mac, far := twoDevices(t)
	now := time.Now()
	h.SetClock(func() time.Time { return now })
	d, next := newDecider(t), newDecider(t)
	d.where = map[string]string{"mbp": "mbp"}
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	d.hang, next.hang = stuck, stuck
	setClassifier(t, h, true, nil, d.candidate(), next.candidate())
	first := chat(t, h, "整理值班手册", map[string]string{"node": "mac"})
	mac.rest(1)
	turns := 1
	asked := func(d *decider) int {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.wards)
	}
	tell := func(one, other int, atMost time.Duration) {
		t.Helper()
		turns++
		from := time.Now()
		res := chat(t, h, fmt.Sprintf("在 mbp 上补第 %d 节", turns), map[string]string{"thread_id": string(first.ThreadID), "node": "mac"})
		if took := time.Since(from); took > atMost {
			t.Fatalf("waited %s", took)
		}
		if cmd := mac.rest(turns); res.ThreadID != first.ThreadID || res.Queued || !strings.Contains(cmd.UserPrompt, fmt.Sprintf("第 %d 节", turns)) {
			t.Fatalf("%+v %+v", res, cmd)
		}
		if n := mac.count(protocol.MethodDispatchCommand); n != turns {
			t.Fatalf("sent %d times, want %d", n, turns)
		}
		if a, b := asked(d), asked(next); a != one || b != other {
			t.Fatalf("asked %d and %d times, want %d and %d", a, b, one, other)
		}
	}
	const soon = placePatience * 2 / 3
	tell(1, 0, placePatience+soon)
	tell(1, 1, placePatience+soon)
	tell(1, 1, soon) // both are left alone by now
	far.none(t)
	// Once it answers again, the device they name counts again.
	now = now.Add(2 * time.Minute)
	d.mu.Lock()
	d.hang = nil
	d.mu.Unlock()
	res := chat(t, h, "换到 mbp 上再跑一遍", map[string]string{"thread_id": string(first.ThreadID), "node": "mac"})
	if far.dispatched(1); res.ThreadID != first.ThreadID || res.NodeID != far.id {
		t.Fatalf("%+v", res)
	}
}

// With one device and no project there is nothing to choose, and a sentence
// must not take longer for it.
func TestNothingToChooseIsNotAsked(t *testing.T) {
	h, mac := ownerDesk(t)
	if err := h.store.DeleteNode(t.Context(), "nod_test"); err != nil {
		t.Fatal(err)
	}
	d := sorted(t, h)
	d.says(decide.New, "", 0.99)
	a := atHome(t, h, "在 mbp 上跑", nil)
	mac.rest(1)
	chat(t, h, "再跑一次", map[string]string{"thread_id": string(a.ThreadID)})
	mac.dispatched(2)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.wards) != 0 || len(d.asked) != 1 {
		t.Fatalf("%d extra questions, %d others", len(d.wards), len(d.asked))
	}
}

// Plain sentences open in the default project. On a device that has it too, a
// sentence that names the device does so as well.
func TestDefaultProjectOnTheNamedDevice(t *testing.T) {
	h, mac := hostedDesk(t)
	far := newStopDevice(t, h, "macbook-pro")
	d := sorted(t, h)
	d.says(decide.New, "", 0.99)
	d.where = map[string]string{"mbp": "macbook-pro"}
	atHome(t, h, "跑一遍回归，派到 mbp 去做", nil)
	if cmd := far.rest(1); cmd.CWD != "" && cmd.CWD != "." {
		t.Fatalf("%+v", cmd)
	}
	list, err := h.store.ListProjects(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	list[0].Folders = append(list[0].Folders, store.ProjectFolder{NodeID: far.id, Path: "/work/app", VCS: "git"})
	if _, err = h.store.SaveProject(t.Context(), list[0]); err != nil {
		t.Fatal(err)
	}
	atHome(t, h, "跑一遍回归，派到 mbp 去做", nil)
	if cmd := far.dispatched(2); cmd.CWD != "/work/app" {
		t.Fatalf("%+v", cmd)
	}
	mac.none(t)
}

// The old question asks where to deploy. An answer to that question must
// never move the executor or disclose the local path to the other device.
func TestDeploymentTargetIsNotTheExecutorHost(t *testing.T) {
	h, mac, far := twoDevices(t)
	mac.drop()
	mac.runs = []domain.HarnessKind{domain.HarnessCodex}
	mac.git = true
	far.drop()
	far.runs = mac.runs
	far.connect()
	mac.connect()
	first := tell(t, h, "", "检查示例项目", map[string]any{"node": "mac", "harness": "codex", "model": "test-model", "cwd": "/work/near"})
	before := mac.dispatched(1)
	mac.event(before.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": before.CommandID, "cli_session_ref": "original", "worktree_path": "/work/near/copy"})
	mac.rest(1)
	d := sorted(t, h)
	const words = "请在 mbp 上部署示例服务，没有远程工具就说明原因"
	d.where = map[string]string{words: "user wants it done on macbook-pro"}
	probes := far.count(protocol.MethodNodeWorkdirInfo)
	next := tell(t, h, first.ThreadID, words, map[string]any{"node": "mac", "cwd": before.CWD})
	got := mac.dispatched(2)
	if next.NodeID != mac.id || got.Harness != before.Harness || got.Model != before.Model || got.CWD != before.CWD || got.SessionID != before.SessionID || got.ResumeRef != "original" || got.UserPrompt != words || far.count(protocol.MethodNodeWorkdirInfo) != probes {
		t.Fatalf("%+v %+v", next, got)
	}
	far.none(t)
	mac.answers(got, "没有远程工具，未部署")
	if !strings.Contains(openThread(t, h, first.ThreadID).said(), "没有远程工具，未部署") {
		t.Fatal("missing remote tool limitation")
	}
}
