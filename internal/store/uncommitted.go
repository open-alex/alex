package store

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// Uncommitted is what was changed for a goal and is in no commit yet: which
// files, on which device, and what keeps them from being checked. A stop, a
// failure, a question or another goal say nothing about files, so they leave it
// alone. Only See takes something off it, when the device finds the files
// committed or as they were.
type Uncommitted struct {
	Trial bool `json:"trial,omitempty"` // only a check was authorised, even if this checkout normally commits

	Node     domain.NodeID          `json:"node_id"`
	Change   protocol.ProjectChange `json:"change"` // the checkout as last seen; Before is from before the first change
	Files    []string               `json:"files,omitempty"`
	Marks    map[string]string      `json:"marks,omitempty"`   // what was in them when they were last seen
	Theirs   map[string]string      `json:"theirs,omitempty"`  // what was in those that were not as committed before the goal wrote to them
	Unnamed  bool                   `json:"unnamed,omitempty"` // the device could not say which files
	Threads  []domain.ThreadID      `json:"threads,omitempty"` // where they were changed, the last one last
	Revision int                    `json:"revision"`          // the version of the goal they were changed for
	Hold     Hold                   `json:"hold,omitempty"`
	Why      string                 `json:"why,omitempty"`    // the same for the owner
	Look     bool                   `json:"look,omitempty"`   // they may be different by now, so look first
	Ask      []string               `json:"ask,omitempty"`    // files that are committed only if the owner says so
	Raised   bool                   `json:"raised,omitempty"` // by the check, for what these files were then. It asks again if that still holds
	Doubts   map[string]Doubt       `json:"doubts,omitempty"` // why each of these is asked about, unless the check did
	Agreed   []string               `json:"agreed,omitempty"` // he has
	Said     domain.MessageID       `json:"said,omitempty"`   // what the first turn that changed them carried out
	Read     domain.MessageID       `json:"read,omitempty"`   // while it waits for him to let it go: the last thing of his that was read
	Title    string                 `json:"title,omitempty"`  // what the change does, for its commit
	Only     bool                   `json:"only,omitempty"`   // he has had them checked with that in them, and has not said that it may be committed
	Heard    string                 `json:"heard,omitempty"`  // of why they wait, with nothing changed since. He is not told that again
	HalfDone                        // in them

	// Past is the last message in each of the conversations that does not count any more.
	// It is about something else, or he has let this go since.
	Past map[domain.ThreadID]domain.MessageID `json:"past,omitempty"`

	Permission domain.PermissionMode `json:"permission,omitempty"` // the least of the turns that changed them
	Proved     bool                  `json:"proved,omitempty"`     // all of these turns surely came of the owner's own doing
}

// HalfDone is what he has asked for that broke off and is not done yet.
type HalfDone struct {
	Half []domain.MessageID `json:"half,omitempty"` // the last one last
	Vain []domain.MessageID `json:"vain,omitempty"` // what he has said since that broke off as well, or that he stopped. It has finished none of it
}

// Doubt is why a file may hold something that is not of the goal. Without one that is
// not on record.
type Doubt string

const (
	DoubtFound  Doubt = "found"  // it was not as committed when the goal first wrote to it
	DoubtStaged Doubt = "staged" // only part of it is staged, which the owner did
	DoubtTaken  Doubt = "taken"  // what the goal did to it is committed by now, and there is more in it
	DoubtLater  Doubt = "later"  // somebody wrote to it while no turn ran
)

// Fate is what became of files that are not left in the checkout: "restored",
// "committed", or "checked" if that was after they passed.
type Fate struct {
	How   string `json:"how"`
	Text  string `json:"text"`            // the same for the owner
	Aside bool   `json:"aside,omitempty"` // Alex committed them all for something else, and has said so there
}

// Blind is why a device cannot tell what lies in a checkout. Until it can, nothing is
// checked there and nothing committed.
type Blind struct {
	Why   string    `json:"why"`
	Since time.Time `json:"since"`
	Told  []string  `json:"told,omitempty"` // the reasons the owner has heard
}

// Due spaces out the looks that come to nothing: the longer it has been, the longer
// to the next one, up to ten minutes, for he may have put it right just now.
func (b *Blind) Due(now time.Time) bool {
	const tick = 10 * time.Second
	been, step := now.Sub(b.Since), tick
	for step < 10*time.Minute && been >= 4*step {
		step *= 2
	}
	return been%step < tick
}

// StallAfter is how long work goes on without a result before the owner is asked.
const StallAfter = time.Hour

// Hold is why a change waits. Without one it is checked as soon as no turn runs.
type Hold string

const (
	HoldHalf    Hold = "half"    // its turn was stopped or failed
	HoldChoice  Hold = "choice"  // its turn stopped to ask him, and the one after his answer finishes it
	HoldLimit   Hold = "limit"   // its turn ran out of quota, and Alex goes on with it when that is back
	HoldStopped Hold = "stopped" // the owner stopped the check
	HoldFailed  Hold = "failed"  // the check did not pass
	HoldBlocked Hold = "blocked" // the device cannot check or commit it
	HoldAsk     Hold = "ask"     // it cannot be committed without something that is not of this goal
	HoldBack    Hold = "back"    // the owner had it put back out of a copy
	HoldUndone  Hold = "undone"  // the owner undid what is in a commit, so it is as before that
	HoldKept    Hold = "kept"    // checked, but he has said that he wants to see it first
	HoldFree    Hold = "free"    // made in a turn without limits, which nothing is checked after
	HoldRevised Hold = "revised" // the goal or the project changed while it was made
	HoldPassed  Hold = "passed"  // checked, and the project wants no commit
	HoldAfter   Hold = "after"   // another change of the same files is committed first, which goes on by itself
)

// Open tells whether something is still to be done about the files.
func (u *Uncommitted) Open() bool { return u != nil && u.Hold != HoldPassed }

// GoesOn tells whether that is done without the owner.
func (u *Uncommitted) GoesOn() bool { return u.Open() && (u.Hold == "" || u.Hold == HoldAfter) }

// At tells whether the files lie in this checkout.
func (u *Uncommitted) At(node domain.NodeID, repo string) bool {
	return u.Node == node && u.Change.Repository == repo
}

// Names lists files the way the owner is told of them.
func Names(files []string) string {
	text := strings.Join(files[:min(3, len(files))], say.T("、"))
	if len(files) > 3 {
		return say.T("%s 等 %d 个文件", text, len(files))
	}
	return text
}

// LetGo notes that he wants it committed as it is, whatever he has said up to there.
func (u *Uncommitted) LetGo(upTo map[domain.ThreadID]domain.MessageID) {
	u.Read, u.Past, u.Only, u.HalfDone = "", upTo, false, HalfDone{}
}

// What names the files at the start of a sentence.
func (u *Uncommitted) What() string { return cmp.Or(Names(u.Files), say.T("有些文件")) }

func within(list, set []string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return !slices.Contains(set, s) })
}

func without(list, set []string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return slices.Contains(set, s) })
}

func union(lists ...[]string) []string {
	all := slices.Concat(lists...)
	slices.Sort(all)
	return slices.Compact(all)
}

// See compares the record with what the device found after a turn, or when it was
// asked. unsure is for a turn that nobody saw from start to end, so the owner may have
// written there meanwhile. others are the other changes in the checkout. made tells
// whether the turn changed files, and gone what became of the goal's own if none is left.
func (c *MissionControl) See(node domain.NodeID, r protocol.ProjectReport, unsure bool, others ...*Uncommitted) (made bool, gone string) {
	ch, f, was := *r.Change, r.Files, Uncommitted{}
	if c.Uncommitted != nil {
		was = *c.Uncommitted
	}
	if f == nil {
		return c.seeTrees(node, ch, was)
	}
	made = len(f.Made) > 0
	if c.Uncommitted == nil && !made {
		return false, ""
	}
	asked := was.Ask
	if was.Unnamed { // by an earlier version, say. Which of them are of the goal is for the owner to say
		was.Files = without(f.Left, without(f.Made, f.Found))
		asked = was.Files
	}
	next, base := was, cmp.Or(was.Change.Base, ch.Base)
	checked := slices.ContainsFunc(c.Evidence, func(ev CheckResult) bool { return ev.Passed && ev.Commit == f.Head })
	next.Node, next.Unnamed, next.Look, next.Change = node, false, false, ch
	next.Change.Base, next.Change.Branch, next.Change.Conflict, next.Change.DirtyStart = f.Head, f.Branch, "", false
	next.Change.Before = cmp.Or(was.Change.Before, ch.Before)
	own := union(was.Files, f.Made)
	next.Theirs = map[string]string{}
	var back []string // as the owner had them, so there is nothing of the goal's in them any more
	// Where others have gone on from what the goal left, its own is what it was, and is
	// still in the tree it was seen in.
	aside := !made && !unsure && was.writtenOver(f, others)
	if aside {
		next.Change.After = was.Change.After
	}
	var settled, partly []string // all, or more, of what the goal found in them is committed by now, and nothing else
	for _, name := range within(own, f.Left) {
		theirs, now := was.Theirs[name], f.LeftAs[name]
		switch base := f.BaseAs[name]; {
		case aside && base != "" && base == was.Marks[name]: // so is what it made of them
			back = append(back, name)
			continue
		case theirs != "" && theirs == base:
			settled = append(settled, name)
		case theirs != "" && leads(others, name, base, theirs):
			partly = append(partly, name)
		}
		if !slices.Contains(was.Files, name) {
			if theirs = f.FoundAs[name]; unsure || theirs == now { // that may be what a turn nobody saw has left
				theirs = ""
			}
		}
		if theirs != "" && theirs == now {
			back = append(back, name)
		} else if theirs != "" {
			next.Theirs[name] = theirs
		}
	}
	next.Files = without(within(own, f.Left), back)
	if len(next.Files) == 0 {
		c.Uncommitted = nil
		committed := func(name string) bool { _, ok := f.Later[name]; return ok }
		switch {
		case f.Head != base && checked:
			gone = "checked"
		case f.Head != base && (f.Later == nil || len(own) == 0 || slices.ContainsFunc(own, committed)):
			gone = "committed"
		case was.Node != "": // though something else may have been committed
			gone = "restored"
		}
		return made, gone
	}
	// Somebody had changed these before the goal did, and one cannot go without
	// the other. What else lies there stays there, unless a check needed it. If
	// anything is different since, only another check can tell.
	mixed := without(within(f.Made, f.Found), was.Files)
	if made || len(within(asked, f.Left)) < len(asked) {
		asked = within(asked, next.Files)
	}
	asked = slices.DeleteFunc(slices.Clone(asked), func(name string) bool {
		return was.Doubts[name] == DoubtFound && slices.Contains(settled, name)
	})
	// What the goal did to these may be committed, and what is there now newer. A
	// turn that found them clean made all of it.
	var newer []string
	taken := without(f.Taken, union(settled, partly))
	if !checked {
		newer = without(within(was.Files, taken), without(f.Made, f.Found))
	}
	var later []string
	if !aside {
		later = since(was, f, made)
	}
	if unsure {
		mixed, later = union(within(f.Made, next.Files), later), nil
		was.Agreed = without(was.Agreed, mixed)
	}
	next.Agreed = without(within(was.Agreed, f.Left), union(taken, later, back))
	doubt := without(union(mixed, within(f.Staged, next.Files), newer, later), union(next.Agreed, back))
	other := func(name string) bool { seen := was.Marks[name]; return seen != "" && f.LeftAs[name] != seen }
	if was.Raised && (len(doubt) > 0 || len(asked) < len(was.Ask) || slices.ContainsFunc(asked, other)) {
		asked, next.Raised, next.Why = nil, false, ""
	}
	next.Ask = without(union(doubt, asked), union(next.Agreed, back))
	next.Doubts = map[string]Doubt{}
	for _, name := range next.Ask {
		switch {
		case slices.Contains(newer, name):
			next.Doubts[name] = DoubtTaken
		case slices.Contains(later, name):
			next.Doubts[name] = DoubtLater
		case !unsure && slices.Contains(mixed, name):
			next.Doubts[name] = DoubtFound
		case was.Doubts[name] != "":
			next.Doubts[name] = was.Doubts[name]
		case slices.Contains(f.Staged, name):
			next.Doubts[name] = DoubtStaged
		}
	}
	next.Marks = map[string]string{}
	for _, name := range union(next.Files, next.Agreed) {
		if next.Marks[name] = f.LeftAs[name]; aside {
			next.Marks[name] = was.Marks[name]
		}
	}
	if next.Hold == HoldAsk && !slices.Equal(next.Ask, was.Ask) {
		next.Why = "" // that was about other files
	}
	c.Uncommitted, c.Gone = &next, nil
	return made, ""
}

// since names the files that somebody wrote to after they were last seen and before
// the turn that is told of, or before now. That was not the goal, for its turns are
// told of one after another.
func since(was Uncommitted, f *protocol.ProjectFiles, made bool) (later []string) {
	then := f.LeftAs
	if made {
		then = f.FoundAs
	}
	for _, name := range within(union(was.Files, was.Agreed), f.Left) {
		if seen, now := was.Marks[name], then[name]; seen != "" && now != "" && now != seen {
			later = append(later, name)
		}
	}
	return later
}

// seeTrees does so for a device that cannot name files. What it finds is the
// goal's if the checkout is as the goal's last turn left it.
func (c *MissionControl) seeTrees(node domain.NodeID, ch protocol.ProjectChange, was Uncommitted) (made bool, gone string) {
	if ch.Before == ch.After {
		return false, ""
	}
	known := was.Node == node && was.Change.After == ch.Before && was.Change.Base == ch.Base && was.Change.Branch == ch.Branch
	if known && ch.After == was.Change.Before {
		c.Uncommitted = nil
		return true, "restored"
	}
	next := was
	if known {
		ch.Before, ch.DirtyStart = was.Change.Before, was.Change.DirtyStart
	}
	next.Node, next.Change, next.Files, next.Unnamed, next.Ask, next.Agreed = node, ch, nil, true, nil, nil
	c.Uncommitted, c.Gone = &next, nil
	return true, ""
}

// Held tells whether the files stay unchecked until the owner says something, or until
// their device can tell again what they are.
func (c MissionControl) Held() bool {
	return c.Uncommitted.Open() && (!c.Uncommitted.GoesOn() || c.Blind != nil)
}

// Mixed tells whether something would be committed that takes the owner's word.
func (u *Uncommitted) Mixed() bool { return len(u.Ask) > 0 || u.Change.DirtyStart }

// Agree takes the owner's word for what he was asked about. An earlier version asked
// without a name, and as long as nobody has looked he has not heard one.
func (u *Uncommitted) Agree() {
	if u.Hold == HoldAsk && (!u.Unnamed || !u.Look) {
		u.Agreed, u.Ask, u.Raised, u.Change.DirtyStart = union(u.Agreed, u.Ask), nil, false, false
	}
}

// Rest says where a goal stands once nothing runs for it. The files on record
// come first, then how far the goal had got. It reports whether there was either.
func (c *MissionControl) Rest(now, askAt time.Time) bool {
	u := c.Uncommitted
	if !u.Open() {
		return c.Return()
	}
	c.Node, c.CWD = u.Node, u.Change.Repository
	if u.Hold == HoldAfter {
		c.Phase, c.Detail, c.Asked, c.Since, c.AskAt = "checking", u.Why, false, now, time.Time{}
		return true
	}
	if u.Hold != "" { // there is nothing to ask him while Alex goes on by itself
		c.Phase, c.Detail, c.Asked, c.AskAt = "review", u.Why, u.Hold != HoldLimit, time.Time{}
		return true
	}
	step := "check"
	if c.Job != nil {
		step = c.Job.Step
	}
	c.Phase, c.Detail, c.Asked, c.Since, c.AskAt = "closing", "", false, now, askAt
	switch step {
	case "check":
		c.Phase, c.Detail = "checking", say.T("正在独立检查候选改动")
	case "integrate":
		c.Detail = say.T("检查通过，正在提交到 %s", cmp.Or(c.Job.Change.Branch, say.T("目标分支")))
	case "release":
		c.Detail = say.T("已核对集成分支，等待演练站切换和健康检查")
	}
	return true
}

// Leftover says what lies in the checkout if the goal is closed now. The owner
// may close it all the same, once he knows.
func (c MissionControl) Leftover() string {
	var all []string
	switch u := c.Uncommitted; {
	case u.Open() && u.Unnamed:
		all = append(all, say.T("还有改动没提交"))
	case u.Open():
		all = append(all, say.T("还有 %d 个文件改了没提交：%s", len(u.Files), Names(u.Files)))
	}
	switch {
	case len(c.Unseen) > 0 && c.Blind != nil:
		all = append(all, say.T("有一轮，还不知道它改了哪些文件，因为设备看不清项目目录：%s", c.Blind.Why))
	case c.Blind != nil:
		all = append(all, say.T("设备看不清项目目录，不知道现在还有哪些改动：%s", c.Blind.Why))
	case len(c.Unseen) > 0:
		all = append(all, say.T("有一轮，还不知道它改了哪些文件"))
	}
	return strings.Join(all, say.T("；"))
}

// Heard takes a turn off the list of those that never said what they changed.
func (c *MissionControl) Heard(sid domain.SessionID) bool {
	n := len(c.Unseen)
	c.Unseen = slices.DeleteFunc(slices.Clone(c.Unseen), func(id domain.SessionID) bool { return id == sid })
	return len(c.Unseen) < n
}

// Mark names what is left over, for whoever is told of it now and answers later.
func (c MissionControl) Mark() string {
	switch u, n := c.Uncommitted, len(c.Unseen); {
	case n > 0:
		return "left_" + string(c.Unseen[n-1])
	case u.Open():
		return "left_" + u.Change.After[:min(12, len(u.Change.After))]
	}
	return ""
}

// Anew is the record of a goal that starts over, because it was changed or taken
// up again. All that stays is what lies in the checkout, and its check goes on.
func (c MissionControl) Anew(revision int, now, askAt time.Time) string {
	if c.Uncommitted == nil && len(c.Unseen) == 0 {
		return ""
	}
	next := MissionControl{Generation: domain.NewID("gen"), Revision: revision, Thread: c.Thread, Node: c.Node, CWD: c.CWD, Harness: c.Harness,
		Uncommitted: c.Uncommitted, Unseen: c.Unseen, Apart: c.Apart, Since: now}
	if c.Uncommitted.Open() && c.Uncommitted.Hold == "" {
		next.Job, next.Evidence = c.Job, c.Evidence
	}
	if next.Rest(now, askAt); c.Phase == "working" || c.Phase == "repairing" { // that turn still runs
		next.Phase, next.Detail, next.Asked, next.AskAt = "working", say.T("正在执行当前指令"), false, askAt
	}
	raw, _ := json.Marshal(next)
	return string(raw)
}

// Resumed is the record of a goal that he had closed and speaks about again. Only his
// word is taken back: what was checked stays proven, and waits for that word as before.
func (c MissionControl) Resumed(revision int, now, askAt time.Time) string {
	if c.Revision != revision || c.Uncommitted.Open() || len(c.Unseen) > 0 || !c.VerifiedJob() && (!c.Return() || !c.VerifiedJob()) {
		return c.Anew(revision, now, askAt)
	}
	c.Generation, c.Word = domain.NewID("gen"), ""
	c.Phase, c.Asked, c.AskAt = "review", true, time.Time{}
	raw, _ := json.Marshal(c)
	return string(raw)
}

// of is the same record for another version of the goal.
func (c MissionControl) of(revision int) string {
	if c.Revision = revision; c.Uncommitted != nil {
		c.Uncommitted.Revision = revision
	}
	raw, _ := json.Marshal(c)
	return string(raw)
}

// ParseControl reads the record of a goal. An earlier version kept a change that
// is not committed only in the job that was to check it.
func ParseControl(raw string) (c MissionControl, err error) {
	if raw == "" {
		return c, nil
	}
	if err = json.Unmarshal([]byte(raw), &c); err != nil || c.Uncommitted != nil || c.Job == nil || c.Phase == "done" || c.Job.Step == "release" && c.Phase != "closing" && c.Phase != "working" {
		return c, err
	}
	u := &Uncommitted{Node: c.Node, Change: c.Job.Change, Files: c.Job.Paths, Unnamed: len(c.Job.Paths) == 0, Threads: []domain.ThreadID{c.Thread}, Revision: c.Revision}
	failed := slices.ContainsFunc(c.Evidence, func(ev CheckResult) bool { return !ev.Passed })
	switch {
	case c.Job.Step == "release":
		u.Files, u.Unnamed = nil, false
	case c.VerifiedJob() && c.Job.Finish != "verify":
		return c, nil
	case c.VerifiedJob():
		u.Hold = HoldPassed
	case c.Phase == "repairing", failed:
		u.Hold, u.Why = HoldFailed, c.Detail
	case c.Phase == "review" && u.Change.DirtyStart:
		u.Hold, u.Why = HoldAsk, c.Detail
	case c.Phase == "review":
		u.Hold, u.Why, u.Look = HoldBlocked, c.Detail, true
	}
	u.Look = u.Look || u.Unnamed && u.Hold != "" // so that the page can name them
	c.Uncommitted = u
	return c, nil
}
