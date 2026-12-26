package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

const calcTest = `package app

import "testing"

func TestResult(t *testing.T) {
	if result() != 42 {
		t.Fatal(result())
	}
}
`

// hostedCopy is a conversation that has worked in a copy of a directory Alex looks
// after. The owner has calc.go open meanwhile, and a draft that is nobody else's.
func hostedCopy(t *testing.T) (*copyRig, SendResult) {
	t.Helper()
	r, res := stillInCopy(t, true)
	r.calls(res, http.MethodPost, "merge", nil, http.StatusOK, "放回去了 2 个文件")
	return r, res
}

func stillInCopy(t *testing.T, open bool) (*copyRig, SendResult) {
	t.Helper()
	r := newCopyRigWith(t, "go-test")
	r.put(r.repo, "go.mod", "module app\n\ngo 1.23\n")
	r.put(r.repo, "calc.go", "package app\n\n// result\nfunc result() int { return 7 }\n\n// the end\n")
	r.put(r.repo, "calc_test.go", calcTest)
	r.git("add go.mod calc.go calc_test.go; git commit -qm app")
	end := "// the end"
	if open {
		end = "// the end, in his words"
		r.put(r.repo, "calc.go", "package app\n\n// result\nfunc result() int { return 7 }\n\n"+end+"\n")
	}
	const id = domain.NodeID("nod_studio")
	pid, err := r.h.store.SaveProject(t.Context(), store.Project{Name: "app", Folders: []store.ProjectFolder{{NodeID: id, Path: r.repo, VCS: "git"}}})
	if err == nil {
		err = r.h.store.SetProjectPolicy(t.Context(), pid, &store.ProjectPolicy{NodeID: id, Repository: r.repo, Check: "go-test", Finish: "commit", Branch: "main", Default: true})
	}
	if err != nil {
		t.Fatal(err)
	}
	res, req := r.say("把结果改对", map[string]any{"write_intent": true})
	r.put(req.CWD, "calc.go", "package app\n\n// result\nfunc result() int { return answer }\n\n"+end+"\n")
	r.put(req.CWD, "answer.go", "package app\n\nconst answer = 42\n")
	r.ends(res)
	if got := r.record(res); got.Uncommitted != nil || len(got.Unseen) > 0 {
		t.Fatalf("on record before it is in his directory: %+v", got)
	}
	return r, res
}

// "Put it back, and commit it" is one sentence. Nothing is there to be committed until
// that turn is over, and he does not have to say it again then. What he has written to
// one of the files himself is still not taken along without asking.
func TestPutBackAndCommittedOnOneWord(t *testing.T) {
	for name, tc := range map[string]struct {
		open       bool
		lane, want string
	}{
		"目录里没有别的改动": {lane: "刚完成", want: "没有推送（answer.go、calc.go）"},
		"本人也写了一半":   {open: true, lane: "等你", want: "动手之前，calc.go 里就有没提交的改动。"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, res := stillInCopy(t, tc.open)
			head := r.git("rev-parse HEAD")
			next, _ := r.say("放回去吧，顺便提交", map[string]any{"thread_id": string(res.ThreadID)})
			check := func() (map[string]any, string) {
				return calls(t, r.h, protocol.DispatchCommandParams{SessionID: next.SessionID}, ownerRequestTool, map[string]any{"action": "check"})
			}
			if _, refused := check(); !strings.Contains(refused, "先用 put_back") {
				t.Fatalf("the executor hears %q", refused)
			}
			if refused := r.asksBack(next); refused != "" {
				t.Fatal(refused)
			}
			if out, refused := check(); refused != "" || !strings.Contains(out["note"].(string), "通过就提交") {
				t.Fatal(out, refused)
			}
			if now := r.git("rev-parse HEAD"); now != head || r.holds(r.repo, "answer.go") {
				t.Fatal("begun before the turn is over")
			}
			r.ends(next)
			r.comesTo(res, tc.lane, tc.want)
			if n := r.lines(res, "还没有检查和提交"); n != 0 {
				t.Error("he is asked to say it again")
			}
			if committed := r.git("rev-parse HEAD") != head; committed == tc.open {
				t.Errorf("committed: %v", committed)
			}
		})
	}
}

func (r *copyRig) record(res SendResult) (c store.MissionControl) {
	r.t.Helper()
	th, err := r.h.store.GetThread(r.t.Context(), res.ThreadID)
	if err == nil && th.MissionID != "" {
		c, err = r.h.store.Control(r.t.Context(), th.MissionID)
	}
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

// orders is a sentence that Alex acts on itself.
func (r *copyRig) orders(res SendResult, text string) {
	r.t.Helper()
	if w := webCall(r.t, r.h, http.MethodPost, "/api/v1/chat/send", map[string]any{"thread_id": res.ThreadID, "prompt": text}, viaLocal); w.Code != 200 {
		r.t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// comesTo waits for what the page shows of the conversation once Alex has looked.
func (r *copyRig) comesTo(res SendResult, lane, detail string) {
	r.t.Helper()
	waitForCondition(r.t, time.Minute, func() bool {
		r.h.tickControls(r.t.Context())
		lanes, it := placed(r.t, r.h, inThread(res.ThreadID))
		return strings.Join(lanes, "+") == lane && strings.Contains(it.Detail, detail)
	}, lane+" "+detail)
}

// What comes back from a copy is checked and committed when the owner says so, and
// nothing goes along that he had not committed himself, unless he agrees.
func TestWhatIsPutBackIsCheckedAndCommitted(t *testing.T) {
	r, res := hostedCopy(t)
	head := r.git("rev-parse HEAD")
	r.comesTo(res, "等你", "副本里的改动放回来了，answer.go、calc.go 还没有检查和提交。")
	r.orders(res, "检查并提交")
	r.comesTo(res, "等你", "动手之前，calc.go 里就有没提交的改动。")
	if now := r.git("rev-parse HEAD"); now != head {
		t.Fatalf("committed %s before he agreed", r.git("show --stat"))
	}
	r.orders(res, "检查并提交")
	r.comesTo(res, "刚完成", "没有推送（answer.go、calc.go）")
	if files := r.git("show --name-only --format="); files != "answer.go\ncalc.go" || r.git("rev-parse HEAD^") != head {
		t.Fatalf("committed %q", files)
	}
	if left := r.git("status --porcelain -uall"); left != "?? draft.txt" {
		t.Fatalf("left %q", left)
	}
	r.undoes(res) // which leaves the commit alone
	if u := r.record(res).Uncommitted; u == nil || u.Hold != store.HoldUndone || u.Why != "撤销改回来的 answer.go、calc.go 还没有检查和提交。" {
		t.Fatalf("%+v", u)
	}
}

func (r *copyRig) undoes(res SendResult) {
	r.t.Helper()
	undo := "/api/v1/sessions/" + string(res.SessionID) + "/undo"
	var plan protocol.TurnUndone
	if err := json.Unmarshal(webCall(r.t, r.h, http.MethodGet, undo, nil, nil).Body.Bytes(), &plan); err != nil {
		r.t.Fatal(err)
	}
	if w := webCall(r.t, r.h, http.MethodPost, undo, map[string]any{"turn": plan.Turn}, nil); w.Code != http.StatusOK {
		r.t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// Taken back again, it is nothing of Alex's any more. What the owner had in the same
// file stays, and is not called the work of the conversation.
func TestWhatIsPutBackAndUndoneIsOffTheRecord(t *testing.T) {
	r, res := hostedCopy(t)
	r.undoes(res)
	if left := r.git("status --porcelain -uall"); left != "M calc.go\n?? draft.txt" {
		t.Fatalf("left %q", left)
	}
	if c := r.record(res); c.Uncommitted != nil {
		t.Fatalf("still on record: %+v", c.Uncommitted)
	}
	for _, it := range slices.Concat(board(t, r.h).Owner, board(t, r.h).Doing) {
		t.Errorf("still shows %+v", it)
	}
	if told := toldIn(t, r.h, res.ThreadID); !strings.Contains(told[len(told)-1], "改动已经回到原样，没有要提交的了。") {
		t.Fatalf("%q", told)
	}
}
