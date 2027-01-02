package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func wantHostChoice(t *testing.T, h *Hub, body map[string]any) hostChoiceError {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/chat/send", body, viaDomain)
	var c hostChoiceError
	if w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &c) != nil || c.Reason == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return c
}

func TestHostChangeNeverProbesAnUnmappedPath(t *testing.T) {
	for _, dir := range []string{"/work/near", "/work/both"} {
		t.Run(dir, func(t *testing.T) {
			h, mac, far := twoDevices(t)
			a := tell(t, h, "", "开工", map[string]any{"node": "mac", "cwd": dir, "harness": "cc"})
			mac.rest(1)
			d := sorted(t, h)
			d.where = map[string]string{"换过去": "macbook-pro"}
			probes := far.count(protocol.MethodNodeWorkdirInfo)
			body := map[string]any{"thread_id": a.ThreadID, "prompt": "换过去继续", "node": "mac", "cwd": dir}
			c := wantHostChoice(t, h, body)
			if c.Current != "mac" || len(c.Hosts) != 2 || !strings.Contains(c.Reason, "仓库目录") || far.count(protocol.MethodNodeWorkdirInfo) != probes {
				t.Fatal(c)
			}
			far.none(t)
			if s, _ := h.store.GetLatestSessionByThread(t.Context(), a.ThreadID); s.ID != a.SessionID {
				t.Fatal(s)
			}
			body["picked_node"] = true
			if c := wantHostChoice(t, h, body); !strings.Contains(c.Reason, "不同") {
				t.Fatal(c)
			}
			body["node"], body["confirmed_host"], body["cwd"] = "macbook-pro", true, "."
			mustSend(t, h, body)
			if got := far.rest(1); got.CWD != "." || !got.OwnDir || got.ResumeRef != "" {
				t.Fatal(got)
			}
		})
	}
}

func TestExecutorNeedsHostChoice(t *testing.T) {
	for _, entry := range []string{"words", "menu", "incompatible pair"} {
		t.Run(entry, func(t *testing.T) {
			h, mac, far := twoDevices(t)
			mac.drop()
			mac.runs = []domain.HarnessKind{domain.HarnessCodex}
			mac.connect()
			project(t, h, "示例", store.ProjectFolder{NodeID: mac.id, Path: "/work/near", RepositoryID: "repo_demo", Remote: "https://example.org/demo.git", VCS: "git"}, store.ProjectFolder{NodeID: far.id, Path: "/work/far", RepositoryID: "repo_demo", Remote: "https://example.org/demo.git", VCS: "git"})
			a := tell(t, h, "", "记录初始需求", map[string]any{"node": "mac", "cwd": "/work/near", "harness": "codex"})
			mac.rest(1)
			d := sorted(t, h)
			d.where = map[string]string{"请接手": "by Claude Code"}
			d.sure = 1
			tell(t, h, a.ThreadID, "查 Claude Code 的配置", nil)
			if got := mac.rest(2); got.Harness != domain.HarnessCodex {
				t.Fatal(got.Harness)
			}
			body := map[string]any{"thread_id": a.ThreadID, "prompt": "请接手", "external_msg_id": "web_choice"}
			if entry != "words" {
				body["harness"] = "cc"
			}
			if entry == "incompatible pair" {
				body["node"], body["picked_node"] = "mac", true
			}
			c := wantHostChoice(t, h, body)
			if !strings.Contains(c.Reason, "没有装 Claude Code") || c.Harness != "cc" || len(c.Hosts) != 1 || c.Hosts[0].Node != "macbook-pro" || c.Hosts[0].Dir != "/work/far" {
				t.Fatal(c)
			}
			far.none(t)
			mac.noMore(2)
			if s, _ := h.store.GetLatestSessionByThread(t.Context(), a.ThreadID); s.ID != a.SessionID {
				t.Fatal(s.ID)
			}
			body["harness"], body["node"], body["picked_node"], body["confirmed_host"] = c.Harness, c.Hosts[0].Node, true, true
			far.drop()
			w := webCall(t, h, "POST", "/api/v1/chat/send", body, viaDomain)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "macbook-pro 不在线") || !strings.Contains(w.Body.String(), "等它连上后再发一次") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			far.none(t)
			mac.noMore(2)
			far.connect()
			res := mustSend(t, h, body)
			if got := far.rest(1); got.Harness != "cc" || got.CWD != "/work/far" || got.ResumeRef != "" || !strings.Contains(got.LedgerBlock, "记录初始需求") || !strings.Contains(res.Notice, "换了设备") {
				t.Fatalf("%+v %+v", res, got)
			}
			mustSend(t, h, body)
			far.noMore(1)
			mac.noMore(2)
		})
	}
}

func TestFeishuHostAndTarget(t *testing.T) {
	h, mac, far := twoDevices(t)
	d := sorted(t, h)
	d.says(decide.New, "", 1)
	tellFeishu(t, h, "om_start", "列检查清单")
	mac.rest(1)
	d.says(decide.Say, "列检查清单", 1)
	d.where = map[string]string{"换到 mbp": "macbook-pro"}
	tellFeishu(t, h, "om_inspect", "在 mbp 上看下磁盘")
	if got := mac.rest(2); !strings.Contains(got.UserPrompt, "磁盘") {
		t.Fatal(got.UserPrompt)
	}
	far.none(t)
	tellFeishu(t, h, "om_move", "换到 mbp 接着做")
	far.rest(1)
	mac.noMore(2)
}

func TestHostChecksLiveCheckout(t *testing.T) {
	for _, same := range []bool{true, false} {
		h, mac, far := twoDevices(t)
		sharedCheckout(t, h, mac, far, "/work/both")
		for _, d := range []*stopDevice{mac, far} {
			d.drop()
			d.git = true
			d.tree = &protocol.CheckoutState{Remote: "git.example/team/shared", Head: "a", Branch: "main"}
			if d == far {
				d.tree.Branch = "topic"
				if !same {
					d.tree.Remote = "git.example/team/replaced"
				}
			}
			d.connect()
		}
		a := tell(t, h, "", "开始核对", map[string]any{"node": "mac", "cwd": "/work/both", "harness": "cc"})
		mac.rest(1)
		d := sorted(t, h)
		d.where = map[string]string{"换到 mbp": "macbook-pro"}
		body := map[string]any{"thread_id": a.ThreadID, "prompt": "换到 mbp 接着做"}
		if !same {
			c := wantHostChoice(t, h, body)
			for _, o := range c.Hosts {
				if o.Node == "macbook-pro" && o.Dir != "" {
					t.Fatal(c)
				}
			}
			far.none(t)
			continue
		}
		res := mustSend(t, h, body)
		if got := far.rest(1); got.CWD != "/work/both" || got.ResumeRef != "" || !strings.Contains(res.Notice, "未同步工作区") {
			t.Fatal(res, got.CWD)
		}
	}
}

func TestHostChangeWaitsForActiveTurn(t *testing.T) {
	h, mac, far := twoDevices(t)
	a := tell(t, h, "", "整理首页", map[string]any{"node": "mac", "harness": "cc"})
	first := mac.dispatched(1)
	mac.begins(first)
	d := sorted(t, h)
	d.says("none", "", 1)
	d.where = map[string]string{"换到 mbp": "macbook-pro"}
	next := tell(t, h, a.ThreadID, "换到 mbp 接着做", map[string]any{"from_chat_page": true, "node": "mac", "harness": "cc"})
	if !next.Held || next.Steered || mac.count(protocol.MethodSteerTurn) != 0 {
		t.Fatal(next)
	}
	far.none(t)
	mac.done(first)
	if got := far.rest(1); got.ThreadID != a.ThreadID || got.Harness != "cc" {
		t.Fatal(got)
	}
	mac.noMore(1)
}

func TestExecutorChoiceKeepsPermissionRemedy(t *testing.T) {
	h := privateTestHub(t)
	old := newStopDevice(t, h, "old", runs(domain.HarnessCC, domain.HarnessCodex), func(d *stopDevice, _ *domain.Node) { d.old = true })
	other := newStopDevice(t, h, "other", runs(domain.HarnessCodex))
	a := tell(t, h, "", "整理清单", map[string]any{"node": "old", "harness": "cc", "permission_mode": "default"})
	old.rest(1)
	c := wantHostChoice(t, h, map[string]any{"thread_id": a.ThreadID, "prompt": "继续", "harness": "codex"})
	if !strings.Contains(c.Reason, "先更新这台设备，或者在网页上换一档权限再发") || len(c.Hosts) != 1 || c.Hosts[0].Node != "other" {
		t.Fatalf("%+v", c)
	}
	old.noMore(1)
	other.none(t)
}

// The button that has a note go on quotes the note. What Alex wrote in there about a device
// or a stop is no order of his. The same words typed by him are.
func TestGoingOnWithANoteNamesNothing(t *testing.T) {
	h, mac, far := twoDevices(t)
	a := tell(t, h, "", "整理首页", map[string]any{"node": "mac", "harness": "cc"})
	mac.rest(1)
	d := sorted(t, h)
	d.where = map[string]string{"换到 mbp": "macbook-pro"}
	const note = "继续处理「换到 mbp 要你当面说」"
	tell(t, h, a.ThreadID, note, map[string]any{"goes_on": true})
	if got := mac.dispatched(2); !strings.Contains(got.UserPrompt, note) {
		t.Fatal(got.UserPrompt)
	}
	far.none(t)

	d.says(decide.Stop, "", 1)
	req := SendRequest{Prompt: "继续处理「先停一下」", ownerBinding: webOwner, GoesOn: true}
	if before := len(d.questions()); saysStop(t.Context(), h, &req, a.ThreadID) || len(d.questions()) != before {
		t.Fatal("a note stopped the work")
	}
	if req.GoesOn = false; !saysStop(t.Context(), h, &req, a.ThreadID) {
		t.Fatal("his own words no longer stop it")
	}
}
