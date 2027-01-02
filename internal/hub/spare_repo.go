package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A repository of a project is on one device, its home. For each the owner names
// others that may work on it too, and the branch they begin from. Alex keeps it ready
// there, gives each conversation a directory and a branch of its own, and records
// verified remote handoffs.
const (
	spareKey      = "spare-repositories" // by project and repository
	spareStateKey = "spare-state:"       // by project, repository and device
	spareWorkKey  = "spare-work:"        // by the key of the directory
	spareKept     = 7 * 24 * time.Hour   // after the last turn
)

type spareChoice struct {
	Nodes  []domain.NodeID `json:"nodes"`
	Branch string          `json:"branch,omitempty"` // what work begins from; the usual one of the remote if empty
}

type spareState struct {
	Head    string    `json:"head,omitempty"` // ready if there is one
	Branch  string    `json:"branch,omitempty"`
	Problem string    `json:"problem,omitempty"`
	At      time.Time `json:"at"`
}

type spareRepo struct {
	spareChoice
	Project, ID, Name, Remote string
	Main                      bool // where the work of the project goes that names none
	Home                      domain.NodeID
	Dir                       string
	called                    []string
}

// spareWork is the directory a conversation has on a device that is not the home.
type spareWork struct {
	Key        string          `json:"key"`
	Repository string          `json:"repository"`
	Name       string          `json:"name"`
	Node       domain.NodeID   `json:"node"`
	Dir        string          `json:"dir"`
	Branch     string          `json:"branch"`
	From       string          `json:"from"`
	Base       string          `json:"base"`
	Project    string          `json:"project,omitempty"`
	Remote     string          `json:"remote,omitempty"`
	Head       string          `json:"head,omitempty"`
	Handoff    string          `json:"handoff,omitempty"` // last independently verified task ref
	Pending    bool            `json:"pending,omitempty"` // a newer turn may have changed the local HEAD
	Dirty      int             `json:"dirty,omitempty"`
	Problem    string          `json:"problem,omitempty"`
	Home       domain.NodeID   `json:"home"`
	HomeDir    string          `json:"home_dir"`
	Thread     domain.ThreadID `json:"thread,omitempty"`
	Sent       string          `json:"sent,omitempty"`    // the last commit that is at home
	SentAs     string          `json:"sent_as,omitempty"` // the branch it is on there
	Owed       bool            `json:"owed,omitempty"`    // it could not be brought home yet
	At         time.Time       `json:"at"`
}

func spareChoices(ctx context.Context, h *Hub) (map[string]spareChoice, error) {
	all := map[string]spareChoice{}
	raw, err := h.store.GetSystemState(ctx, spareKey)
	if errors.Is(err, sql.ErrNoRows) || err == nil && raw == "" {
		return all, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &all)
	}
	return all, err
}

// spareRepos are the repositories of a project that can be had elsewhere, the one its
// work goes to first: the main one, or the first directory if that is one.
func spareRepos(p store.Project) (list []spareRepo) {
	main := ""
	for _, r := range p.Repositories {
		if r.Primary {
			main = r.ID
		}
	}
	for _, f := range p.Folders {
		if f.VCS != "git" || f.RepositoryID == "" || slices.ContainsFunc(list, func(s spareRepo) bool { return s.ID == f.RepositoryID }) {
			continue
		}
		main = cmp.Or(main, f.RepositoryID)
		s := spareRepo{Project: p.ID, ID: f.RepositoryID, Name: path.Base(cmp.Or(f.Remote, f.Path)), Remote: f.Remote, Home: f.NodeID, Dir: f.Path, Main: f.RepositoryID == main}
		s.called = []string{s.Name}
		for _, r := range p.Repositories {
			if r.ID == s.ID {
				s.called = append(s.called, r.Name, r.Alias)
			}
		}
		if s.Main {
			s.called = append(s.called, p.Name)
			list = slices.Insert(list, 0, s)
			continue
		}
		list = append(list, s)
	}
	return list
}

// sparesOf are those of them that the owner lets other devices have.
func sparesOf(ctx context.Context, h *Hub, p store.Project) (list []spareRepo) {
	all, err := spareChoices(ctx, h)
	if err != nil {
		return nil
	}
	for _, s := range spareRepos(p) {
		if s.spareChoice = all[s.key()]; len(s.Nodes) > 0 {
			list = append(list, s)
		}
	}
	return list
}

func allSpares(ctx context.Context, h *Hub) (list []spareRepo) {
	projects, _ := h.store.ListProjects(ctx)
	for _, p := range projects {
		list = append(list, sparesOf(ctx, h, p)...)
	}
	return list
}

func spareCalled(ctx context.Context, h *Hub, is func(spareRepo) bool) (spareRepo, bool) {
	list := allSpares(ctx, h)
	if k := slices.IndexFunc(list, is); k >= 0 {
		return list[k], true
	}
	return spareRepo{}, false
}

// spareNamed looks one up by what an executor calls it. Its id, its address and the name
// of a project say which one is meant. Another name may be that of several repositories,
// and then it has to choose.
func spareNamed(ctx context.Context, h *Hub, name string, fits func(spareRepo) bool) (s spareRepo, ok bool, err error) {
	is := func(other string) bool { return strings.EqualFold(other, name) }
	if s, ok = spareCalled(ctx, h, func(s spareRepo) bool { return fits(s) && (is(s.ID) || is(s.Remote)) }); ok {
		return s, true, nil
	}
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return s, false, err
	}
	var ids, choices []string
	for _, p := range projects {
		for _, r := range spareRepos(p) {
			if r.Main && is(p.Name) {
				if s, ok = spareCalled(ctx, h, func(s spareRepo) bool { return fits(s) && s.key() == r.key() }); ok {
					return s, true, nil
				}
			}
			if slices.ContainsFunc(r.called, is) && !slices.Contains(ids, r.ID) {
				ids = append(ids, r.ID)
				choices = append(choices, "id "+r.ID+"（"+cmp.Or(r.Remote, "没有远端")+"，在 "+nameOfDevice(ctx, h, r.Home)+"）")
			}
		}
	}
	s, ok = spareCalled(ctx, h, func(s spareRepo) bool { return fits(s) && slices.ContainsFunc(s.called, is) })
	if ok && len(ids) > 1 {
		return s, false, say.Errorf("有 %d 个不同的仓库都叫「%s」：%s。按本人的话挑一个，用它的 id 作 name 再调一次。分不清就问本人", len(ids), name, strings.Join(choices, "；"))
	}
	return s, ok, nil
}

func (s spareRepo) key() string { return s.Project + "/" + s.ID }

func (s spareRepo) stateKey(n domain.NodeID) string {
	return spareStateKey + s.key() + ":" + string(n)
}

// splitSpares gives what was chosen for a project as a whole to the repository it was
// about, the main one. Nobody chose anything for the others.
func splitSpares(ctx context.Context, h *Hub) error {
	_, release := once(ctx, h, spareKey)
	defer release()
	all, err := spareChoices(ctx, h)
	if err != nil {
		return err
	}
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return err
	}
	moved := false
	for _, p := range projects {
		choice, whole := all[p.ID]
		if !whole {
			continue
		}
		list := spareRepos(p)
		if len(list) == 0 || !list[0].Main {
			continue
		}
		moved = true
		delete(all, p.ID)
		s := list[0]
		if _, has := all[s.key()]; has {
			continue
		}
		all[s.key()] = choice
		for _, n := range choice.Nodes {
			if was, e := h.store.GetSystemState(ctx, spareStateKey+p.ID+":"+string(n)); e == nil && was != "" {
				err = errors.Join(err, h.store.SetSystemState(ctx, s.stateKey(n), was))
			}
		}
	}
	if !moved || err != nil {
		return err
	}
	raw, _ := json.Marshal(all)
	return h.store.SetSystemState(ctx, spareKey, string(raw))
}

func (s spareRepo) state(ctx context.Context, h *Hub, n domain.NodeID) (st spareState) {
	raw, _ := h.store.GetSystemState(ctx, s.stateKey(n))
	_ = json.Unmarshal([]byte(raw), &st)
	return st
}

func (s spareRepo) keepState(ctx context.Context, h *Hub, n domain.NodeID, st spareState) error {
	st.At = h.now()
	raw, _ := json.Marshal(st)
	return h.store.SetSystemState(ctx, s.stateKey(n), string(raw))
}

func (s spareRepo) failed(ctx context.Context, h *Hub, n domain.NodeID, err error) error {
	return s.keepState(ctx, h, n, spareState{Problem: failureReason(ctx, h, err)})
}

// ready are the devices where a directory can be had at once.
func (s spareRepo) ready(ctx context.Context, h *Hub) (list []domain.NodeID) {
	for _, n := range s.Nodes {
		st := s.state(ctx, h, n)
		if n != s.Home && h.nodes.IsOnline(n) && (st.Head != "" || s.Remote != "" && st.Problem == "") {
			list = append(list, n)
		}
	}
	return list
}

// readyOn are those that can be had on this device at once.
func readyOn(ctx context.Context, h *Hub, n domain.NodeID) []spareRepo {
	return slices.DeleteFunc(allSpares(ctx, h), func(s spareRepo) bool { return !slices.Contains(s.ready(ctx, h), n) })
}

func spareCall(ctx context.Context, h *Hub, n domain.NodeID, q protocol.SpareRepoRequest, timeout time.Duration) (res protocol.SpareRepoResult, err error) {
	raw, err := h.nodes.callRPC(ctx, n, protocol.MethodSpareRepo, q, timeout)
	if err == nil {
		err = json.Unmarshal(raw, &res)
	}
	return res, err
}

// carry takes a pack from one device to another.
func carry(ctx context.Context, h *Hub, from, to domain.NodeID, token string, size int64) error {
	for at := int64(0); at < size; {
		piece, err := spareCall(ctx, h, from, protocol.SpareRepoRequest{Step: protocol.SpareRead, Token: token, Offset: at}, time.Minute)
		if err != nil {
			return err
		}
		if len(piece.Data) == 0 {
			return errors.New("the pack ended early")
		}
		if _, err = spareCall(ctx, h, to, protocol.SpareRepoRequest{Step: protocol.SpareWrite, Token: token, Offset: at, Data: piece.Data}, time.Minute); err != nil {
			return err
		}
		at += int64(len(piece.Data))
	}
	return nil
}

// Background preparation can use a pack from home when the remote is unreachable.
func (s spareRepo) update(ctx context.Context, h *Hub, n domain.NodeID) (spareState, error) {
	return s.prepare(ctx, h, n, s.state(ctx, h, n), false)
}

// Opening a new task only waits briefly. Prefer a prepared head to waiting
// for home, but allow a cold device to take a pack within the same budget.
func (s spareRepo) prepare(ctx context.Context, h *Hub, n domain.NodeID, was spareState, quick bool) (spareState, error) {
	if quick {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
	}
	q := protocol.SpareRepoRequest{Step: protocol.SpareUpdate, ID: s.ID, Remote: s.Remote, Branch: s.Branch, Quick: quick}
	if quick {
		q.Branch = cmp.Or(was.Branch, s.Branch)
	}
	var got protocol.SpareRepoResult
	err := error(say.Errorf("这个仓库没有远端"))
	if s.Remote != "" {
		got, err = spareCall(ctx, h, n, q, 10*time.Minute)
	}
	if err != nil && quick && was.Head != "" {
		return was, nil
	}
	if err != nil && ctx.Err() == nil && !errors.Is(err, errOldDevice) && !errors.Is(err, errNodeOffline) && h.nodes.IsOnline(s.Home) {
		tip, e := spareCall(ctx, h, s.Home, protocol.SpareRepoRequest{Step: protocol.SparePack, Dir: s.Dir, Branch: s.Branch, Tip: true, Have: was.Head}, time.Minute)
		switch {
		case e != nil:
			err = errors.Join(err, e)
		case tip.Commits == 0:
			got, err = protocol.SpareRepoResult{Head: tip.Head, Branch: tip.Branch}, nil
		default:
			if err = carry(ctx, h, s.Home, n, tip.Token, tip.Size); err == nil {
				q.Token, q.Ref, q.Branch = tip.Token, tip.Ref, tip.Branch
				got, err = spareCall(ctx, h, n, q, 10*time.Minute)
			}
		}
	}
	if err != nil {
		return was, err
	}
	st := spareState{Head: got.Head, Branch: got.Branch}
	if quick && (st.Head != was.Head || st.Branch != was.Branch) {
		return st, s.keepState(ctx, h, n, st)
	}
	return st, nil
}

// open gives a conversation the directory it has there, or a new one.
func (s spareRepo) open(ctx context.Context, h *Hub, n domain.NodeID, tid domain.ThreadID) (*spareWork, error) {
	if tid != "" {
		had := spareWorks(ctx, h, func(w spareWork) bool { return w.Thread == tid && w.Repository == s.ID })
		if len(had) > 0 {
			w := had[0]
			if w.Node == n {
				return &w, nil
			}
			if w.Handoff != "" {
				next, err := s.resume(ctx, h, n, w)
				if err != nil {
					return nil, spareHandoffError{err}
				}
				return next, nil
			}
			if w.Remote != "" {
				return nil, say.Errorf("「%s」还没有可核验的交接提交，请在 %s 继续", w.Name, nameOfDevice(ctx, h, w.Node))
			}
		}
	}
	st := s.state(ctx, h, n)
	if s.Remote != "" || st.Head == "" {
		var err error
		st, err = s.prepare(ctx, h, n, st, true)
		if err != nil {
			return nil, err
		}
	}
	id := domain.NewID("w")
	key := strings.ToLower(id[len(id)-10:])
	got, err := spareCall(ctx, h, n, protocol.SpareRepoRequest{Step: protocol.SpareOpen, ID: s.ID, Name: s.Name, Branch: st.Branch, Key: key, Have: st.Head}, 45*time.Second)
	if err != nil {
		return nil, err
	}
	if got.Head == "" || got.Head != st.Head || got.Dir == "" || got.Branch != "alex/"+key {
		return nil, say.Errorf("任务目录与远端基线不一致")
	}
	w := &spareWork{Key: key, Project: s.Project, Remote: s.Remote, Head: got.Head, Repository: s.ID, Name: s.Name, Node: n, Dir: got.Dir, Branch: got.Branch, From: st.Branch, Base: got.Head, Home: s.Home, HomeDir: s.Dir, Thread: tid, At: h.now()}
	return w, w.save(ctx, h)
}

func (w *spareWork) save(ctx context.Context, h *Hub) error {
	raw, _ := json.Marshal(w)
	return h.store.SetSystemState(ctx, spareWorkKey+w.Key, string(raw))
}

func spareWorks(ctx context.Context, h *Hub, is func(spareWork) bool) (list []spareWork) {
	all, _ := h.store.SystemStates(ctx, spareWorkKey)
	for _, raw := range all {
		var w spareWork
		if raw != "" && json.Unmarshal([]byte(raw), &w) == nil && is(w) {
			list = append(list, w)
		}
	}
	slices.SortFunc(list, func(a, b spareWork) int { return b.At.Compare(a.At) })
	return list
}

func spareWorkAt(ctx context.Context, h *Hub, n domain.NodeID, dir string) (spareWork, bool) {
	if given(dir) == "" {
		return spareWork{}, false
	}
	list := spareWorks(ctx, h, func(w spareWork) bool { return w.Node == n && strings.HasPrefix(dir+"/", w.Dir+"/") })
	if len(list) == 0 {
		return spareWork{}, false
	}
	return list[0], true
}

// note tells the executor what kind of directory it is in, and what is not there.
func (w spareWork) note(ctx context.Context, h *Hub) string {
	if w.Key == "" {
		return ""
	}
	home := nameOfDevice(ctx, h, w.Home)
	kind, back := "[仓库副本] ", "每一轮结束时 Alex 把提交送回 "+home+" 的同名分支。"
	if w.Remote != "" {
		kind, back = "[任务仓库] ", "每一轮结束时 Alex 把提交送回 "+home+" 的同名分支；确认是有写权限的私有仓库时，改为同步到远端的同名分支。"
	}
	at := ""
	if w.Head != "" && w.Head != w.Base {
		at = "，当前提交 " + shortSpare(w.Head)
	}
	return kind + w.Dir + " 是「" + w.Name + "」给这条对话单独准备的目录，分支 " + w.Branch + "，从 " + w.From + " 的 " + shortSpare(w.Base) + " 开始" + at + "。原仓库在 " + home + " 的 " + w.HomeDir +
		"。改动和验证都在这里做，提交到当前分支，不要自行推送：" + back + "没提交的改动不会送回去，所以做完一定要提交。" +
		"这里的 localhost 是这台设备，连不到 " + home + " 上的服务。只有要用 " + home + " 上的服务、数据或签名，或者要上线时，才先提交，再用 " + goToRepositoryTool + "（name 写 " + w.Name + "，device 写 " + home + "）换回去做那一步。"
}

func saySpare(ctx context.Context, h *Hub, tid domain.ThreadID, sid domain.SessionID, text string) {
	th, err := h.store.GetThread(ctx, tid)
	if err != nil {
		return
	}
	_, _ = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: tid, SessionID: sid, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
	h.bus.Publish("thread.updated", map[string]any{"thread_id": tid})
}

// finishSpare serializes turn completion, retries and explicit moves.
func (w *spareWork) finishSpare(ctx context.Context, h *Hub) (commits int, changed bool, err error) {
	_, release := once(ctx, h, spareWorkKey+w.Key)
	defer release()
	raw, err := h.store.GetSystemState(ctx, spareWorkKey+w.Key)
	if err != nil {
		return 0, false, err
	}
	if raw == "" { // it has been cleaned up
		return 0, false, nil
	}
	var current spareWork
	if err = json.Unmarshal([]byte(raw), &current); err != nil {
		return 0, false, err
	}
	if current.Node != w.Node || current.Dir != w.Dir {
		return 0, false, nil
	}
	*w = current
	w.At = h.now()
	w.Pending = false
	if w.Remote == "" {
		w.Problem = say.T("没有登记共享远端")
	}
	if w.Remote != "" && (w.sync(ctx, h) || w.Handoff != "" && w.Head == w.Handoff) {
		w.Owed = false
	} else {
		commits, err = w.bringHome(ctx, h)
	}
	// Compare with the record read under the lock, not the caller's possibly
	// stale snapshot. Pending is transient and a baseline is not a new commit.
	changed = w.Head != cmp.Or(current.Head, current.Base) || w.Handoff != current.Handoff ||
		w.Sent != current.Sent || w.SentAs != current.SentAs || w.Owed != current.Owed ||
		w.Head != w.Base && (w.Problem == "") != (current.Problem == "")
	return commits, changed, errors.Join(err, w.save(ctx, h))
}

func (w *spareWork) bringHome(ctx context.Context, h *Hub) (int, error) {
	pack, err := spareCall(ctx, h, w.Node, protocol.SpareRepoRequest{Step: protocol.SparePack, Dir: w.Dir, Have: w.Sent}, time.Minute)
	if err == nil && pack.Commits > 0 {
		if err = carry(ctx, h, w.Node, w.Home, pack.Token, pack.Size); err == nil {
			var took protocol.SpareRepoResult
			took, err = spareCall(ctx, h, w.Home, protocol.SpareRepoRequest{Step: protocol.SpareTake, Dir: w.HomeDir, Token: pack.Token, Ref: pack.Ref, Have: pack.Head, Branch: w.Branch}, 10*time.Minute)
			if err == nil {
				w.Sent, w.SentAs = pack.Head, took.Branch
			}
		}
	}
	if pack.Head != "" {
		w.Head, w.Dirty = pack.Head, pack.Dirty
	}
	w.Owed = err != nil
	return pack.Commits, err
}

func commitsHome(ctx context.Context, h *Hub, sid domain.SessionID, list []spareWork) {
	for _, w := range list {
		was := w.Dirty
		commits, changed, err := w.finishSpare(ctx, h)
		// Files left uncommitted are told on their own, once per count: they are
		// on no branch, whether or not this turn also committed something.
		left := ""
		if w.Dirty > 0 && sid != "" && (changed || w.Dirty != was) {
			left = say.T("还有 %d 个文件没有提交，只在 %s 上", w.Dirty, nameOfDevice(ctx, h, w.Node))
		}
		if !changed {
			if left != "" {
				saySpare(ctx, h, w.Thread, sid, left)
			}
			continue
		}
		home := nameOfDevice(ctx, h, w.Home)
		said := []string{w.receipt(ctx, h)}
		switch {
		case err != nil:
			said = append(said, say.T("提交还没送回 %s：%s。Alex 会接着试", home, failureReason(ctx, h, err)))
		case commits > 0:
			said = append(said, say.T("%d 个提交送回了 %s，在分支 %s 上", commits, home, w.SentAs))
		}
		if left != "" {
			said = append(said, left)
		}
		saySpare(ctx, h, w.Thread, sid, strings.Join(said, say.T("。")))
	}
}

// bringAlong brings home what a turn has done before it goes on elsewhere, and says
// where that is.
func bringAlong(ctx context.Context, h *Hub, sess domain.Session) (string, error) {
	var told []string
	for _, w := range spareWorks(ctx, h, func(w spareWork) bool { return w.Thread == sess.ThreadID && w.Node == sess.NodeID }) {
		// No source RPC for a settled handoff. A new turn marks it pending
		// before the executor can make further changes.
		if !w.synced() {
			if _, _, err := w.finishSpare(ctx, h); err != nil {
				return "", say.Errorf("「%s」的提交没能送回 %s，先不换设备：%s", w.Name, nameOfDevice(ctx, h, w.Home), failureReason(ctx, h, err))
			}
		}
		if w.Dirty > 0 {
			return "", say.Errorf("%s 里还有 %d 个文件没有提交，换设备带不过去。先提交，或者丢掉不要的，再换", w.Dir, w.Dirty)
		}
		if w.Handoff != "" && !w.synced() {
			return "", say.Errorf("「%s」没有可用的交接提交，请在 %s 继续。%s", w.Name, nameOfDevice(ctx, h, w.Node), w.Problem)
		}
		if w.synced() {
			told = append(told, "[任务分支] "+w.receipt(ctx, h))
		} else if w.Sent != "" {
			told = append(told, "[带回的提交] 这条对话在 "+nameOfDevice(ctx, h, w.Node)+" 上做的「"+w.Name+"」，提交已经在 "+nameOfDevice(ctx, h, w.Home)+" 的仓库 "+w.HomeDir+" 里，分支 "+w.SentAs+"，提交 "+w.Sent+"。它没有检出：需要时用 git worktree 另开一个目录，不要动仓库目录里现有的文件。")
		}
	}
	return strings.Join(told, "\n"), nil
}

// spareHere is for an executor that looks for a repository which the owner lets this
// device have too. It gets a directory and goes on in the same turn.
func spareHere(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread, name, device string) (any, error) {
	if name == "" || device != "" && deviceCalled(ctx, h, device) != sess.NodeID || th.MissionID != "" {
		return nil, nil
	}
	s, ok, err := spareNamed(ctx, h, name, func(s spareRepo) bool { return slices.Contains(s.Nodes, sess.NodeID) })
	if !ok || err != nil {
		return nil, err
	}
	if !slices.Contains(s.ready(ctx, h), sess.NodeID) && len(spareWorks(ctx, h, func(w spareWork) bool {
		return w.Thread == sess.ThreadID && w.Repository == s.ID && (w.Node == sess.NodeID || w.Handoff != "")
	})) == 0 {
		return nil, nil
	}
	w, err := s.open(ctx, h, sess.NodeID, sess.ThreadID)
	if err != nil {
		if _, pinned := errors.AsType[spareHandoffError](err); pinned {
			return nil, err
		}
		return nil, s.failed(ctx, h, sess.NodeID, err)
	}
	if w.synced() {
		w.Pending = true
		if err := w.save(ctx, h); err != nil {
			return nil, err
		}
	}
	return map[string]string{"dir": w.Dir, "branch": w.Branch, "note": "不用换设备，代码已经备好，就在这一轮里到这个目录接着做。" + w.note(ctx, h)}, nil
}

// watchSpares keeps the repositories fresh, tries again what could not be brought
// home, and clears away what nobody has needed for a while.
func watchSpares(ctx context.Context, h *Hub) {
	next := time.NewTimer(30 * time.Second)
	defer next.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-next.C:
			for _, s := range allSpares(ctx, h) {
				s.refresh(ctx, h)
			}
			for _, w := range spareWorks(ctx, h, func(w spareWork) bool { return h.nodes.IsOnline(w.Node) && !h.slots.leaving(w.Node) }) {
				tend(ctx, h, w)
			}
			next.Reset(5 * time.Minute)
		}
	}
}

func (s spareRepo) refresh(ctx context.Context, h *Hub) {
	for _, n := range s.Nodes {
		if n == s.Home || !h.nodes.IsOnline(n) || h.slots.leaving(n) {
			continue
		}
		st, err := s.update(ctx, h, n)
		if err != nil {
			log.Printf("spare repository %s on %s: %v", s.Name, n, err)
			st.Problem = failureReason(ctx, h, err)
		}
		_ = s.keepState(ctx, h, n, st)
	}
	h.bus.Publish("project.updated", map[string]string{"id": s.Project})
}

func tend(ctx context.Context, h *Hub, w spareWork) {
	if w.Owed && h.nodes.IsOnline(w.Home) {
		commitsHome(ctx, h, "", []spareWork{w})
		return
	}
	if w.Handoff != "" || w.Owed || h.now().Sub(w.At) < spareKept {
		return
	}
	if sess, err := h.store.GetLatestSessionByThread(ctx, w.Thread); err == nil && !atRest(h, sess) {
		return
	}
	got, err := spareCall(ctx, h, w.Node, protocol.SpareRepoRequest{Step: protocol.SpareClose, Dir: w.Dir, Have: w.Sent}, time.Minute)
	if err != nil {
		log.Printf("spare directory %s on %s: %v", w.Dir, w.Node, err)
	}
	if err == nil && !got.Kept {
		_ = h.store.SetSystemState(ctx, spareWorkKey+w.Key, "")
	}
}

type spareDevice struct {
	ID      domain.NodeID `json:"id"`
	Name    string        `json:"name"`
	Online  bool          `json:"online"`
	Has     bool          `json:"has,omitempty"` // a directory of its own, so there is nothing to keep ready
	On      bool          `json:"on"`
	Ready   bool          `json:"ready"`
	Problem string        `json:"problem,omitempty"`
}

type spareView struct {
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	Main    bool          `json:"main,omitempty"`
	Home    string        `json:"home"`
	Branch  string        `json:"branch"`
	Devices []spareDevice `json:"devices"`
}

func (s spareRepo) view(ctx context.Context, h *Hub, p store.Project, nodes []domain.Node) spareView {
	v := spareView{ID: s.ID, Name: s.Name, Main: s.Main, Home: nameOfDevice(ctx, h, s.Home), Branch: s.Branch, Devices: []spareDevice{}}
	for _, r := range p.Repositories {
		if r.ID == s.ID {
			v.Name = cmp.Or(r.Alias, r.Name, s.Name)
		}
	}
	for _, n := range nodes {
		if n.ID == s.Home {
			continue
		}
		d := spareDevice{ID: n.ID, Name: n.Name, Online: h.nodes.IsOnline(n.ID), On: slices.Contains(s.Nodes, n.ID)}
		d.Has = slices.ContainsFunc(p.Folders, func(f store.ProjectFolder) bool { return f.NodeID == n.ID && f.RepositoryID == s.ID })
		if d.On {
			st := s.state(ctx, h, n.ID)
			d.Ready, d.Problem = st.Head != "", st.Problem
		}
		v.Devices = append(v.Devices, d)
	}
	return v
}

func projectSpares(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if !h.ownerWorkspace(r) {
			http.Error(w, say.T("请在本人网页打开项目"), http.StatusForbidden)
			return
		}
		var in struct {
			Project    string `json:"project_id"`
			Repository string `json:"repository_id"`
			spareChoice
		}
		in.Project = r.URL.Query().Get("project")
		if r.Method == http.MethodPut && json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&in) != nil {
			http.Error(w, say.T("请检查项目内容"), http.StatusBadRequest)
			return
		}
		projects, err := h.store.ListProjects(ctx)
		nodes, e := h.store.ListNodes(ctx)
		if err = cmp.Or(err, e); err != nil {
			http.Error(w, say.T("项目读取失败"), http.StatusInternalServerError)
			return
		}
		k := slices.IndexFunc(projects, func(p store.Project) bool { return p.ID == in.Project })
		if k < 0 {
			http.Error(w, say.T("这个项目已经不在了，请刷新页面"), http.StatusNotFound)
			return
		}
		list := spareRepos(projects[k])
		switch r.Method {
		case http.MethodGet:
		case http.MethodPut:
			at := slices.IndexFunc(list, func(s spareRepo) bool { return s.ID == in.Repository })
			if at < 0 {
				http.Error(w, say.T("这个项目里没有这个仓库了，请刷新页面"), http.StatusBadRequest)
				return
			}
			s := list[at]
			in.Branch = strings.TrimSpace(in.Branch)
			for _, id := range in.Nodes {
				if id == s.Home || !slices.ContainsFunc(nodes, func(n domain.Node) bool { return n.ID == id }) {
					http.Error(w, say.T("没有这台设备，请刷新页面"), http.StatusBadRequest)
					return
				}
			}
			if err = saveSpares(ctx, h, s, in.spareChoice); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			s.spareChoice = in.spareChoice
			go s.refresh(context.WithoutCancel(ctx), h)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		all, err := spareChoices(ctx, h)
		if err != nil {
			http.Error(w, say.T("项目读取失败"), http.StatusInternalServerError)
			return
		}
		views := []spareView{}
		for _, s := range list {
			s.spareChoice = all[s.key()]
			views = append(views, s.view(ctx, h, projects[k], nodes))
		}
		writeJSON(w, http.StatusOK, map[string]any{"repositories": views})
	}
}

func saveSpares(ctx context.Context, h *Hub, s spareRepo, choice spareChoice) error {
	_, release := once(ctx, h, spareKey)
	defer release()
	all, err := spareChoices(ctx, h)
	if err != nil {
		return err
	}
	was := all[s.key()]
	if all[s.key()] = choice; len(choice.Nodes) == 0 {
		delete(all, s.key())
	}
	raw, _ := json.Marshal(all)
	if err = h.store.SetSystemState(ctx, spareKey, string(raw)); err != nil {
		return err
	}
	if was.Branch != choice.Branch { // what is there now is of another branch
		for _, n := range was.Nodes {
			err = errors.Join(err, h.store.SetSystemState(ctx, s.stateKey(n), ""))
		}
	}
	return err
}
