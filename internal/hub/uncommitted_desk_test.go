package hub

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// files is what lies in a checkout: the content of each file by its name.
type files map[string]string

// tree names a state of the files, as git does.
func (f files) tree() string {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(f)) {
		fmt.Fprintf(&b, "%s=%s\n", name, f[name])
	}
	return domain.ComputeHash(b.String())[:40]
}

// contents names what is in some of the files.
func (f files) contents(names []string) map[string]string {
	all := map[string]string{}
	for _, name := range names {
		all[name] = "=" + f[name]
	}
	return all
}

func (f files) differs(g files) (out []string) {
	for name := range f {
		if f[name] != g[name] {
			out = append(out, name)
		}
	}
	for name := range g {
		if _, both := f[name]; !both {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// aTurn is what a device knows of a turn: the files before and after it.
type aTurn struct {
	cmd          protocol.DispatchCommandParams
	head         string // the commit it began at
	start, after files
	before       files // start, or that of a turn before it which Alex has not heard of
	over, blind  bool
	untold       bool     // Alex has not heard what it changed
	did          []string // the files it changed that were not committed when it ended
}

// site is a device with the hosted checkout. It answers as the real one does (see
// project_files.go, project_job.go and project_change.go of the device), and a
// test says what the model, the owner and the check do.
type site struct {
	t   *testing.T
	h   *Hub
	mac *stopDevice

	mu        sync.Mutex // the device answers whenever it is asked
	head      string
	commits   int
	committed files
	now       files
	turns     []*aTurn
	jobs      map[string]protocol.ProjectResult
	seen      map[string]files  // the trees it has told of
	verdict   string            // what checks come to; "" is that they still run
	needs     string            // and only together with this file
	took      []string          // files that Alex has committed
	at        map[string]files  // what is in each commit
	by        map[string]string // the job that committed a file last, or nothing if that was the owner
	slow      bool              // so does a commit
	busy      int               // how often it says so of one before it is done
	undone    protocol.TurnUndone
	old       bool          // it does not say which files are in a commit
	mute      bool          // the next turn ends without a word of what it changed
	dark      string        // why git cannot take a snapshot of the checkout
	stuck     bool          // git fails when the device is asked
	pause     chan struct{} // it takes that long to look through the checkout

	small  func(prompt string) string // what an executor answers to a question asked outside of a conversation
	recent []string                   // the first lines of the last commits
	titles []string                   // those of the changes it has checked

	up      bool
	unheard []protocol.NodeEventParams // happened while it was away
	clock   time.Time
}

func newSite(t *testing.T) *site {
	t.Helper()
	h, mac := hostedDesk(t)
	s := &site{t: t, h: h, mac: mac, head: strings.Repeat("0", 40), jobs: map[string]protocol.ProjectResult{}, seen: map[string]files{}, by: map[string]string{}, up: true, clock: time.Now().Truncate(time.Minute)}
	s.committed = files{"login.go": "1", "title.go": "1", "notes.md": "1"}
	s.now, s.at = maps.Clone(s.committed), map[string]files{s.head: maps.Clone(s.committed)}
	mac.mu.Lock()
	mac.answer, mac.version = s.answer, "3.0.1"
	mac.mu.Unlock()
	mac.drop()
	mac.connect()
	h.SetClock(s.time)
	s.beat()
	return s
}

func (s *site) time() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clock
}

func (s *site) commit() string {
	s.commits++
	s.head = fmt.Sprintf("%040x", s.commits)
	return s.head
}

func (s *site) named(since string) *protocol.ProjectFiles {
	s.seen[s.now.tree()] = maps.Clone(s.now)
	f := &protocol.ProjectFiles{Head: s.head, Branch: "main", Left: s.now.differs(s.committed)}
	f.LeftAs, f.BaseAs = s.now.contents(f.Left), s.committed.contents(f.Left)
	if since != "" {
		f.Later = map[string]string{}
		for _, name := range s.at[since].differs(s.committed) {
			f.Later[name] = s.by[name]
		}
		f.Taken = within(f.Left, slices.Collect(maps.Keys(f.Later)))
	}
	return f
}

// report is what it says at the end of a turn.
func (s *site) report(turn *aTurn, base files) protocol.ProjectReport {
	r := protocol.ProjectReport{Files: s.named(turn.cmd.ObserveSince), Change: &protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: turn.head,
		Before: turn.before.tree(), After: turn.after.tree(), DirtyStart: len(turn.before.differs(base)) > 0}}
	if turn.head != s.head {
		r.Change.Conflict = "执行期间分支或提交已变化，请先核对实际产出"
	}
	turn.names(s, r.Files, turn.after)
	return r
}

// names adds what the turn found and what it made of that.
func (turn *aTurn) names(s *site, f *protocol.ProjectFiles, after files) {
	f.Found, f.Made = turn.start.differs(s.at[turn.head]), turn.before.differs(after)
	f.FoundAs = turn.start.contents(f.Found)
}

func (s *site) answer(msg protocol.WireMessage) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if done := s.pause; done != nil && msg.Method == protocol.MethodProjectProbe && strings.Contains(string(msg.Params), `"kind":"changes"`) {
		go func() {
			<-done
			s.mu.Lock()
			raw, _ := json.Marshal(s.finds(msg))
			s.mu.Unlock()
			s.mac.send(protocol.WireMessage{ID: msg.ID, Result: raw}, nil)
		}()
		return laterOn{}
	}
	return s.finds(msg)
}

func (s *site) finds(msg protocol.WireMessage) any {
	switch msg.Method {
	case protocol.MethodProjectProbe:
		var q protocol.ProjectProbe
		_ = json.Unmarshal(msg.Params, &q)
		if s.dark != "" && q.Kind == protocol.ProbeChanges {
			return &protocol.WireError{Code: -32003, Message: s.dark}
		}
		if q.Kind == protocol.ProbeRecent {
			return protocol.ProbeResult{Recent: s.recent}
		}
		if s.stuck {
			return &protocol.WireError{Code: -32003, Message: "exit status 128"}
		}
		out := protocol.ProbeResult{ProjectReport: protocol.ProjectReport{Files: s.named(q.Since)}}
		if q.Kind != protocol.ProbeStatus {
			now := s.now.tree()
			out.Change = &protocol.ProjectChange{Repository: hostedRepo, Branch: "main", Base: s.head, Before: now, After: now}
			for _, turn := range s.turns {
				if turn.cmd.SessionID != q.Session || q.Session == "" {
					continue
				}
				after := turn.after
				if !turn.over || turn.blind { // there is no snapshot of the end
					after = s.now
				}
				turn.names(s, out.Files, after)
				turn.untold = false
			}
		}
		return out
	case protocol.MethodProjectJob:
		var q protocol.ProjectJob
		_ = json.Unmarshal(msg.Params, &q)
		return s.job(q)
	case protocol.MethodAskOnce:
		var q protocol.AskOnceParams
		_ = json.Unmarshal(msg.Params, &q)
		text := ""
		if s.small != nil {
			text = s.small(q.Prompt)
		}
		switch {
		case text == "breaks":
			return &protocol.WireError{Code: -32003, Message: "claude 没有启动"}
		case text == "takes too long":
			return protocol.AskOnceResult{Failed: "30 秒没有回答"}
		case text == "" && strings.Contains(q.Prompt, "unfinished_requests"):
			text = goesOnWith(q.Prompt)
		case text == "" && strings.Contains(q.Prompt, "messages_in_order"):
			text = `{"choice":"commit","sure":0.99}` // he has said nothing against it
		}
		if text != "" {
			return protocol.AskOnceResult{Text: text}
		}
	case protocol.MethodTurnUndo:
		var q protocol.TurnUndoRequest
		_ = json.Unmarshal(msg.Params, &q)
		out := s.undone
		out.Turn, out.Dir, out.Done = q.Turn, hostedRepo, true
		return out
	}
	return nil
}

// goesOnWith stands in for a model that is asked whether he has had something finished.
func goesOnWith(prompt string) string {
	_, said, _ := strings.Cut(prompt, `"messages_in_order"`)
	said, _, _ = strings.Cut(said, "]")
	if strings.Contains(said, "接着") {
		return `{"choice":"goes_on","sure":0.95}`
	}
	return `{"choice":"not_said","sure":0.95}`
}

func (s *site) job(q protocol.ProjectJob) protocol.ProjectResult {
	key := q.ID + ":" + q.Step
	if q.Step == "stop" {
		s.jobs[q.ID+":check"] = protocol.ProjectResult{Status: "interrupted", Summary: "独立检查进程已停止"}
		return s.jobs[q.ID+":check"]
	}
	if r, done := s.jobs[key]; done {
		return r
	}
	if q.Step == "check" && !slices.Contains(s.titles, q.Title) {
		s.titles = append(s.titles, q.Title)
	}
	keep := func(r protocol.ProjectResult) protocol.ProjectResult {
		s.jobs[key] = r
		return r
	}
	own, was := slices.Concat(q.Paths, q.Agreed), s.seen[q.Change.After]
	if len(q.Paths) == 0 { // from an earlier version, and about all there is
		own = slices.Concat(was.differs(s.committed), was.differs(s.now))
	}
	if s.dark != "" || q.Change.Base != s.head || slices.ContainsFunc(own, func(name string) bool { return was[name] != s.now[name] && q.Over[name] != "="+s.now[name] }) {
		return keep(protocol.ProjectResult{Status: "moved", Summary: "提交检查前发现工作区已变化，保留现有改动"})
	}
	commit := domain.ComputeHash(q.ID)[:40]
	if q.Step == "integrate" && (s.slow || s.busy > 0) {
		s.busy = max(0, s.busy-1)
		return protocol.ProjectResult{Status: "running"}
	}
	if q.Step == "integrate" {
		s.commits++
		s.head, s.took = commit, append(s.took, own...)
		for _, name := range own {
			if s.committed[name], s.by[name] = was[name], q.ID; was[name] == "" {
				delete(s.committed, name)
			}
		}
		s.at[commit] = maps.Clone(s.committed)
		return keep(protocol.ProjectResult{Status: "passed", Summary: "已提交", Commit: commit, BinaryHash: strings.Repeat("b", 64)})
	}
	var others, gone []string
	for _, name := range was.differs(s.committed) {
		if !slices.Contains(own, name) {
			others = append(others, name)
		} else if was[name] == "" && !slices.Contains(q.Agreed, name) {
			gone = append(gone, name)
		}
	}
	switch {
	case len(gone) > 0:
		return keep(protocol.ProjectResult{Status: "review", Summary: "删掉了 " + strings.Join(gone, "、"), Ask: gone, Named: true})
	case s.verdict == "":
		return protocol.ProjectResult{Status: "running"}
	case s.verdict == "passed" && slices.Contains(others, s.needs):
		return keep(protocol.ProjectResult{Status: "review", Summary: "只检查这件事改的文件没通过，和目录里另外这些没提交的文件一起就能通过", Ask: others})
	case s.verdict == "passed":
		return keep(protocol.ProjectResult{Status: "passed", Summary: "检查通过", Commit: commit, BinaryHash: strings.Repeat("b", 64)})
	}
	return keep(protocol.ProjectResult{Status: s.verdict, Summary: wentWrong})
}

// looks counts how often it was asked for all the files.
func (s *site) looks() (n int) {
	s.mac.mu.Lock()
	defer s.mac.mu.Unlock()
	for _, m := range s.mac.got {
		if m.Method == protocol.MethodProjectProbe && strings.Contains(string(m.Params), `"kind":"changes"`) {
			n++
		}
	}
	return n
}

// ticks is the clock of Alex going on while nobody does anything.
func (s *site) ticks(d time.Duration) {
	s.t.Helper()
	for range d / (10 * time.Second) {
		s.later(10 * time.Second)
		s.h.tickControls(s.t.Context())
	}
}

// clears has git work again, and lets time pass until Alex looks, which it does less
// and less often.
func (s *site) clears() {
	s.t.Helper()
	s.mu.Lock()
	s.stuck, s.dark = false, ""
	s.mu.Unlock()
	for range 400 {
		controls, err := s.h.store.Controls(s.t.Context())
		if err != nil {
			s.t.Fatal(err)
		}
		blind, due := false, false
		for _, c := range controls {
			blind = blind || c.Blind != nil
			due = due || c.Blind != nil && c.Blind.Due(s.time().Add(10*time.Second))
		}
		if !blind || !s.up {
			break
		}
		if s.later(10 * time.Second); due {
			s.beat()
			s.h.tickControls(s.t.Context())
		}
	}
	s.later(time.Duration(60-s.time().Second()) * time.Second) // what is held is looked at when a minute begins
	s.settle()
}

// checks says what the check comes to from now on. "committing" is that it passes
// and the commit still runs.
func (s *site) checks(verdict string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slow = verdict == "committing"; s.slow {
		verdict = "passed"
	}
	s.verdict = verdict
}

// edit changes a file, by whoever does it.
func (s *site) edit(name, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if content == "" {
		delete(s.now, name)
	} else {
		s.now[name] = content
	}
}

// commitsItself is the owner committing everything in a terminal.
func (s *site) commitsItself() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range s.now.differs(s.committed) {
		s.by[name] = ""
	}
	s.committed = maps.Clone(s.now)
	s.at[s.commit()] = maps.Clone(s.now)
}

func (s *site) left() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now.differs(s.committed)
}

// running is the turn that the model works on, if there is one.
func (s *site) running() *aTurn {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, turn := range s.turns {
		if !turn.over {
			return turn
		}
	}
	return nil
}

// begin takes up what reached the device since the last look.
func (s *site) begin() {
	s.mac.mu.Lock()
	var all []protocol.DispatchCommandParams
	for _, m := range s.mac.got {
		if m.Method != protocol.MethodDispatchCommand {
			continue
		}
		var cmd protocol.DispatchCommandParams
		_ = json.Unmarshal(m.Params, &cmd)
		if !slices.ContainsFunc(all, func(c protocol.DispatchCommandParams) bool { return c.CommandID == cmd.CommandID }) {
			all = append(all, cmd)
		}
	}
	s.mac.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cmd := range all[len(s.turns):] {
		turn := &aTurn{cmd: cmd, head: s.head, start: maps.Clone(s.now), before: maps.Clone(s.now)}
		for _, was := range s.turns {
			if was.untold && was.cmd.SessionID == cmd.SessionID {
				turn.before, was.untold = was.before, false
			}
		}
		s.turns = append(s.turns, turn)
	}
}

func (s *site) active() (out []domain.SessionID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, turn := range s.turns {
		if !turn.over {
			out = append(out, turn.cmd.SessionID)
		}
	}
	return out
}

// settle lets everything come to rest that goes on by itself, as the clock of
// Alex would, and has the device take up what it was given.
func (s *site) settle() {
	s.t.Helper()
	ctx := s.t.Context()
	for last, rounds := "", 0; ; rounds++ {
		// Alex gives a turn it is just sending five seconds to show up. The clock
		// here skips them, so the device names that turn itself.
		coming := s.coming()
		s.takesUp()
		s.later(time.Minute)
		if s.up {
			s.beat(coming...)
		}
		s.sends()
		s.h.tickControls(ctx)
		s.h.drainPendingMissions(ctx)
		s.takesUp()
		controls, err := s.h.store.Controls(ctx)
		if err != nil {
			s.t.Fatal(err)
		}
		state := fmt.Sprint(len(s.turns))
		for _, mid := range slices.Sorted(maps.Keys(controls)) {
			state += controls[mid].Generation
		}
		if state == last {
			return
		}
		if last = state; rounds > 200 {
			for mid, c := range controls {
				s.t.Logf("%s %+v %+v", mid, c, c.Uncommitted)
			}
			s.t.Fatal("它一直停不下来")
		}
	}
}

// sends has Alex send the words that waited for the device.
func (s *site) sends() {
	s.t.Helper()
	sendWaiting(s.t.Context(), s.h)
	waitForCondition(s.t, 10*time.Second, func() bool { _, busy := s.h.placing.Load(holding{}); return !busy }, "words that waited to go out")
}

// coming are the turns Alex has yet to send.
func (s *site) coming() (out []domain.SessionID) {
	s.t.Helper()
	live, err := s.h.store.LiveTurns(s.t.Context(), "")
	if err != nil {
		s.t.Fatal(err)
	}
	for _, d := range live {
		if d.State == "queued" {
			out = append(out, d.Item.SessionID)
		}
	}
	return out
}

// takesUp waits until the device has what Alex sent it, and has it begin.
func (s *site) takesUp() {
	s.t.Helper()
	waitForCondition(s.t, 30*time.Second, func() bool { // the end of a turn sends the next step by itself
		s.h.mu.Lock()
		defer s.h.mu.Unlock()
		return len(s.h.missionDispatching) == 0
	}, "a step that is just being sent")
	if s.up {
		waitForCondition(s.t, 10*time.Second, func() bool {
			return !slices.ContainsFunc(s.coming(), func(sid domain.SessionID) bool {
				sess, err := s.h.store.GetSession(s.t.Context(), sid)
				return err != nil || sess.Status == domain.SessionRunning
			})
		}, "a turn that is just being sent")
		live, err := s.h.store.LiveTurns(s.t.Context(), "")
		if err != nil {
			s.t.Fatal(err)
		}
		for _, d := range live {
			if d.State == "sent" {
				waitForCondition(s.t, 10*time.Second, func() bool { return s.reached(d.Item.ID) }, "turn "+d.Item.ID+" to reach the device")
			}
		}
	}
	s.begin()
}

// beat has Alex compare what runs with what the device says. It does so message
// by message, so after the answer it has also done so for the last connection.
func (s *site) beat(coming ...domain.SessionID) {
	s.t.Helper()
	beats := s.beats()
	s.mac.heartbeat(append(s.active(), coming...)...)
	waitForCondition(s.t, 10*time.Second, func() bool { return s.beats() > beats }, "the answer to a heartbeat")
}

func (s *site) beats() int {
	s.mac.mu.Lock()
	defer s.mac.mu.Unlock()
	n := 0
	for _, m := range s.mac.got {
		if m.ID == "beat" {
			n++
		}
	}
	return n
}

func (s *site) reached(command string) bool {
	s.mac.mu.Lock()
	defer s.mac.mu.Unlock()
	return slices.ContainsFunc(s.mac.got, func(m protocol.WireMessage) bool {
		return m.Method == protocol.MethodDispatchCommand && strings.Contains(string(m.Params), command)
	})
}

// tells sends news of a turn, or keeps it until the device is back.
func (s *site) tells(cmd protocol.DispatchCommandParams, kind string, payload map[string]any) {
	s.t.Helper()
	raw, err := json.Marshal(ending(cmd, payload))
	if err != nil {
		s.t.Fatal(err)
	}
	s.mac.seq++
	ev := protocol.NodeEventParams{Seq: s.mac.seq, SessionID: cmd.SessionID, EventType: kind, Payload: raw}
	if !s.up {
		s.unheard = append(s.unheard, ev)
		return
	}
	s.arrives(ev)
}

func (s *site) arrives(ev protocol.NodeEventParams) {
	s.t.Helper()
	s.mac.send(protocol.WireMessage{Method: protocol.MethodNodeEvent}, ev)
	waitForCondition(s.t, 10*time.Second, func() bool {
		n, err := s.h.store.GetNode(s.t.Context(), s.mac.id)
		return err == nil && n.LastHubEventSeq >= ev.Seq
	}, "Hub to take the event")
}

func (turn *aTurn) isOver(s *site) {
	turn.over, turn.after = true, maps.Clone(s.now)
	turn.did = within(turn.before.differs(turn.after), turn.after.differs(s.committed))
}

// ends finishes the turn that runs: "done", "failed", or "killed" by a stop.
func (s *site) ends(turn *aTurn, how string) {
	s.t.Helper()
	s.stops(turn, how)
	s.settle()
}

// stops is the end of a turn before Alex has looked at anything else.
func (s *site) stops(turn *aTurn, how string) {
	s.t.Helper()
	s.mu.Lock()
	turn.isOver(s)
	r, mute, dark := s.report(turn, s.committed), s.mute || s.dark != "", s.dark
	s.mute, turn.untold, turn.blind = false, mute, dark != ""
	s.mu.Unlock()
	end := map[string]any{}
	if turn.cmd.ObserveRepo != "" && dark != "" {
		end["project_error"] = dark
	} else if turn.cmd.ObserveRepo != "" && !mute {
		end["project_change"], end["project_files"] = r.Change, r.Files
	}
	kind := protocol.EventSessionError
	switch how {
	case "done":
		kind = protocol.EventSessionCompleted
		s.tells(turn.cmd, protocol.EventAssistantMessage, map[string]any{"text": "好了"})
	case "killed":
		end["error_class"], end["message"], end["stopped"] = domain.ErrProtocol, "signal: killed", true
	default:
		end["error_class"], end["message"] = domain.ErrAPI5xx, "503"
	}
	s.tells(turn.cmd, kind, end)
}

// loses starts the device again while the turn runs. It comes back without it.
func (s *site) loses(turn *aTurn) {
	s.t.Helper()
	s.drop()
	s.mu.Lock()
	turn.isOver(s)
	turn.untold, turn.blind = true, true
	s.mu.Unlock()
	s.later(time.Minute)
	s.back()
	s.settle()
}

func (s *site) drop() {
	s.t.Helper()
	s.up = false
	s.mac.drop()
}

func (s *site) back() {
	s.t.Helper()
	s.mac.connect(s.active()...)
	s.up = true
	s.sends() // or Alex does so by itself in the middle of the heartbeat, and misses the turn in it
	s.takesUp()
	s.beat(s.coming()...)
	for _, ev := range s.unheard {
		s.arrives(ev)
	}
	s.unheard = nil
}

// restart starts Alex again. The device comes back to it, if it is there at all.
func (s *site) restart() {
	s.t.Helper()
	was := s.up
	if was {
		s.drop()
	}
	s.h = restarted(s.t, s.h)
	s.h.cfg.PrivateWeb = privateTestHub(s.t).cfg.PrivateWeb
	s.h.SetClock(s.time)
	s.mac.serve(s.h)
	if was {
		s.back()
	}
}

func (s *site) later(d time.Duration) {
	s.mu.Lock()
	s.clock = s.clock.Add(d)
	s.mu.Unlock()
}

// undo takes back what the last turn did, by the button of the page.
func (s *site) undo(turn *aTurn) {
	s.t.Helper()
	s.mu.Lock()
	s.undone = protocol.TurnUndone{}
	for _, name := range turn.start.differs(turn.after) {
		if content, was := turn.start[name]; was {
			s.now[name], s.undone.Back = content, append(s.undone.Back, name)
		} else {
			delete(s.now, name)
			s.undone.Removed = append(s.undone.Removed, name)
		}
		if s.at[turn.head][name] != s.committed[name] {
			s.undone.Committed, s.undone.InCommit = true, append(s.undone.InCommit, name)
		}
	}
	if s.old {
		s.undone.InCommit = nil
	}
	s.mu.Unlock()
	if w := webCall(s.t, s.h, "POST", "/api/v1/sessions/"+string(turn.cmd.SessionID)+"/undo", map[string]any{"turn": "refs/alex/turn"}, nil); w.Code != 200 {
		s.t.Fatalf("undo: %d %s", w.Code, w.Body)
	}
}

// says is the owner in a conversation. The turn it begins is returned, if one
// does. What the device is needed for is refused while that is away.
func (s *site) says(tid domain.ThreadID, text string, more map[string]any) (res SendResult, turn *aTurn) {
	s.t.Helper()
	body := map[string]any{"thread_id": tid, "prompt": text}
	maps.Copy(body, more)
	w := webCall(s.t, s.h, "POST", "/api/v1/chat/send", body, viaLocal)
	no := w.Code == 400 && (!s.up && strings.Contains(w.Body.String(), "不在线") ||
		s.stuck && strings.Contains(w.Body.String(), "请先核对结果")) // a repair got lost, and the device cannot say yet what it did
	if !no && (w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil) {
		s.t.Fatalf("%q: %d %s", text, w.Code, w.Body)
	}
	s.settle()
	return res, s.running()
}

// goal is the owner giving a goal in some words, and the model starting on it.
func (s *site) goal(text, goal string) (domain.ThreadID, domain.MissionID, *aTurn) {
	s.t.Helper()
	tid := another(s.t, s.h, text, nil).ThreadID
	s.settle()
	turn := s.running()
	if turn == nil {
		s.t.Fatal("the goal reached nobody")
	}
	mid := asks(s.t, s.h, turn.cmd, map[string]any{"action": "goal", "goal": goal})["mission_id"].(string)
	return tid, domain.MissionID(mid), turn
}

func (s *site) control(mid domain.MissionID) store.MissionControl {
	s.t.Helper()
	c, err := s.h.store.Control(s.t.Context(), mid)
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

// onPage does something on the page of a goal.
func (s *site) onPage(mid domain.MissionID, what string, body map[string]any) (int, string) {
	s.t.Helper()
	w := webCall(s.t, s.h, http.MethodPost, "/api/v1/missions/"+string(mid)+"/"+what, body, nil)
	return w.Code, strings.TrimSpace(w.Body.String())
}

func (s *site) confirms(mid domain.MissionID, leave string) (int, string) {
	s.t.Helper()
	m, _ := latestGoal(s.t, s.h, mid)
	return s.onPage(mid, "workspace", map[string]any{"revision": m.CurrentRevisionNo, "action": "complete", "checked": []int{}, "leave": leave})
}

func (s *site) revises(mid domain.MissionID, goal string) {
	s.t.Helper()
	if code, body := s.onPage(mid, "revise", map[string]any{"goal": goal, "reason": "范围变了"}); code != 200 {
		s.t.Fatalf("revise: %d %s", code, body)
	}
}

// replies answers on the page of the goal, or on that of the progress.
func (s *site) replies(mid domain.MissionID, text string) (int, string) {
	s.t.Helper()
	_, it := placed(s.t, s.h, ofMission(mid))
	return s.onPage(mid, "answer", map[string]any{"generation": it.Generation, "instruction": text})
}

// shows is where the goal stands on the page.
func (s *site) shows(mid domain.MissionID) (lane, phase, detail string, it ProgressItem) {
	s.t.Helper()
	lanes, it := placed(s.t, s.h, ofMission(mid))
	return strings.Join(lanes, "+"), it.Phase, it.Detail, it
}
