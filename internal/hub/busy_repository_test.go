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

const repoQuestion = "单独读乙仓的 README，列出支持的文件格式"

type repoQueue struct {
	*deskRig
	atDesk   bool
	first    protocol.DispatchCommandParams
	projects map[string]string
	d        *decider
}

func newRepoQueue(t *testing.T, desk bool, hook func(protocol.WireMessage) any, configure ...func(*stopDevice, *domain.Node)) *repoQueue {
	t.Helper()
	h := newTestHub(t)
	h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	r := &repoQueue{deskRig: &deskRig{T: t, h: h}, atDesk: desk, projects: map[string]string{}}
	folders := map[string]protocol.RepositoryIdentity{}
	for _, name := range []string{"a", "b", "alias", "linked", "a/nested"} {
		dir := "/work/" + name
		repo := protocol.RepositoryIdentity{Path: dir, Main: dir, Remote: "example.invalid/team/" + name}
		if name == "alias" {
			repo.Remote = "example.invalid/team/a"
		}
		if name == "linked" {
			repo.Main = "/work/a"
		}
		folders[dir] = repo
	}
	r.mac = newStopDevice(t, h, "mac", runs(domain.HarnessCodex), func(d *stopDevice, n *domain.Node) {
		d.projectDirs, d.rights = true, true
		for _, setup := range configure {
			setup(d, n)
		}
		d.dirs = []string{}
		d.answer = func(msg protocol.WireMessage) any {
			if hook != nil {
				if v := hook(msg); v != nil {
					return v
				}
			}
			switch msg.Method {
			case protocol.MethodProjectDir:
				var q protocol.ProjectDirRequest
				_ = json.Unmarshal(msg.Params, &q)
				repo, ok := folders[q.Path]
				if !q.InspectOnly || !ok {
					return &protocol.WireError{Code: protocol.CodeNotOpened}
				}
				return protocol.ProjectDirResult{Path: q.Path, Roots: []string{"/work"}, VCS: "git", GitRoot: q.Path, Identity: &repo}
			case protocol.MethodNodeWorkdirInfo:
				var q protocol.WorkdirInfo
				_ = json.Unmarshal(msg.Params, &q)
				repo, ok := folders[q.Dir]
				return protocol.WorkdirInfo{Dir: q.Dir, GitRoot: q.Dir, Repository: repo.Main + "/.git", Exists: &ok}
			}
			return nil
		}
	})
	for path, repo := range folders {
		name := strings.TrimPrefix(path, "/work/")
		id, err := h.store.SaveProject(t.Context(), store.Project{Name: name, Folders: []store.ProjectFolder{{NodeID: r.mac.id, Path: path, GitRoot: path, VCS: "git", RepositoryID: repo.ID(r.mac.id), Remote: repo.Remote}}})
		if err != nil {
			t.Fatal(err)
		}
		r.projects[name] = id
	}
	if desk {
		if err := switchDesk(t.Context(), h, true); err != nil {
			t.Fatal(err)
		}
	}
	r.desk = r.send("核对甲仓的版本记录", "a", "first", nil).ThreadID
	r.first = r.mac.dispatched(1)
	r.mac.begins(r.first)
	r.d = sorted(t, h)
	r.d.busyAnswer(repoQuestion, "独立且自足", "仅查询一个明确指定的本地仓库", .99)
	return r
}

func (r *repoQueue) send(text, repo, key string, more map[string]any) SendResult {
	r.Helper()
	body := map[string]any{"external_msg_id": key, "harness": "codex", "permission_mode": "plan"}
	if repo != "" {
		body["project_id"] = r.projects[repo]
		body["cwd"] = "/work/" + repo
	}
	for k, v := range more {
		body[k] = v
	}
	// New intake rotates seats when busy. Pin replies to the active conversation.
	if r.atDesk && r.desk == "" {
		return r.says(text, body)
	}
	return tell(r.T, r.h, r.desk, text, body)
}

func TestBusyRepositoryTransfer(t *testing.T) {
	for _, desk := range []bool{true, false} {
		t.Run(map[bool]string{true: "desk", false: "chat"}[desk], func(t *testing.T) {
			r := newRepoQueue(t, desk, nil)
			if !r.send(repoQuestion, "b", "second", map[string]any{"scope_roots": []string{"/work/b"}}).Held {
				t.Fatal("skipped queue")
			}
			f := decidedWord(t, r.h, "second")
			if f.Status != store.FollowupApart || f.MovedTo == "" || !strings.Contains(f.Decision, r.projects["b"]) {
				t.Fatalf("decision: %s %s", f.Status, f.Decision)
			}
			b := r.mac.dispatched(2)
			project, err := r.h.store.FiledThreads(t.Context(), []domain.ThreadID{b.ThreadID})
			if err != nil || project[b.ThreadID].Project != r.projects["b"] || b.ThreadID != f.MovedTo || b.ThreadID == r.desk || b.Desk || b.PermissionMode != domain.PermPlan || b.CWD != "/work/b" ||
				!slices.Equal(b.ScopeRoots, []string{b.CWD}) || b.UserPrompt != repoQuestion || b.CommandID != f.Turn {
				t.Fatalf("bad child: %+v %+v %v", b, project, err)
			}
			t.Logf("parent=%s target=%s project=%s cwd=%s scope=%v permission=%s link=/c/%s decision=%s", r.desk, r.mac.id, project[b.ThreadID].Project, b.CWD, b.ScopeRoots, b.PermissionMode, f.MovedTo, f.Decision)
			r.mac.begins(b)
			for _, name := range []string{"alex_write_file_scoped", "alex_session_send"} {
				got := r.h.gateway.Handle(t.Context(), protocol.MCPProxyRequest{SessionID: b.SessionID, NodeID: r.mac.id, ToolName: name, Arguments: []byte(`{"path":"/work/b/file","content":"test"}`)})
				if got.Allowed || got.NeedsAsk || !strings.Contains(got.Reason, "plan mode") {
					t.Fatalf("%s: %+v", name, got)
				}
			}
			r.send(repoQuestion, "b", "third", nil)
			if other := decidedWord(t, r.h, "third"); other.Status != store.FollowupHeld || !strings.Contains(other.Decision, "共用") {
				t.Fatal(other.Decision)
			}
			r.mac.drop()
			next := restarted(t, r.h)
			r.mac.serve(next)
			r.mac.connect(r.first.SessionID, b.SessionID)
			flushAll(t, next)
			view := followupsIn(t.Context(), next, r.desk)
			if len(view) != 2 || view[0].MovedTo != b.ThreadID || view[0].Decision != f.Decision || view[1].Status != "held" {
				t.Fatal(view)
			}
			r.h = next
			if got := r.send(repoQuestion, "b", "second", nil); got.RouteAction != "moved" {
				t.Fatal(got)
			}
			r.mac.noMore(2)
		})
	}
}

func TestBusyRepositoryConservative(t *testing.T) {
	for _, tc := range []struct {
		name, repo, why string
		more            map[string]any
	}{
		{"same", "a", "共用", nil}, {"same-origin", "alias", "共用", nil}, {"worktree", "linked", "共用", nil}, {"nested", "a/nested", "共用", nil},
		{"unknown", "", "无法核实", nil}, {"wide", "b", "无法核实", map[string]any{"scope_roots": []string{"/work"}}},
		{"write", "b", "指定资源", map[string]any{"write_intent": true}},
		{"mismatch", "b", "无法核实", map[string]any{"cwd": "/work/a"}},
		{"shared-project", "a", "核实", nil}, {"prior-queued", "b", "排队消息", nil}, {"low", "b", "0.8", nil}, {"external", "b", "外部资源", nil},
		{"unknown-identity", "b", "无法核实", nil}, {"outside-grant", "b", "无法核实", nil}, {"changed-origin", "b", "无法核实", nil}, {"no-common-dir", "b", "无法核实", nil}, {"timeout", "b", "超时", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRepoQueue(t, false, func(msg protocol.WireMessage) any {
				if strings.Contains(string(msg.Params), "/work/b") {
					if msg.Method == protocol.MethodNodeWorkdirInfo && tc.name == "no-common-dir" {
						exists := true
						return protocol.WorkdirInfo{Dir: "/work/b", GitRoot: "/work/b", Exists: &exists}
					}
					if msg.Method == protocol.MethodProjectDir {
						repo := protocol.RepositoryIdentity{Path: "/work/b", Main: "/work/b", Remote: "example.invalid/team/b"}
						result := protocol.ProjectDirResult{Path: repo.Path, Roots: []string{"/work"}, VCS: "git", GitRoot: repo.Path, Identity: &repo}
						switch tc.name {
						case "unknown-identity":
							result.Identity = nil
						case "changed-origin":
							repo.Remote = "example.invalid/team/changed"
						case "outside-grant":
							result.Roots = []string{"/work/a"}
						default:
							return nil
						}
						return result
					}
				}
				return nil
			})
			switch tc.name {
			case "shared-project":
				id, err := r.h.store.SaveProject(t.Context(), store.Project{Name: "另一个项目", Folders: []store.ProjectFolder{{NodeID: r.mac.id, VCS: "git", Path: "/work/a", GitRoot: "/work/a", RepositoryID: protocol.RepositoryIdentity{Remote: "example.invalid/team/a"}.ID(r.mac.id), Remote: "example.invalid/team/a"}}})
				if err != nil {
					t.Fatal(err)
				}
				r.projects["a"] = id
			case "prior-queued":
				r.send("先查乙仓的配置", "b", "prior", map[string]any{"write_intent": true})
				decidedWord(t, r.h, "prior")
			case "low":
				r.d.busyAnswer(repoQuestion, "独立且自足", "仅查询一个明确指定的本地仓库", .8)
			case "external":
				r.d.busyAnswer(repoQuestion, "独立且自足", "其他外部资源", .99)
			case "timeout":
				gate := make(chan struct{})
				defer close(gate)
				r.d.mu.Lock()
				r.d.hang = gate
				r.d.mu.Unlock()
			}
			if got := r.send(repoQuestion, tc.repo, "second", tc.more); !got.Held || got.Steered {
				t.Fatal(got)
			}
			f := decidedWord(t, r.h, "second")
			t.Log(f.Decision)
			if f.Status != store.FollowupHeld || f.MovedTo != "" || !strings.Contains(f.Decision, tc.why) || r.mac.count(protocol.MethodDispatchCommand) != 1 {
				t.Fatalf("status %s decision %s", f.Status, f.Decision)
			}
		})
	}
}

func TestBusyRepositoryProbeLosesToManual(t *testing.T) {
	for _, action := range []string{"drop", "apart", "end", "steer", "other-claim"} {
		t.Run(action, func(t *testing.T) {
			asked := make(chan protocol.WireMessage, 1)
			r := newRepoQueue(t, false, func(msg protocol.WireMessage) any {
				if msg.Method == protocol.MethodProjectDir && strings.Contains(string(msg.Params), "/work/b") {
					asked <- msg
					return laterOn{}
				}
				return nil
			})
			r.send(repoQuestion, "b", "second", map[string]any{"cwd": ""})
			var probe protocol.WireMessage
			select {
			case probe = <-asked:
			case <-time.After(3 * time.Second):
				t.Fatal("no probe")
			}
			ctx := t.Context()
			f, err := r.h.store.FollowupBy(ctx, "", "second")
			if err != nil {
				t.Fatal(err)
			}
			want := 2
			switch action {
			case "drop":
				err = drop(ctx, r.h, f.ID, webOwner)
				want = 1
			case "apart":
				_, err = beginApart(ctx, r.h, f.ID, unpack(f))
			case "end":
				r.mac.done(r.first)
				r.mac.dispatched(2)
			case "steer":
				err = sayNow(ctx, r.h, f.ID, webOwner)
				want = 1
			case "other-claim":
				chat(t, r.h, "另有一件工作", map[string]string{"cwd": "/work/b", "harness": "codex", "permission_mode": "plan"})
				r.mac.dispatched(2)
			}
			if err != nil {
				t.Fatal(err)
			}
			repo := protocol.RepositoryIdentity{Path: "/work/b", Main: "/work/b", Remote: "example.invalid/team/b"}
			result, _ := json.Marshal(protocol.ProjectDirResult{Path: repo.Path, Roots: []string{"/work"}, GitRoot: repo.Path, VCS: "git", Identity: &repo})
			r.mac.send(protocol.WireMessage{ID: probe.ID, Result: result}, nil)
			if action == "other-claim" {
				if got := decidedWord(t, r.h, "second"); got.Status != "held" || !strings.Contains(got.Decision, "共用") {
					t.Fatal(got.Decision)
				}
			}
			r.mac.noMore(want)
			if action == "steer" && r.mac.count(protocol.MethodSteerTurn) != 1 {
				t.Fatal("manual steer was not delivered once")
			}
		})
	}
}

func TestBusyRepositoryDeskQueue(t *testing.T) {
	r := newRepoQueue(t, true, nil)
	for i, tc := range []struct {
		name, repo, resource, why string
		confidence                float64
	}{
		{"甲仓的另一个副本", "alias", "仅查询一个明确指定的本地仓库", "共用仓库", .99},
		{"查询乙仓的部署工单", "b", "其他外部资源", "外部资源", .99},
		{"再看看乙仓", "b", "仅查询一个明确指定的本地仓库", "0.7", .7},
	} {
		r.d.busyAnswer(tc.name, "独立且自足", tc.resource, tc.confidence)
		got := r.send(tc.name, tc.repo, tc.name, nil)
		f := decidedWord(t, r.h, tc.name)
		if !got.Held || got.Steered || f.MovedTo != "" || !strings.Contains(f.Decision, tc.why) {
			t.Fatal(f.Decision)
		}
		list, err := r.h.store.Followups(t.Context(), r.desk)
		if err != nil || len(list) != i+1 || list[i].ID != f.ID {
			t.Fatal(list, err)
		}
	}
	r.settles(r.first, "done", "", eventAbout(t, r.first, "核对甲仓"))
	r.ends(r.first, "完成")
	for i, title := range []string{"甲仓的另一个副本", "查询乙仓的部署工单", "再看看乙仓"} {
		next := r.mac.dispatched(i + 2)
		if next.ThreadID != r.desk || next.UserPrompt != title {
			t.Fatal(next.UserPrompt)
		}
		r.settles(next, "done", "", eventAbout(t, next, title))
		r.ends(next, "完成")
	}
	r.mac.noMore(4)
}

func TestBusyRepositoryChildRestartsBeforeDispatch(t *testing.T) {
	r := newRepoQueue(t, false, nil)
	oneAtATime(t, r.h)
	r.send(repoQuestion, "b", "second", map[string]any{"cwd": ""})
	f := decidedWord(t, r.h, "second")
	if f.Status != store.FollowupApart || f.MovedTo == "" {
		t.Fatalf("missing child: %s", f.Decision)
	}
	r.mac.noMore(1)
	r.mac.drop()
	next := restarted(t, r.h)
	oneAtATime(t, next)
	r.mac.serve(next)
	r.mac.connect(r.first.SessionID)
	r.mac.done(r.first)
	waitForCondition(t, 5*time.Second, func() bool { flushAll(t, next); return r.mac.count(protocol.MethodDispatchCommand) >= 2 }, "child to resume")
	child := r.mac.dispatched(2)
	if child.ThreadID != f.MovedTo || child.UserPrompt != repoQuestion || child.CWD != "/work/b" || !slices.Equal(child.ScopeRoots, []string{child.CWD}) || child.PermissionMode != domain.PermPlan {
		t.Fatalf("recovered target %s %s %v %s", child.ThreadID, child.CWD, child.ScopeRoots, child.PermissionMode)
	}
	if d, _, err := next.store.LastTurn(t.Context(), child.ThreadID); err != nil || !d.Item.AutoApart {
		t.Fatalf("lost read-only guard on recovery: %v", err)
	}
	r.mac.done(child)
	flushAll(t, next)
	r.mac.noMore(2)
}

func TestBusyReadOnlyTransfer(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		kind                 domain.HarnessKind
		rights, grant, moves bool
	}{
		{"codex", domain.HarnessCodex, true, false, true},
		{"legacy codex", domain.HarnessCodex, false, false, false},
		{"managed claude", domain.HarnessCC, true, true, true},
		{"native claude", domain.HarnessCC, true, false, false},
		{"unsupported", domain.HarnessAgy, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRepoQueue(t, false, nil, func(d *stopDevice, _ *domain.Node) {
				d.rights, d.grant = tc.rights, tc.grant
				if tc.kind != domain.HarnessCodex {
					d.runs = append(d.runs, tc.kind)
				}
			})
			// Request more than plan to exercise the cap on the actual dispatch.
			r.send(repoQuestion, "b", "lookup", map[string]any{"harness": string(tc.kind), "permission_mode": "auto"})
			f := decidedWord(t, r.h, "lookup")
			if !tc.moves {
				if f.Status != store.FollowupHeld || !strings.Contains(f.Decision, "无法保证只读") {
					t.Fatal(f)
				}
				r.mac.noMore(1)
				return
			}
			if f.Status != store.FollowupApart {
				t.Fatal(f)
			}
			b := r.mac.dispatched(2)
			if b.Harness != tc.kind || b.ThreadID != f.MovedTo || b.PermissionMode != domain.PermPlan || b.ChatNetwork || b.CWD != "/work/b" {
				t.Fatal(b)
			}
			if tc.kind == domain.HarnessCodex {
				r.mac.drop()
				r.mac.rights = false
				r.mac.connect(r.first.SessionID, b.SessionID)
				if err := r.h.nodes.SendDispatch(t.Context(), r.mac.id, b); err != errApartRights {
					t.Fatalf("old device got retry: %v", err)
				}
			}
			r.mac.noMore(2)
		})
	}
}
