package hub

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// repoDesk has two devices, and a classifier that knows which words mean which
// repository. Work that names no device goes to the first one.
func repoDesk(t *testing.T, means map[string]string) (h *Hub, mac, far *stopDevice, d *decider) {
	t.Helper()
	h, mac, far = twoDevices(t)
	d = sorted(t, h)
	d.says(decide.New, "", 0.99)
	d.where = means
	return h, mac, far, d
}

func TestWorkGoesWhereTheRepositoryIs(t *testing.T) {
	const words = "todo-cli 里最大的三个文件是哪些"
	for name, tell := range map[string]func(t *testing.T, h *Hub) SendResult{
		"home page":          func(t *testing.T, h *Hub) SendResult { return atHome(t, h, words, nil) },
		"a new conversation": func(t *testing.T, h *Hub) SendResult { return chat(t, h, words, nil) },
		"private site": func(t *testing.T, h *Hub) SendResult {
			return speak(t, h, "/api/v1/intake/send", map[string]string{"prompt": words, "tier": "workhorse"}, viaDomain)
		},
		"Feishu": func(t *testing.T, h *Hub) SendResult { return tellFeishu(t, h, "om_told", words) },
	} {
		t.Run(name, func(t *testing.T) {
			h, mac, far, _ := repoDesk(t, map[string]string{"todo-cli": "todo-cli"})
			onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{mac: {checkout("/work/near", "")}, far: {checkout("/work/todo-cli", "")}})
			res := tell(t, h)
			cmd := far.dispatched(1)
			if res.NodeID != far.id || cmd.CWD != "." || !strings.Contains(cmd.LedgerBlock, "这台设备上「todo-cli」在 /work/todo-cli") {
				t.Fatalf("%+v\n%s", res, cmd.LedgerBlock)
			}
			mac.none(t)
		})
	}
}

// Online is one condition, having the repository another. Whoever meets both may
// take it.
func TestRepositoryOnBothDevices(t *testing.T) {
	h, mac, far, _ := repoDesk(t, map[string]string{"todo-cli": "todo-cli"})
	both := []protocol.RepositoryIdentity{checkout("/work/todo-cli", "github.com/me/todo-cli")}
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{mac: both, far: both})
	chat(t, h, "todo-cli 的测试怎么跑", nil)
	mac.rest(1)
	far.none(t)
	h.slots.cap = 1
	chat(t, h, "占着", map[string]string{"node": "mac"})
	mac.dispatched(2)
	chat(t, h, "todo-cli 的测试怎么跑", nil)
	far.rest(1)
	mac.drop()
	chat(t, h, "todo-cli 的测试怎么跑", nil)
	far.dispatched(2)
}

func TestRepositoryNoDeviceHas(t *testing.T) {
	h, mac, far, d := repoDesk(t, map[string]string{"todo-cli": "todo-cli"})
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{mac: {checkout("/work/near", "")}, far: {checkout("/work/far", "")}})
	chat(t, h, "todo-cli 的测试怎么跑", nil)
	mac.dispatched(1)
	far.none(t)
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, options := range d.wards {
		for _, means := range options {
			if strings.Contains(means, "repository") {
				t.Errorf("asked about a repository although no name is in the sentence: %s", means)
			}
		}
	}
}

// The name says nothing by itself. Unless the classifier is sure that the work
// is in there, the sentence goes where it would have gone.
func TestNameOfARepositoryAloneMovesNothing(t *testing.T) {
	h, mac, far, d := repoDesk(t, nil)
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/web", "")}})
	atHome(t, h, "web 开发入门看什么书", nil)
	mac.rest(1)
	setClassifier(t, h, false, nil, d.candidate())
	atHome(t, h, "web 的测试怎么跑", nil)
	mac.rest(2)
	far.none(t)
}

func TestRepositoryOnlyWhereNobodyIsOnline(t *testing.T) {
	h, mac, far, _ := repoDesk(t, map[string]string{"todo-cli": "todo-cli"})
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/todo-cli", "")}})
	first := chat(t, h, "今天周几", nil)
	mac.rest(1)
	far.drop()
	got := refusedAt(t, h, map[string]any{"prompt": "todo-cli 的测试怎么跑", "harness": "fake"})
	if !strings.Contains(got, "「todo-cli」这个仓库在 macbook-pro 上，它现在不在线。等它连上后再发一次") {
		t.Error(got)
	}
	if n := mac.count(protocol.MethodDispatchCommand); n != 1 {
		t.Fatalf("mac got %d turns", n)
	}
	// In a conversation there is somebody to say so.
	chat(t, h, "todo-cli 的测试怎么跑", map[string]string{"thread_id": string(first.ThreadID)})
	if cmd := mac.rest(2); !strings.Contains(cmd.LedgerBlock, "「todo-cli」只在 macbook-pro 上，现在不在线") || !strings.Contains(cmd.LedgerBlock, "告诉本人要等哪台设备连上") {
		t.Fatal(cmd.LedgerBlock)
	}
	far.connect()
	chat(t, h, "todo-cli 的测试怎么跑", nil)
	far.dispatched(1)
}

func TestTwoRepositoriesOfOneName(t *testing.T) {
	h, mac, far, d := repoDesk(t, map[string]string{"博客的 api": "github.com/blog/api", "商城的 api": "github.com/shop/api"})
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{
		mac: {checkout("/work/api", "github.com/shop/api")},
		far: {checkout("/work/api", "github.com/blog/api")}})
	chat(t, h, "博客的 api 里有几个接口", nil)
	cmd := far.rest(1)
	if !strings.Contains(cmd.LedgerBlock, "（mac 上还有一个同名的，不一定是同一个，说的是那个就用 alex_go_to_repository 换过去）") {
		t.Error(cmd.LedgerBlock)
	}
	chat(t, h, "商城的 api 里有几个接口", nil)
	mac.rest(1)
	d.mu.Lock()
	defer d.mu.Unlock()
	var options []string
	for _, ward := range d.wards {
		options = slices.AppendSeq(options, maps.Values(ward))
	}
	if all := strings.Join(options, "\n"); !strings.Contains(all, "remote=github.com/shop/api") || !strings.Contains(all, "device=macbook-pro") {
		t.Errorf("nothing tells them apart:\n%s", all)
	}
}

// It cannot tell which of the two is meant, but that it is one of them. A third
// device, which has none, is no place for it.
func TestEitherRepositoryIsBetterThanNone(t *testing.T) {
	h, mac, far := twoDevices(t)
	third := newStopDevice(t, h, "nas")
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{
		third: {checkout("/work/api", "github.com/shop/api")},
		far:   {checkout("/work/api", "github.com/blog/api")}})
	p := placesToName(t.Context(), h, SendRequest{Prompt: "api 仓库最近谁改得最多"}, "")
	var req SendRequest
	p.heed(&req, map[string]decide.Answer{decide.Repository: {Choice: "R1", Sure: 0.5, Odds: map[string]float64{"R1": 0.5, "R2": 0.45, "unsaid": 0.05}}})
	if req.Repository == nil || len(req.Repository.Nodes) != 2 || slices.Contains(req.Repository.Nodes, mac.id) {
		t.Fatalf("%+v", req.Repository)
	}
	req = SendRequest{}
	p.heed(&req, map[string]decide.Answer{decide.Repository: {Choice: "R1", Sure: 0.5, Odds: map[string]float64{"R1": 0.5, "unsaid": 0.45, "R2": 0.05}}})
	if req.Repository != nil {
		t.Fatalf("unsure whether it is about one at all: %+v", req.Repository)
	}
}

// What the owner says about the device or the directory goes first.
func TestRepositoryDoesNotOverruleWhatWasSet(t *testing.T) {
	h, mac, far, _ := repoDesk(t, map[string]string{"todo-cli": "todo-cli", "放 mbp 上": "mbp"})
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/todo-cli", "")}})
	atHome(t, h, "todo-cli 的测试怎么跑", map[string]string{"node": "mac"})
	if cmd := mac.rest(1); !strings.Contains(cmd.LedgerBlock, "在线的 macbook-pro 上有") {
		t.Error(cmd.LedgerBlock)
	}
	atHome(t, h, "todo-cli 的测试怎么跑", map[string]string{"cwd": "/work/near"})
	mac.rest(2)
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{mac: {checkout("/work/todo-cli", "")}})
	atHome(t, h, "todo-cli 的测试跑一遍，放 mbp 上", nil)
	far.dispatched(1)
}

// The default project is for a sentence that says nothing about where.
func TestRepositoryIsNotSoughtInTheDefaultProject(t *testing.T) {
	h, mac, far, _ := repoDesk(t, map[string]string{"todo-cli": "todo-cli"})
	mac.drop()
	mac.dirs = append(mac.dirs, hostedRepo)
	mac.connect()
	id := project(t, h, "app", store.ProjectFolder{NodeID: mac.id, Path: hostedRepo, VCS: "git"})
	if err := h.store.SetProjectPolicy(t.Context(), id, &store.ProjectPolicy{NodeID: mac.id, Repository: hostedRepo, Check: "regression", Finish: "commit", Branch: "main", Default: true}); err != nil {
		t.Fatal(err)
	}
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/todo-cli", "")}})
	atHome(t, h, "todo-cli 的测试怎么跑", nil)
	if cmd := far.rest(1); cmd.CWD != "." {
		t.Fatalf("%+v", cmd)
	}
	atHome(t, h, "起草发布说明", nil)
	if cmd := mac.dispatched(1); cmd.CWD != hostedRepo {
		t.Fatalf("%+v", cmd)
	}
}

func TestConversationGoesWhereTheRepositoryIs(t *testing.T) {
	for name, tc := range map[string]struct {
		cwd   string
		moves bool
	}{"it is in no directory": {".", true}, "it is at work in one": {"/work/near", false}} {
		t.Run(name, func(t *testing.T) {
			h, mac, far, d := repoDesk(t, map[string]string{"todo-cli": "todo-cli"})
			onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/todo-cli", "")}})
			first := chat(t, h, "整理值班手册", map[string]string{"cwd": tc.cwd})
			mac.rest(1)
			d.says(decide.Say, "整理值班手册", 0.99)
			res := atHome(t, h, "todo-cli 里有没有现成的模板", nil)
			if res.ThreadID != first.ThreadID {
				t.Fatalf("%+v", res)
			}
			if tc.moves {
				if cmd := far.dispatched(1); !strings.Contains(cmd.LedgerBlock, "整理值班手册") {
					t.Fatalf("it goes on without what was said: %s", cmd.LedgerBlock)
				}
				return
			}
			if cmd := mac.dispatched(2); cmd.CWD != tc.cwd || !strings.Contains(cmd.LedgerBlock, "alex_go_to_repository") {
				t.Fatalf("%+v", cmd)
			}
			far.none(t)
		})
	}
}

// Asked which conversation they mean, the owner does not have to say again what
// it is about.
func TestNamedRepositoryOutlivesTheQuestion(t *testing.T) {
	h, mac, far, d := repoDesk(t, map[string]string{"todo-cli": "todo-cli"})
	d.says(decide.Say, "整理值班手册", 0.5)
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{far: {checkout("/work/todo-cli", "")}})
	chat(t, h, "整理值班手册", nil)
	mac.rest(1)
	res := atHome(t, h, "todo-cli 的测试跑一遍", nil)
	if res.Asking == nil {
		t.Fatalf("%+v", res)
	}
	if code, body := pick(t, h, res.Asking.ID, decide.New, nil); code != 200 {
		t.Fatal(code, body)
	}
	far.dispatched(1)
}
