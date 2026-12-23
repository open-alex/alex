package hub

import (
	"strings"
	"testing"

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
	if res := chat(t, h, "提一下 mbp 的充电器", map[string]string{"thread_id": string(run.ThreadID), "node": "mac"}); !res.Steered {
		t.Fatalf("%+v", res)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.wards) != 0 {
		t.Fatal("asked about words that go to a running turn anyway")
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
	if res = atHome(t, h, "账单服务项目里跑一下测试", nil); res.NodeID != mac.id || res.Asking != nil {
		t.Fatalf("%+v", res)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.wards) != 0 {
		t.Fatal("asked while it is off")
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
