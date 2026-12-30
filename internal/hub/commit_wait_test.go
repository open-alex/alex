package hub

import (
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// newerDesk is a device that can look for a commit.
func newerDesk(t *testing.T) (*Hub, *stopDevice) {
	t.Helper()
	h, mac := ownerDesk(t)
	mac.drop()
	mac.dirs, mac.git, mac.version = []string{"/work/site"}, true, "test"
	mac.connect()
	return h, mac
}

// A conversation begun in one repository did its work in a worktree of another one. The
// commit is waited for there, whether Alex looks after a project there or not.
func TestACommitIsWaitedForWhereTheWorkWasDone(t *testing.T) {
	const made, repo = "/work/trees/one", "/work/other"
	h, mac := newerDesk(t)
	id, err := h.store.SaveProject(t.Context(), store.Project{Name: "site", Folders: []store.ProjectFolder{{NodeID: mac.id, Path: "/work/site", VCS: "git"}}})
	if err == nil {
		err = h.store.SetProjectPolicy(t.Context(), id, &store.ProjectPolicy{NodeID: mac.id, Repository: "/work/site", Check: "go-test", Finish: "verify", Branch: "main", Default: true})
	}
	if err != nil {
		t.Fatal(err)
	}
	var merged atomic.Bool
	mac.answer = func(msg protocol.WireMessage) any {
		switch msg.Method {
		case protocol.MethodFindCommit:
			var q protocol.CommitQuery
			_ = json.Unmarshal(msg.Params, &q)
			if !slices.ContainsFunc(q.Dirs, func(dir string) bool { return strings.HasPrefix(dir, made) }) {
				return &protocol.WireError{Code: -32002, Message: "/work/site 里没有提交 " + q.Commit, Ours: true}
			}
			return protocol.CommitPlace{Repository: repo, Subject: "the change"}
		case protocol.MethodProjectProbe:
			var q protocol.ProjectProbe
			_ = json.Unmarshal(msg.Params, &q)
			if q.Kind == "git" {
				return protocol.ProbeResult{Ready: merged.Load() && q.Repository == repo}
			}
		}
		return nil
	}
	wait := map[string]any{"action": "wait", "until": "commit", "commit": "abc1234", "branch": "origin/main", "then": "核对线上版本"}
	res := chat(t, h, "改完等它进主干再核对", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)

	// Nothing tells yet that it worked elsewhere, so it hears so instead of waiting in vain.
	_, refused := calls(t, h, cmd, "alex_owner_request", wait)
	for _, want := range []string{"没有登记", "里没有提交 abc1234", "directory"} {
		if !strings.Contains(refused, want) {
			t.Fatalf("%q lacks %s", refused, want)
		}
	}
	if mid := mustThread(t, h, res.ThreadID).MissionID; mid != "" {
		t.Fatalf("a refused wait left mission %s", mid)
	}

	mac.edits(cmd, made+"/web/app.css")
	waitForCondition(t, 3*time.Second, func() bool {
		return slices.Contains(workedIn(t.Context(), h, domain.Session{ThreadID: res.ThreadID}), made+"/web")
	}, "the edit to be on record")
	if receipt := asks(t, h, cmd, wait)["receipt"].(string); !strings.Contains(receipt, "「the change」进入 origin/main") {
		t.Fatal(receipt)
	}
	var asked protocol.CommitQuery
	if mac.wait(protocol.MethodFindCommit, 2, &asked); !slices.Equal(asked.Dirs, []string{made + "/web", "/work/site"}) {
		t.Fatalf("%q", asked.Dirs)
	}
	mac.answers(cmd, "登记好了。")
	c, err := h.store.Control(t.Context(), mustThread(t, h, res.ThreadID).MissionID)
	if err != nil {
		t.Fatal(err)
	}
	if q, err := waitSpec(t.Context(), h, c.WaitID); err != nil || q.Node != mac.id || q.Repository != repo {
		t.Fatalf("%+v %v", q, err)
	}
	now := h.now()
	for i, in := range []bool{false, true} {
		merged.Store(in)
		setTestNow(h, now.Add(time.Duration(i+1)*2*conditionInterval))
		h.tickControls(t.Context())
		if c, err = h.store.Control(t.Context(), mustThread(t, h, res.ThreadID).MissionID); err != nil || (c.WaitID == "") != in {
			t.Fatalf("merged %v: %+v %v", in, c, err)
		}
	}
}

func TestACommitInADirectoryThatWasNamed(t *testing.T) {
	h, mac := newerDesk(t)
	mac.answer = func(msg protocol.WireMessage) any {
		if msg.Method == protocol.MethodFindCommit {
			return protocol.CommitPlace{Repository: "/work/other"}
		}
		return nil
	}
	chat(t, h, "推上去就部署", map[string]string{"harness": "cc", "cwd": "/work/site"})
	wait := map[string]any{"action": "wait", "until": "commit", "commit": "abc1234", "then": "部署"}
	if _, refused := calls(t, h, mac.dispatched(1), "alex_owner_request", wait); !strings.Contains(refused, "branch") {
		t.Fatal(refused)
	}
	wait["branch"], wait["directory"] = "origin/main", "trees/one"
	if _, refused := calls(t, h, mac.dispatched(1), "alex_owner_request", wait); !strings.Contains(refused, "绝对路径") {
		t.Fatal(refused)
	}
	wait["directory"] = "/work/trees/one"
	asks(t, h, mac.dispatched(1), wait)
	var asked protocol.CommitQuery
	if mac.wait(protocol.MethodFindCommit, 1, &asked); !slices.Equal(asked.Dirs, []string{"/work/trees/one"}) {
		t.Fatalf("%q", asked.Dirs)
	}
}

// A device that does not answer cannot say where the commit is.
func TestACommitNobodyCanLookForIsNotWaitedFor(t *testing.T) {
	for name, tc := range map[string]struct {
		says any
		want string
	}{
		"旧版本": {&protocol.WireError{Code: protocol.CodeUnknownRequest, Message: "unknown"}, "版本太旧"},
		"不回应": {laterOn{}, "没有回应"},
	} {
		t.Run(name, func(t *testing.T) {
			h, mac := newerDesk(t)
			h.nodes.patience = 50 * time.Millisecond
			mac.answer = func(msg protocol.WireMessage) any {
				if msg.Method == protocol.MethodFindCommit {
					return tc.says
				}
				return nil
			}
			chat(t, h, "推上去就部署", map[string]string{"harness": "cc", "cwd": "/work/site"})
			_, refused := calls(t, h, mac.dispatched(1), "alex_owner_request", map[string]any{"action": "wait", "until": "commit", "commit": "abc1234", "branch": "origin/main", "then": "部署"})
			if !strings.Contains(refused, tc.want) {
				t.Fatal(refused)
			}
		})
	}
}

// What he picked says how to go on, and not what it is about.
func TestAGoalIsNotCalledByWhatHePicked(t *testing.T) {
	const begun, picked = "梳理项目维度", "选了「可以」"
	h, mac := newerDesk(t)
	mac.answer = func(msg protocol.WireMessage) any {
		if msg.Method == protocol.MethodFindCommit {
			return protocol.CommitPlace{Repository: "/work/site", Subject: "the change"}
		}
		return nil
	}
	res := chat(t, h, begun, map[string]string{"harness": "cc", "cwd": "/work/site"})
	putsQuestion(t, h, mac.dispatched(1), mac.id, ways("照方案做吗？", "可以", "做完上线", "先不动", "停在这里"))
	mac.answers(mac.dispatched(1), "方案写好了。")
	open := must(h.store.OpenChoices(t.Context(), res.ThreadID))
	if len(open) != 1 {
		t.Fatalf("%+v", open)
	}
	if w := webCall(t, h, "POST", "/api/v1/choices/"+open[0].ID+"/pick", map[string]any{"option": 0}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	cmd := mac.dispatched(2)
	turn := must(h.store.SpokenTurn(t.Context(), cmd.SessionID))
	if turn.Text != picked || !turn.Picked {
		t.Fatalf("%+v", turn)
	}
	// A change that is made for no goal, once the conversation goes by something else.
	th, sess := mustThread(t, h, res.ThreadID), must(h.store.GetSession(t.Context(), cmd.SessionID))
	th.MissionID = "mis_before"
	own, _, err := h.store.GetMission(t.Context(), must(ofItsOwn(t.Context(), h, th, sess, "", true)))
	if err != nil || own.Title != begun {
		t.Errorf("the change goes by %q %v", own.Title, err)
	}

	asks(t, h, cmd, map[string]any{"action": "wait", "until": "commit", "commit": "abc1234", "branch": "origin/main", "directory": "/work/site", "then": "核对线上版本"})
	m, _, err := h.store.GetMission(t.Context(), mustThread(t, h, res.ThreadID).MissionID)
	if err != nil || m.Title != begun {
		t.Fatalf("the goal goes by %q %v", m.Title, err)
	}
	p := must(h.progress(t.Context()))
	if len(p.Conditions) != 1 || p.Conditions[0].Title != begun {
		t.Fatalf("%+v", p.Conditions)
	}
}
