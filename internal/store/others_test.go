package store

import (
	"maps"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

// pairs reads "a=1 b=2".
func pairs(text string) map[string]string {
	m := map[string]string{}
	for _, p := range list(text) {
		name, what, _ := strings.Cut(p, "=")
		m[name] = what
	}
	return m
}

// left is a change by what was in its files before and after its turns.
func left(theirs, marks string) *Uncommitted {
	u := &Uncommitted{Node: "mac", Theirs: pairs(theirs), Marks: pairs(marks), Change: protocol.ProjectChange{Repository: "/r", Branch: "main", Base: "c0", Before: "t0", After: "t1"}}
	for name := range u.Marks {
		u.Files = union(u.Files, []string{name})
	}
	return u
}

// asks has it wait for the owner about files that somebody had changed before.
func (u *Uncommitted) asks(files string) *Uncommitted {
	u.Hold, u.Why, u.Ask, u.Doubts = HoldAsk, "为什么问", list(files), map[string]Doubt{}
	for _, name := range u.Ask {
		u.Doubts[name] = DoubtFound
	}
	return u
}

// Other conversations have gone on in the files of a change, or have committed theirs.
// What it is made of stays what it was, and nobody is asked about what is known.
func TestSeeingWhatOthersMadeOfAChange(t *testing.T) {
	agreed := func(u *Uncommitted, files string) *Uncommitted { u.Agreed = list(files); return u }
	next, third := left("a=1", "a=2"), left("a=2", "a=3")
	for name, tc := range map[string]struct {
		was    *Uncommitted
		others []*Uncommitted
		head   string // the commit now, if it is another one
		base   string // what is in that of the files
		now    string // and what is in them
		made   string // by a turn of the change itself
		want   string // files / asked about, and why / agreed on / what is in them, in which tree
	}{
		"别的对话接着改了":            {left("", "a=1 b=1"), []*Uncommitted{next}, "", "a=0 b=0", "a=2 b=1", "", "a b///a=1 b=1 t1"},
		"接连两条对话改了":            {left("", "a=1"), []*Uncommitted{third, next}, "", "a=0", "a=3", "", "a///a=1 t1"},
		"别的对话改过，又有人改了":        {left("", "a=1"), []*Uncommitted{next}, "", "a=0", "a=9", "", "a/a=later//a=9 t2"},
		"一个是别的对话改的，一个不知道谁改的":  {left("", "a=1 b=1"), []*Uncommitted{next}, "", "a=0 b=0", "a=2 b=9", "", "a b/a=later b=later//a=2 b=9 t2"},
		"别的对话改过，自己又接着改":       {left("", "a=1"), []*Uncommitted{next}, "", "a=0", "a=4", "a", "a/a=later//a=4 t2"},
		"前面那条提交了":             {left("a=1", "a=2").asks("a"), nil, "c1", "a=1", "a=2", "", "a///a=2 t2"},
		"前面那条提交了，后面又有人接着":     {left("a=1", "a=2").asks("a"), []*Uncommitted{third}, "c1", "a=1", "a=3", "", "a///a=2 t1"},
		"前面两条只提交了一条":          {left("a=2", "a=3").asks("a"), []*Uncommitted{next}, "c1", "a=1", "a=3", "", "a/a=found//a=3 t2"},
		"前面两条只提交了一条，已经同意一起":   {agreed(left("a=2", "a=3"), "a"), []*Uncommitted{next}, "c1", "a=1", "a=3", "", "a//a/a=3 t2"},
		"提交的不是前面那条":           {left("a=1", "a=2").asks("a"), nil, "c1", "a=7", "a=2", "", "a/a=taken//a=2 t2"},
		"自己改的已经提交，后面是别的对话的":   {left("", "a=1"), []*Uncommitted{next}, "c1", "a=1", "a=2", "", "committed"},
		"自己改的有一个已经提交，后面又有人接着": {left("", "a=1 b=1"), []*Uncommitted{next}, "c1", "a=1 b=0", "a=2 b=1", "", "b///b=1 t1"},
	} {
		t.Run(name, func(t *testing.T) {
			was := *tc.was
			c := MissionControl{Uncommitted: &was}
			head, now := "c0", pairs(tc.now)
			f := protocol.ProjectFiles{Head: head, Branch: "main", BaseAs: pairs(tc.base), LeftAs: now, FoundAs: pairs("a=2"), Made: list(tc.made)}
			for file := range now {
				f.Left = union(f.Left, []string{file})
			}
			if tc.made != "" {
				f.Found = f.Left
			}
			if tc.head != "" {
				f.Head, f.Taken, f.Later = tc.head, []string{"a"}, map[string]string{"a": "job"}
			}
			_, gone := c.See("mac", protocol.ProjectReport{Files: &f, Change: &protocol.ProjectChange{Repository: "/r", Branch: "main", Base: "c0", Before: "t0", After: "t2"}}, false, tc.others...)
			got := gone
			if u := c.Uncommitted; u != nil {
				if got = strings.Join(u.Files, " ") + "/"; len(u.Ask) > 0 {
					got += strings.Join(told(u.Ask, u.Doubts), " ")
				}
				got += "/" + strings.Join(u.Agreed, " ") + "/" + strings.Join(told(u.Files, u.Marks), " ") + " " + u.Change.After
				if u.Change.Base != f.Head {
					t.Errorf("it is over %s", u.Change.Base)
				}
			}
			if got != tc.want {
				t.Errorf("%q, want %q", got, tc.want)
			}
		})
	}
}

func told[V ~string](files []string, about map[string]V) (all []string) {
	for _, name := range files {
		all = append(all, name+"="+string(about[name]))
	}
	return all
}

func TestWhatOthersHaveWritten(t *testing.T) {
	round := []*Uncommitted{left("a=1", "a=2"), left("a=2", "a=1")}
	for name, tc := range map[string]struct {
		was    *Uncommitted
		others []*Uncommitted
		want   string
	}{
		"没有别人":     {left("", "a=1"), nil, ""},
		"改的是别的文件":  {left("", "a=1"), []*Uncommitted{left("", "b=1")}, ""},
		"从别的样子改起的": {left("", "a=1"), []*Uncommitted{left("a=7", "a=8")}, ""},
		"接连两条":     {left("", "a=1 b=1"), []*Uncommitted{left("a=2", "a=3"), left("a=1", "a=2")}, "a=3"},
	} {
		if got := tc.was.WrittenOver(tc.others); !maps.Equal(got, pairs(tc.want)) {
			t.Errorf("%s: %v", name, got)
		}
	}
	if left("", "a=1").WrittenOver(round); !leads(round, "a", "1", "2") || leads(round, "a", "1", "3") || leads(round, "a", "", "") {
		t.Error("back and forth")
	}
}

func TestWhetherAChangeComesAfterAnother(t *testing.T) {
	first := func(hold Hold) *Uncommitted { u := left("", "a=1"); u.Hold = hold; return u }
	second := func() *Uncommitted { return left("a=1", "a=2").asks("a") }
	after := func(u *Uncommitted) *Uncommitted { u.Hold = HoldAfter; return u }
	staged := second()
	staged.Doubts["a"] = DoubtStaged
	stopped := second()
	stopped.Hold = HoldStopped
	for name, tc := range map[string]struct {
		u      *Uncommitted
		others []*Uncommitted
		want   bool
	}{
		"那边正在检查":         {second(), []*Uncommitted{first("")}, true},
		"那边停着":           {second(), []*Uncommitted{first(HoldKept)}, false},
		"不知道是谁的":         {second(), nil, false},
		"那边后来又改过":        {left("a=7", "a=2").asks("a"), []*Uncommitted{first("")}, false},
		"问的是别的缘故":        {staged, []*Uncommitted{first("")}, false},
		"没有什么要问":         {left("a=1", "a=2"), []*Uncommitted{first("")}, false},
		"那边也在等，等的那条正在检查": {left("a=2", "a=3").asks("a"), []*Uncommitted{after(second()), first("")}, true},
		"那边也在等，等的那条刚提交":  {left("a=2", "a=3").asks("a"), []*Uncommitted{after(second())}, true},
		"那边等的那条刚提交，它自己":  {after(second()), []*Uncommitted{left("a=2", "a=3").asks("a")}, false},
		"那边也在等，等的那条停着":   {left("a=2", "a=3").asks("a"), []*Uncommitted{after(second()), first(HoldStopped)}, false},
		"那边也在等，可是被他停下了":  {left("a=2", "a=3").asks("a"), []*Uncommitted{stopped, first("")}, false},
		"两个文件都在等同一条":     {left("a=2 b=2", "a=3 b=3").asks("a b"), []*Uncommitted{after(left("a=1", "a=2 b=2").asks("a")), first("")}, true},
		"互相等":            {left("a=1 b=1", "a=2 b=2").asks("a"), []*Uncommitted{after(left("a=1 b=2", "a=1 b=3").asks("b"))}, false},
		"等的那两条互相等":       {left("a=2", "a=3").asks("a"), []*Uncommitted{after(left("a=1 b=1", "a=2 b=2").asks("a")), after(left("b=2 a=0", "b=3 a=1").asks("b"))}, false},
		"只有一个文件有着落":      {left("a=1 b=1", "a=2 b=2").asks("a b"), []*Uncommitted{first("")}, false},
	} {
		if got := tc.u.ComesAfter(tc.others); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// What he orders is what is in the files at that moment, also where there is nothing any
// more: what somebody puts there later is not of it.
func TestNotingWhatIsInTheFiles(t *testing.T) {
	u := left("", "a=1 b=1")
	f := &protocol.ProjectFiles{LeftAs: pairs("a=1 b=1 c=5")}
	if u.Note("t5", f) || u.Change.After != "t5" {
		t.Fatalf("%+v", u)
	}
	if f.LeftAs = pairs("a=9 c=5"); !u.Note("t6", f) || !maps.Equal(u.Marks, pairs("a=9 b=clean")) {
		t.Fatalf("%+v", u)
	}
	c := MissionControl{Uncommitted: u}
	c.See("mac", protocol.ProjectReport{Files: &protocol.ProjectFiles{Head: "c0", Branch: "main", Left: list("a b"), LeftAs: pairs("a=9 b=2")}, Change: &protocol.ProjectChange{Repository: "/r", After: "t7"}}, false)
	if u = c.Uncommitted; strings.Join(told(u.Ask, u.Doubts), " ") != "b=later" {
		t.Fatalf("%+v", u)
	}
}
