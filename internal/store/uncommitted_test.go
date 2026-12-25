package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func list(text string) []string { return strings.Fields(text) }

// What becomes of the record when the device says what lies in the checkout. The
// checkout is at "c0" and tree "t0" before the goal changes anything.
func TestSeeingWhatLiesInACheckout(t *testing.T) {
	own := func(files, agreed string) *Uncommitted {
		return &Uncommitted{Node: "mac", Files: list(files), Agreed: list(agreed), Change: protocol.ProjectChange{Repository: "/r", Branch: "main", Base: "c0", Before: "t0", After: "t1"}}
	}
	asked := func(files, ask string) *Uncommitted {
		u := own(files, "")
		u.Hold, u.Why, u.Ask = HoldAsk, "为什么问", list(ask)
		return u
	}
	type files = protocol.ProjectFiles
	for _, tc := range []struct {
		name  string
		was   *Uncommitted
		found files
		made  bool
		gone  string
		want  string // files / files to ask about / files agreed on, or "" for no record
	}{
		{"第一次改", nil, files{Head: "c0", Made: list("a"), Left: list("a")}, true, "", "a//"},
		{"只看了看，别处本来就有没提交的", nil, files{Head: "c0", Found: list("x"), Left: list("x")}, false, "", ""},
		{"改之前别处已有没提交的", nil, files{Head: "c0", Found: list("x"), Made: list("a"), Left: list("a x")}, true, "", "a//"},
		{"改的正是别人改过的", nil, files{Head: "c0", Found: list("a"), Made: list("a"), Left: list("a")}, true, "", "a/a/"},
		{"只暂存了一部分", nil, files{Head: "c0", Made: list("a"), Left: list("a"), Staged: list("a")}, true, "", "a/a/"},
		{"接着改自己改过的", own("a", ""), files{Head: "c0", Found: list("a"), Made: list("a b"), Left: list("a b")}, true, "", "a b//"},
		{"只问一句", own("a", ""), files{Head: "c0", Found: list("a"), Left: list("a")}, false, "", "a//"},
		{"问一句的时候别人改了别的", own("a", ""), files{Head: "c0", Found: list("a x"), Left: list("a x")}, false, "", "a//"},
		{"别人的只暂存了一部分", nil, files{Head: "c0", Found: list("x"), Made: list("a"), Left: list("a x"), Staged: list("x")}, true, "", "a//"},
		{"检查要用到的，问一句以后还要问", asked("a", "x"), files{Head: "c0", Found: list("a x"), Left: list("a x")}, false, "", "a/x/"},
		{"检查要用到的少了一个，就先再检查", asked("a", "x y"), files{Head: "c0", Found: list("a x"), Left: list("a x")}, false, "", "a//"},
		{"检查要用到的，又改过就先再检查", asked("a", "x"), files{Head: "c0", Found: list("a x"), Made: list("a"), Left: list("a x")}, true, "", "a//"},
		{"还没回答就又改了，别人先改过的还是要问", asked("a", "a"), files{Head: "c0", Found: list("a"), Made: list("a"), Left: list("a")}, true, "", "a/a/"},
		{"同意过的不再问", own("a", "x"), files{Head: "c0", Found: list("a x"), Made: list("a"), Left: list("a x")}, true, "", "a//x"},
		{"同意过的已经不在，新来的不算在内", own("a", "x"), files{Head: "c0", Found: list("a y"), Made: list("a"), Left: list("a y")}, true, "", "a//"},
		{"同意过的他自己提交了，又写了新的", own("a", "x"), files{Head: "c1", Found: list("a x"), Left: list("a x"), Taken: list("x")}, false, "", "a//"},
		{"他提交了，又接着写同一个文件", own("a b", ""), files{Head: "c1", Left: list("a b"), Taken: list("a")}, false, "", "a b/a/"},
		{"他提交了又写，这一轮再改", own("a", ""), files{Head: "c1", Found: list("a"), Made: list("a"), Left: list("a"), Taken: list("a")}, true, "", "a/a/"},
		{"他提交了，这一轮从干净的改起", own("a", ""), files{Head: "c1", Made: list("a"), Left: list("a"), Taken: list("a")}, true, "", "a//"},
		{"Alex 提交的时候这一轮又改了", own("a", ""), files{Head: "checked", Found: list("a"), Made: list("a"), Left: list("a"), Taken: list("a")}, true, "", "a//"},
		{"没从头看到尾", nil, files{Head: "c0", Made: list("a b"), Left: list("a b x")}, true, "", "a b/a b/"},
		{"没从头看到尾，之前同意过的也再问", own("a", "a"), files{Head: "c0", Made: list("a"), Left: list("a")}, true, "", "a/a/"},
		{"改回原样", own("a", ""), files{Head: "c0", Found: list("a"), Made: list("a")}, true, "restored", ""},
		{"改回原样，别人的还在", own("a", ""), files{Head: "c0", Found: list("a x"), Made: list("a"), Left: list("x")}, true, "restored", ""},
		{"有人提交了", own("a", ""), files{Head: "c1"}, false, "committed", ""},
		{"提交的正是检查过的", own("a", ""), files{Head: "checked"}, false, "checked", ""},
		{"只提交了一个", own("a b", ""), files{Head: "c1", Left: list("b")}, false, "", "b//"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := MissionControl{Uncommitted: tc.was, Evidence: []CheckResult{{Step: "独立检查", Passed: true, Commit: "checked"}}}
			tc.found.Branch = "main"
			made, gone := c.See("mac", protocol.ProjectReport{Files: &tc.found, Change: &protocol.ProjectChange{Repository: "/r", Branch: "main", Base: "c0", Before: "t0", After: "t2", DirtyStart: len(tc.found.Found) > 0}}, strings.HasPrefix(tc.name, "没从头看到尾"))
			got := ""
			if u := c.Uncommitted; u != nil {
				got = strings.Join([]string{strings.Join(u.Files, " "), strings.Join(u.Ask, " "), strings.Join(u.Agreed, " ")}, "/")
				if (u.Why != "") != (tc.was != nil && tc.was.Why != "" && slices.Equal(u.Ask, tc.was.Ask)) {
					t.Errorf("asks for %q with %q", u.Ask, u.Why)
				}
				if u.Change.Before != "t0" || u.Change.After != "t2" || u.Change.Base != tc.found.Head || u.Change.DirtyStart || u.Node != "mac" {
					t.Errorf("%+v", u.Change)
				}
			}
			if got != tc.want || made != tc.made || gone != tc.gone {
				t.Errorf("%q made=%v gone=%q, want %q %v %q", got, made, gone, tc.want, tc.made, tc.gone)
			}
		})
	}
}

// Each file is asked about for a reason of its own, and it keeps that as long as he has
// not answered.
func TestWhyAFileIsAskedAbout(t *testing.T) {
	type files = protocol.ProjectFiles
	is := func(pairs string) map[string]string {
		m := map[string]string{}
		for _, p := range list(pairs) {
			name, what, _ := strings.Cut(p, "=")
			m[name] = what
		}
		return m
	}
	var c MissionControl
	for _, step := range []struct {
		name   string
		found  files
		unsure bool
		want   string
	}{
		{"动手之前就有", files{Head: "c0", Found: list("a"), FoundAs: is("a=0"), Made: list("a b"), Left: list("a b"), LeftAs: is("a=1 b=1")}, false, "a=found"},
		{"没人在跑时又写了", files{Head: "c0", Found: list("a b"), Left: list("a b"), LeftAs: is("a=1 b=2")}, false, "a=found b=later"},
		{"没从头看到尾", files{Head: "c0", Found: list("a b"), Made: list("d"), Left: list("a b d"), LeftAs: is("a=1 b=2 d=1"), FoundAs: is("a=1 b=2")}, true, "a=found b=later d="},
		{"自己提交了又写", files{Head: "c1", Found: list("a"), Left: list("a b d"), LeftAs: is("a=1 b=2 d=1"), Taken: list("d")}, false, "a=found b=later d=taken"},
		{"还只暂存了一部分", files{Head: "c1", Found: list("a b"), Made: list("e"), Left: list("a b d e"), LeftAs: is("a=1 b=2 d=1 e=1"), FoundAs: is("a=1 b=2 d=1"), Staged: list("e")}, false, "a=found b=later d=taken e=staged"},
	} {
		step.found.Branch = "main"
		c.See("mac", protocol.ProjectReport{Files: &step.found, Change: &protocol.ProjectChange{Repository: "/r", Branch: "main", Base: "c0", Before: "t0", After: "t2"}}, step.unsure)
		var got []string
		for _, name := range c.Uncommitted.Ask {
			got = append(got, name+"="+string(c.Uncommitted.Doubts[name]))
		}
		if strings.Join(got, " ") != step.want {
			t.Fatalf("%s: %v, want %s", step.name, got, step.want)
		}
	}
}

// An older device only names trees. A change of the goal's own is told from
// somebody else's by the tree its last turn left behind.
func TestSeeingOnlyTrees(t *testing.T) {
	was := func() *Uncommitted {
		return &Uncommitted{Node: "mac", Unnamed: true, Change: protocol.ProjectChange{Repository: "/r", Branch: "main", Base: "c0", Before: "t0", After: "t1"}}
	}
	for _, tc := range []struct {
		name          string
		was           *Uncommitted
		before, after string
		dirty, made   bool
		gone, want    string // the trees on record, and "?" if there is something to ask about
	}{
		{"第一次改", nil, "t0", "t1", false, true, "", "t0 t1"},
		{"只看了看", nil, "t9", "t9", true, false, "", ""},
		{"开始前就有别人的", nil, "t9", "t1", true, true, "", "t9 t1?"},
		{"接着改自己的", was(), "t1", "t2", true, true, "", "t0 t2"},
		{"中间被别人动过", was(), "t9", "t2", true, true, "", "t9 t2?"},
		{"改回原样", was(), "t1", "t0", true, true, "restored", ""},
		{"只问一句", was(), "t1", "t1", true, false, "", "t0 t1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := MissionControl{Uncommitted: tc.was}
			made, gone := c.See("mac", protocol.ProjectReport{Change: &protocol.ProjectChange{Repository: "/r", Branch: "main", Base: "c0", Before: tc.before, After: tc.after, DirtyStart: tc.dirty}}, false)
			got := ""
			if u := c.Uncommitted; u != nil {
				got = u.Change.Before + " " + u.Change.After
				if u.Mixed() {
					got += "?"
				}
				if !u.Unnamed {
					t.Error("it does not know the files")
				}
			}
			if got != tc.want || made != tc.made || gone != tc.gone {
				t.Errorf("%q made=%v gone=%q, want %q %v %q", got, made, gone, tc.want, tc.made, tc.gone)
			}
		})
	}
}

// A goal from before the record was kept has its change in the job that was to
// check it.
func TestReadingAGoalFromBeforeTheRecord(t *testing.T) {
	passed := func(steps ...string) (all []CheckResult) {
		for _, s := range steps {
			all = append(all, CheckResult{Step: s, Passed: true, Detail: "通过", Commit: strings.Repeat("a", 40)})
		}
		return all
	}
	failed := []CheckResult{{Step: "独立检查", Detail: "exit 1"}}
	for _, tc := range []struct {
		name, phase, step, finish string
		dirty                     bool
		evidence                  []CheckResult
		want                      string
	}{
		{"正在检查", "checking", "check", "commit", false, nil, "open"},
		{"正在提交", "closing", "integrate", "commit", false, passed("独立检查"), "open"},
		{"正在返修", "repairing", "check", "commit", false, failed, "failed"},
		{"没通过", "review", "check", "commit", false, failed, "failed"},
		{"没法检查", "review", "check", "commit", false, nil, "blocked"},
		{"开始前就有别人的", "review", "check", "commit", true, nil, "ask"},
		{"检查过，不用提交", "review", "check", "verify", false, passed("独立检查"), "passed"},
		{"已经提交", "review", "integrate", "commit", false, passed("独立检查", "分支集成"), "none"},
		{"已经做完", "done", "integrate", "commit", false, passed("独立检查", "分支集成"), "none"},
		{"正在换版本", "closing", "release", "staging", false, passed("独立检查", "分支集成"), "open"},
		{"没换成版本", "review", "release", "staging", false, passed("独立检查", "分支集成"), "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(MissionControl{Phase: tc.phase, Node: "mac", Thread: "thr_1", Evidence: tc.evidence,
				Job: &protocol.ProjectJob{Step: tc.step, Check: "go-test", Finish: tc.finish, Change: protocol.ProjectChange{Repository: "/r", Base: "c0", Before: "t0", After: "t1", DirtyStart: tc.dirty}}})
			c, err := ParseControl(string(raw))
			if err != nil {
				t.Fatal(err)
			}
			got := "none"
			if u := c.Uncommitted; u != nil {
				if got = string(u.Hold); got == "" {
					got = "open"
				}
				if !u.At("mac", "/r") || fmt.Sprint(u.Threads) != fmt.Sprint([]domain.ThreadID{"thr_1"}) {
					t.Errorf("%+v", u)
				}
			}
			if got != tc.want {
				t.Errorf("%s, want %s", got, tc.want)
			}
		})
	}
}
