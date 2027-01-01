package hub

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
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
			if _, refused := check(); !strings.Contains(refused, "先用 put_back，再用 check") || !strings.Contains(refused, "只有本人明确要求应用到原目录并提交时") {
				t.Fatalf("the executor hears %q", refused)
			}
			if _, raw := backWordOf(t.Context(), r.h, res.ThreadID); raw != "" {
				t.Fatal("check implicitly requested an application")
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

// The check tool manages pending files in the original checkout. Neither
// kind of check on its own is an instruction to move the copy there.
func TestCopyChecksKeepFilesInPlace(t *testing.T) {
	for action, words := range map[string]string{"check": "检查并提交", "recheck": "再检查一遍"} {
		t.Run(action, func(t *testing.T) {
			r, res := stillInCopy(t, false)
			head := r.git("rev-parse HEAD")
			next, req := r.say(words, map[string]any{"thread_id": string(res.ThreadID)})
			_, refused := calls(t, r.h, protocol.DispatchCommandParams{SessionID: next.SessionID}, ownerRequestTool, map[string]any{"action": action})
			if action == "check" && !strings.Contains(refused, "只提交本次改动，无需应用到原目录") {
				t.Fatalf("missing Git-only path: %q", refused)
			}
			if action == "recheck" && (!strings.Contains(refused, "不提交") || strings.Contains(refused, "put_back")) {
				t.Fatalf("unexpected side effect suggested: %q", refused)
			}
			if _, raw := backWordOf(t.Context(), r.h, res.ThreadID); raw != "" {
				t.Fatal("a check scheduled a file application")
			}
			r.ends(next)
			if r.git("rev-parse HEAD") != head || r.holds(r.repo, "answer.go") || !r.holds(req.CWD, "answer.go") {
				t.Fatal("the original checkout or the pending copy changed")
			}
		})
	}
}

// Nobody would check or commit it in a directory that Alex does not look after. The executor
// hears so instead of promising it, and the change goes back all the same.
func TestPutBackWhereAlexCommitsNothing(t *testing.T) {
	r := newCopyRig(t)
	res, req := r.say("加个命令", map[string]any{"write_intent": true})
	r.put(req.CWD, "new.txt", "x\n")
	r.ends(res)
	next, _ := r.say("放回去吧，顺便提交", map[string]any{"thread_id": string(res.ThreadID)})
	if refused := r.asksBack(next); refused != "" {
		t.Fatal(refused)
	}
	if out, refused := calls(t, r.h, protocol.DispatchCommandParams{SessionID: next.SessionID}, ownerRequestTool, map[string]any{"action": "check"}); !strings.Contains(refused, "改动会放回去，但这个目录不归 Alex 检查和提交") {
		t.Fatalf("the executor hears %+v %q", out, refused)
	}
	r.ends(next)
	waitForCondition(t, 30*time.Second, func() bool { return r.lines(res, "放回去了 1 个文件") == 1 }, "it to be put back")
}

// Half of a change is not what he wants committed.
func TestWhatIsPutBackInPartIsNotCommitted(t *testing.T) {
	r, res := stillInCopy(t, false)
	head := r.git("rev-parse HEAD")
	next, _ := r.say("放回去吧，顺便提交", map[string]any{"thread_id": string(res.ThreadID)})
	if refused := r.asksBack(next); refused != "" {
		t.Fatal(refused)
	}
	asks(t, r.h, protocol.DispatchCommandParams{SessionID: next.SessionID}, map[string]any{"action": "check"})
	r.put(r.repo, "answer.go", "package app\n\nconst answer = 41 // his\n")
	r.ends(next)
	r.comesTo(res, "等你", "副本里的改动放回来了，calc.go 还没有检查和提交。")
	if n := r.lines(res, "answer.go 没有放回去"); n != 1 || r.git("rev-parse HEAD") != head {
		t.Errorf("told %d times, committed %q", n, r.git("show --stat"))
	}
}

// judges stands in for a model that is asked whether he wants to see a change first, or has
// had one finished. He does if he has said so in what it is shown.
func (r *copyRig) judges() {
	r.t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var q struct {
			State     string                     `json:"state"`
			Questions map[string]json.RawMessage `json:"questions"`
		}
		_ = json.NewDecoder(req.Body).Decode(&q)
		answers := map[string]any{}
		for name := range q.Questions {
			choice := "unsaid"
			switch name {
			case decide.Kept:
				if choice = "commit"; strings.Contains(q.State, "先别提交") {
					choice = "wait"
				}
			case decide.Let:
				choice = "not_yet"
			case decide.Finish:
				if choice = "not_said"; strings.Contains(q.State, "接着") {
					choice = "goes_on"
				}
			}
			answers[name] = map[string]any{"choice": choice, "confidence": 0.96, "probabilities": map[string]float64{choice: 0.96}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"answers": answers})
	}))
	r.t.Cleanup(srv.Close)
	setClassifier(r.t, r.h, true, nil, map[string]any{"endpoint": srv.URL + "/v1/systemone", "model": "judge"})
}

// His word to commit is for what this conversation puts back. What he wants to see first
// stays with him, whether he said so of another change of the same goal or while this one
// waited for others.
func TestAWordToCommitGoesNoFurther(t *testing.T) {
	back := func(t *testing.T, r *copyRig, res SendResult) {
		t.Helper()
		next, _ := r.say("放回去，顺便提交", map[string]any{"thread_id": string(res.ThreadID)})
		if refused := r.asksBack(next); refused != "" {
			t.Fatal(refused)
		}
		asks(t, r.h, protocol.DispatchCommandParams{SessionID: next.SessionID}, map[string]any{"action": "check"})
		r.ends(next)
	}
	t.Run("同一件事的另一条对话里说过先别提交", func(t *testing.T) {
		t.Parallel()
		r, second := stillInCopy(t, false)
		r.judges()
		r.put(r.repo, "calc_test.go", strings.Replace(calcTest, "result() != 42", "result() == 0", 1)) // it passes without the change in the copy
		r.git("commit -qm both calc_test.go")
		head := r.git("rev-parse HEAD")
		first, _ := r.say("说明你盯到写完，先别提交，我要看", nil)
		mid := asks(t, r.h, protocol.DispatchCommandParams{SessionID: first.SessionID}, map[string]any{"action": "goal", "hold": true, "goal": "说明写完"})["mission_id"].(string)
		r.put(r.repo, "README.md", "说明\n")
		r.ends(first)
		r.comesTo(first, "等你", keptWhy)
		if w := webCall(t, r.h, http.MethodPost, "/api/v1/missions/"+mid+"/threads", map[string]any{"thread_id": second.ThreadID}, nil); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body)
		}
		back(t, r, second)
		waitForCondition(t, 30*time.Second, func() bool { return r.lines(second, "放回去了") == 1 }, "it to be put back")
		r.comesTo(second, "等你", keptWhy)
		if now := r.git("rev-parse HEAD"); now != head {
			t.Errorf("committed %s", r.git("show --stat"))
		}
	})
	t.Run("等着放回时说先别提交", func(t *testing.T) {
		t.Parallel()
		r, res := stillInCopy(t, false)
		r.judges()
		head := r.git("rev-parse HEAD")
		other, _ := r.say("整理台账", nil)
		back(t, r, res)
		waitForCondition(t, 30*time.Second, func() bool { return r.lines(res, "等它做完就自动放回去") == 1 }, "to be told")
		if rows := r.workspaces(res); len(rows) != 0 {
			t.Errorf("he is asked to have it put back: %+v", rows)
		}
		next, _ := r.say("先别提交，我要看一眼", map[string]any{"thread_id": string(res.ThreadID)})
		r.ends(next)
		r.ends(other)
		putBackWaiting(t.Context(), r.h)
		r.comesTo(res, "等你", keptWhy)
		if now := r.git("rev-parse HEAD"); now != head {
			t.Errorf("committed %s", r.git("show --stat"))
		}
	})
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
