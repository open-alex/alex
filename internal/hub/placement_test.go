package hub

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// twoDevices is a desk with the device Alex runs on and a second one that has a
// display, each with a directory of its own and one they share.
func twoDevices(t *testing.T) (h *Hub, mac, far *stopDevice) {
	t.Helper()
	h, mac = ownerDesk(t)
	if err := h.store.DeleteNode(t.Context(), "nod_test"); err != nil {
		t.Fatal(err)
	}
	mac.drop()
	mac.dirs = []string{"/work/near", "/work/both"}
	mac.connect()
	far = newStopDevice(t, h, "macbook-pro", func(d *stopDevice, n *domain.Node) {
		d.dirs = []string{"/work/far", "/work/both", "/home/macbook-pro/app"}
		n.Labels = map[string]string{"display": "yes", "alias": "mbp、银色那台", "host": "silver.local"}
	})
	if _, err := h.UpdateRuntimeConfig(t.Context(), domain.RuntimeConfig{DefaultNode: "mac"}); err != nil {
		t.Fatal(err)
	}
	return h, mac, far
}

func (d *stopDevice) none(t *testing.T) {
	t.Helper()
	time.Sleep(50 * time.Millisecond)
	if n := d.count(protocol.MethodDispatchCommand); n != 0 {
		t.Errorf("%s got %d turns", d.id, n)
	}
}

// refusedAt is what the page shows for work that was not sent.
func refusedAt(t *testing.T, h *Hub, body map[string]any) string {
	t.Helper()
	before := threadCount(t, h)
	w := webCall(t, h, "POST", "/api/v1/chat/send", body, viaLocal)
	if w.Code < 400 {
		t.Fatalf("%v went out: %s", body, w.Body)
	}
	if n := threadCount(t, h); n != before {
		t.Errorf("%v left a conversation behind", body)
	}
	return strings.TrimSpace(w.Body.String())
}

func TestWorkGoesWhereItsDirectoryIs(t *testing.T) {
	h, mac, far := twoDevices(t)
	for i, more := range []map[string]string{{}, {"tier": "workhorse", "harness": ""}, {"permission_mode": "plan"}} {
		more["cwd"] = "/work/far"
		chat(t, h, "只在那台有的目录", more)
		if cmd := far.dispatched(i + 1); cmd.CWD != "/work/far" {
			t.Fatalf("%+v", cmd)
		}
		far.rest(i + 1)
	}
	mac.none(t)
	// Its own home is something only the device knows.
	a := chat(t, h, "写了 ~ 的目录", map[string]string{"cwd": "~/app"})
	if cmd := far.rest(4); cmd.CWD != "/home/macbook-pro/app" {
		t.Fatalf("%+v", cmd)
	}
	chat(t, h, "接着说", map[string]string{"cwd": "~/app", "thread_id": string(a.ThreadID)})
	if cmd := far.rest(5); cmd.CWD != "/home/macbook-pro/app" {
		t.Fatalf("%+v", cmd)
	}
	// Where both have it, the device the owner picked goes first.
	chat(t, h, "两台都有的目录", map[string]string{"cwd": "/work/both"})
	mac.rest(1)
	chat(t, h, "两台都有的目录", map[string]string{"cwd": "/work/both", "tier": "workhorse", "harness": ""})
	mac.rest(2)
	// While it is full, there is no need to wait for it.
	h.slots.cap = 1
	chat(t, h, "占着", map[string]string{"node": "mac"})
	mac.dispatched(3)
	chat(t, h, "两台都有的目录", map[string]string{"cwd": "/work/both"})
	far.dispatched(6)
}

func TestNoDeviceHasTheDirectory(t *testing.T) {
	h, mac, far := twoDevices(t)
	if got := refusedAt(t, h, map[string]any{"prompt": "跑测试", "harness": "fake", "cwd": "/work/none"}); !strings.Contains(got, "两台设备上都没有这个目录：/work/none") {
		t.Error(got)
	}
	if got := refusedAt(t, h, map[string]any{"prompt": "跑测试", "tier": "workhorse", "cwd": "/work/none", "permission_mode": "plan"}); !strings.Contains(got, "两台设备上都没有这个目录：/work/none") {
		t.Error(got)
	}
	if got := refusedAt(t, h, map[string]any{"prompt": "跑测试", "harness": "fake", "node": "macbook-pro", "cwd": "/work/near"}); !strings.Contains(got, "macbook-pro 上没有这个目录：/work/near") {
		t.Error(got)
	}
	far.drop()
	got := refusedAt(t, h, map[string]any{"prompt": "跑测试", "harness": "fake", "cwd": "/work/far"})
	if !strings.Contains(got, "mac 上没有这个目录：/work/far") || !strings.Contains(got, "macbook-pro 不在线") {
		t.Error(got)
	}
	mac.none(t)
	far.none(t)
}

// A directory that is not there or out of bounds says nothing about the executor.
func TestMissingDirectoryIsNoFaultOfTheExecutor(t *testing.T) {
	for class, said := range map[string]string{"no_workdir": "没有这个目录：/work/none", "policy_blocked": "这个目录不在这台设备限定的范围里：/work/none", "not_ready": "未能核实中断前的工作区，停止自动续做"} {
		h, mac := ownerDesk(t) // a device that cannot tell beforehand
		res := chat(t, h, "跑测试", map[string]string{"cwd": "/work/none"})
		cmd := mac.dispatched(1)
		mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": class, "message": said}))
		if h.circuit.IsBlocked(mac.id, domain.HarnessFake) {
			t.Errorf("%s: the device rests although nothing is wrong with it", class)
		}
		v := openThread(t, h, res.ThreadID)
		for _, stop := range explainStops(v.Messages, false) {
			if stop.Detail != said || stop.Open == (class == "no_workdir") || strings.Contains(stop.Why, "执行器") {
				t.Errorf("%s: the page is told %+v", class, stop)
			}
		}
		if len(explainStops(v.Messages, false)) != 1 {
			t.Errorf("%s: %s", class, v.said())
		}
	}
}

func project(t *testing.T, h *Hub, name string, folders ...store.ProjectFolder) string {
	t.Helper()
	id, err := h.store.SaveProject(t.Context(), store.Project{Name: name, Folders: folders})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func missionIn(t *testing.T, h *Hub, project string) domain.MissionID {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/missions", map[string]string{"project_id": project, "title": "对账", "goal": "对账"}, viaLocal)
	var v struct{ Mission domain.Mission }
	if w.Code >= 300 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Mission.ID == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return v.Mission.ID
}

func instruct(t *testing.T, h *Hub, mid domain.MissionID, text string) (item store.MissionMailboxItem) {
	t.Helper()
	w := webCall(t, h, "POST", "/api/v1/missions/"+string(mid)+"/instruct", map[string]string{"instruction": text, "tier": "workhorse"}, viaLocal)
	var v struct {
		Item store.MissionMailboxItem `json:"item"`
	}
	if w.Code >= 300 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	return v.Item
}

func TestMissionWorksWhereItsProjectIs(t *testing.T) {
	h, mac, far := twoDevices(t)
	billing := missionIn(t, h, project(t, h, "账单服务", store.ProjectFolder{NodeID: far.id, Path: "/work/far"}))
	instruct(t, h, billing, "就按上面说的做")
	cmd := far.dispatched(1)
	if cmd.CWD != "/work/far" {
		t.Fatalf("%+v", cmd)
	}
	if th, err := h.store.GetThread(t.Context(), cmd.ThreadID); err != nil || th.Title != "对账" {
		t.Fatalf("called %q, which tells nobody what it is about: %v", th.Title, err)
	}
	mac.none(t)
	far.rest(1)
	far.drop()
	if it := instruct(t, h, billing, "核对八月的账"); it.Status != "failed" || it.Error != "「账单服务」的目录在 macbook-pro 上，它现在不在线。等它连上后再发一次" {
		t.Fatalf("%+v", it)
	}
	// What is in the queue already waits for the device. It is no failed attempt.
	queued, _, err := h.store.EnqueueMissionMailbox(t.Context(), billing, store.MissionMailboxItem{Instruction: "核对九月的账", Harness: "fake", Status: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	// A delayed end-of-turn wake may run after the node disconnected.
	// It must follow the same eligibility check as the scheduler.
	goOn(t.Context(), h, cmd.ThreadID, billing)
	h.drainPendingMissions(t.Context())
	items, err := h.store.ListMissionMailbox(t.Context(), billing)
	if err != nil || !slices.ContainsFunc(items, func(it store.MissionMailboxItem) bool {
		return it.ID == queued.ID && it.Status == "pending" && it.StartedAt == nil && it.Error == ""
	}) {
		t.Fatalf("offline wake consumed the queue: %+v (%v)", items, err)
	}
	if failures, err := h.store.GetMissionFailureCount(t.Context(), billing); err != nil || failures != 1 {
		t.Fatalf("only the direct offline request should fail: %d (%v)", failures, err)
	}
	mac.none(t)
	far.connect()
	h.drainPendingMissions(t.Context())
	if cmd := far.dispatched(2); cmd.CWD != "/work/far" || cmd.CommandID != queued.ID {
		t.Fatalf("wrong placement for %s: %+v", queued.ID, cmd)
	}
	far.noMore(2)

	// Two repositories on two devices: the main one counts.
	id := project(t, h, "登录网关",
		store.ProjectFolder{NodeID: far.id, Path: "/work/docs", RepositoryID: "repo_docs", Remote: "https://example.org/docs.git", VCS: "git"},
		store.ProjectFolder{NodeID: mac.id, Path: "/work/near", RepositoryID: "repo_gateway", Remote: "https://example.org/gateway.git", VCS: "git"})
	list, err := h.store.ListProjects(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p := list[slices.IndexFunc(list, func(p store.Project) bool { return p.ID == id })]
	for i := range p.Repositories {
		p.Repositories[i].Primary = strings.Contains(p.Repositories[i].Remote, "gateway")
	}
	if _, err = h.store.SaveProject(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	instruct(t, h, missionIn(t, h, id), "加个限流")
	if cmd := mac.dispatched(1); cmd.CWD != "/work/near" {
		t.Fatalf("%+v", cmd)
	}
}

func TestWhatIsMissingIsNamed(t *testing.T) {
	h, _, far := twoDevices(t)
	far.drop()
	far.runs = []domain.HarnessKind{domain.HarnessFake}
	far.connect()
	for _, tc := range []struct {
		body map[string]any
		want []string
		not  string
	}{
		{map[string]any{"harness": "fake", "labels": map[string]string{"display": "no"}}, []string{"没有带「display=no」标签的设备"}, "执行器"},
		{map[string]any{"tier": "workhorse", "labels": map[string]string{"display": "no"}}, []string{"没有带「display=no」标签的设备"}, "执行器"},
		{map[string]any{"harness": "codex"}, []string{"设备都没有装 Codex"}, "在线的"},
		{map[string]any{"harness": "agy", "labels": map[string]string{"display": "yes"}}, []string{"macbook-pro 上没有装 Antigravity"}, "都没有"},
		{map[string]any{"harness": "agy", "labels": map[string]string{"display": "no"}}, []string{"没有带「display=no」标签的设备"}, "执行器"},
		{map[string]any{"harness": "agy", "node": "macbook-pro"}, []string{"macbook-pro 上没有装 Antigravity"}, "都没有"},
		{map[string]any{"harness": "fake", "node": "nas"}, []string{"没有叫「nas」的设备"}, "执行器"},
	} {
		tc.body["prompt"] = "跑测试"
		got := refusedAt(t, h, tc.body)
		for _, want := range tc.want {
			if !strings.Contains(got, want) || strings.Contains(got, "NO_CAPABLE") || strings.Contains(got, tc.not) {
				t.Errorf("%v: %s", tc.body, got)
			}
		}
	}
	far.drop()
	if got := refusedAt(t, h, map[string]any{"prompt": "跑测试", "harness": "fake", "node": "macbook-pro"}); !strings.Contains(got, "macbook-pro 不在线") {
		t.Error(got)
	}
	if got := refusedAt(t, h, map[string]any{"prompt": "截图", "harness": "fake", "labels": map[string]string{"display": "yes"}}); !strings.Contains(got, "带「display=yes」标签的 macbook-pro 不在线") {
		t.Error(got)
	}
	h.nodes.DisconnectNode("nod_mac")
	if got := refusedAt(t, h, map[string]any{"prompt": "跑测试", "harness": "fake"}); !strings.Contains(got, "设备都不在线") {
		t.Error(got)
	}
	// Others than the page look for the code.
	w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "跑测试", "harness": "fake"}, func(r *http.Request) { r.Header.Del("X-Alex-Web") })
	if !strings.Contains(w.Body.String(), "[NO_CAPABLE]") {
		t.Error(w.Body)
	}
}

// Work that hits a limit goes on elsewhere only where its directory is.
func TestLimitDoesNotLeadAwayFromTheDirectory(t *testing.T) {
	for dir, at := range map[string]string{"/work/near": "nod_mac", "/work/both": "nod_macbook-pro"} {
		t.Run(dir, func(t *testing.T) {
			h, mac, far := twoDevices(t)
			sharedCheckout(t, h, mac, far, "/work/both")
			w := webCall(t, h, "PUT", "/api/v1/tiers/workhorse", map[string]any{"candidates": []map[string]any{
				{"harness": "cc", "allowed_node_ids": []string{"mac"}}, {"harness": "agy", "allowed_node_ids": []string{"macbook-pro"}}, {"harness": "fake", "allowed_node_ids": []string{"mac"}},
			}, "is_default": true}, nil)
			if w.Code != 200 {
				t.Fatal(w.Body)
			}
			chat(t, h, "跑测试", map[string]string{"tier": "workhorse", "harness": "", "cwd": dir, "node": "mac", "permission_mode": "bypass"})
			cmd := mac.dispatched(1)
			mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "limit"}))
			next := map[string]*stopDevice{"nod_mac": mac, "nod_macbook-pro": far}[at]
			n := 1
			if next == mac {
				n = 2
			}
			if cmd := next.dispatched(n); cmd.CWD != dir {
				t.Fatalf("%+v", cmd)
			}
		})
	}
}

// A conversation that moves to another device works in that device's copy of
// the same repository.
func TestMovingTakesTheRepositoryAlong(t *testing.T) {
	h, mac, far := twoDevices(t)
	project(t, h, "账单服务",
		store.ProjectFolder{NodeID: mac.id, Path: "/work/near", RepositoryID: "repo_billing", Remote: "https://example.org/billing.git", VCS: "git"},
		store.ProjectFolder{NodeID: far.id, Path: "/work/far", RepositoryID: "repo_billing", Remote: "https://example.org/billing.git", VCS: "git"})
	on := map[string]string{"cwd": "/work/near", "node": "mac"}
	a := chat(t, h, "跑测试", on)
	mac.rest(1)
	moved := maps.Clone(on)
	moved["thread_id"], moved["node"] = string(a.ThreadID), "macbook-pro"
	chat(t, h, "换台机器再跑一遍", moved)
	if cmd := far.dispatched(1); cmd.CWD != "/work/far" {
		t.Fatalf("%+v", cmd)
	}
}

func TestExplicitUnbindAndOmission(t *testing.T) {
	h, mac := hostedDesk(t)
	a := tell(t, h, "", "先绑定", map[string]any{"node": "mac", "harness": "cc", "cwd": hostedRepo})
	mac.rest(1)
	tell(t, h, a.ThreadID, "沿用", nil)
	if got := mac.rest(2); got.CWD != hostedRepo {
		t.Fatal(got.CWD)
	}
	tell(t, h, a.ThreadID, "换到独立目录", map[string]any{"cwd": "."})
	if got := mac.rest(3); got.CWD != "." || !got.OwnDir || got.ResumeRef != "" || got.Copy != "" || slices.Contains(got.ScopeRoots, hostedRepo) {
		t.Fatalf("%+v", got)
	}
	tell(t, h, a.ThreadID, "继续", nil)
	if got := mac.rest(4); got.CWD != "." {
		t.Fatal(got.CWD)
	}
	tell(t, h, "", "新对话也不绑定", map[string]any{"cwd": ".", "node": "mac", "harness": "cc"})
	if got := mac.rest(5); got.CWD != "." || !got.OwnDir {
		t.Fatal(got.CWD)
	}
}

// Tests of failover rely on an actual shared repository, not a path collision.
func sharedCheckout(t *testing.T, h *Hub, a, b *stopDevice, path string) {
	t.Helper()
	var state repositoryState
	for _, d := range []*stopDevice{a, b} {
		state.Nodes = append(state.Nodes, repositoryNode{Node: d.id, Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{{Path: path, Main: path, Remote: "git.example/team/shared"}}}})
	}
	raw, _ := json.Marshal(state)
	if err := h.store.SetSystemState(t.Context(), mapKey, string(raw)); err != nil {
		t.Fatal(err)
	}
}
