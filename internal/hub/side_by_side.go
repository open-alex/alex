package hub

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// The owner has several conversations at work at once, and none of them sees what
// another one is at. A model can look, and is told when it begins where another one
// is changing files.

// turnsNow are the turns under way in other conversations.
type turnsNow map[domain.ThreadID]turnNow

type turnNow struct {
	thread domain.Thread
	sess   domain.Session
	began  time.Time
}

// turnsBeside lists what goes on beside the turn of a session. Only a turn that works
// for the owner, where nobody else reads along, sees any, and only those of
// conversations that are his alone.
func turnsBeside(ctx context.Context, h *Hub, sess domain.Session, th domain.Thread) turnsNow {
	if h == nil || !h.localProfileAllowed(ctx, th) {
		return nil
	}
	if by := worksFor(ctx, h, sess); by.Name != theOwner && by.Name != itself {
		return nil
	}
	live, err := h.store.LiveTurns(ctx, "")
	if err != nil {
		return nil
	}
	now := turnsNow{}
	for _, d := range live {
		id := d.Item.ThreadID
		if d.State != "sent" || id == th.ID {
			continue
		}
		other, err := h.store.GetThread(ctx, id)
		if err != nil || !h.localProfileAllowed(ctx, other) {
			continue
		}
		at, err := h.store.GetSession(ctx, d.Item.SessionID)
		if err != nil || !at.Status.UnderWay() {
			continue
		}
		began, err := h.store.TurnBegan(ctx, d.Item)
		if err != nil {
			continue
		}
		now[id] = turnNow{thread: other, sess: at, began: began}
	}
	return now
}

// mark adds to each conversation in the result of a tool what its turn is at. One that
// comes up several times has it once.
func (now turnsNow) mark(ctx context.Context, h *Hub, result map[string]any, files int) {
	for _, in := range result {
		if rows, ok := in.([]map[string]any); ok {
			for _, row := range rows {
				now.mark(ctx, h, row, 8)
			}
		}
	}
	id, _ := result["thread_id"].(domain.ThreadID)
	if turn, ok := now[id]; ok {
		result["running"] = turn.at(ctx, h, files)
		delete(now, id)
	}
}

// at describes a turn: the step it is at, what it said last, and what it changed.
func (turn turnNow) at(ctx context.Context, h *Hub, most int) map[string]any {
	_, state := whereAt(ctx, h, turn.thread)
	if turn.sess.Status == domain.SessionWaitingApproval {
		state = threadStates["waiting_approval"]
	}
	out := map[string]any{"since": turn.began.Local().Format("01-02 15:04"), "state": state}
	if dir := given(turn.dir()); dir != "" {
		out["directory"] = dir
	}
	if said := lastSaid(ctx, h, turn.thread.ID); said != "" {
		out["said_last"] = said
	}
	steps, err := h.store.StepsSince(ctx, turn.thread.ID, turn.began)
	if err != nil {
		return out
	}
	for _, run := range slices.Backward(steps) {
		if run.Kind == "thinking" {
			continue
		}
		key, open := "last_step", run.Status == "running" || run.Status == "pending" || run.Status == "started"
		if open {
			key = "step"
		}
		if out[key] == nil {
			run = bareStep(run)
			out[key] = oneLine(protocol.HumanizeTool(run.Tool).DisplayName+" "+cmp.Or(run.Target, run.InputPreview), 160)
		}
		if open {
			delete(out, "last_step") // helpers may have ended theirs since
			break
		}
	}
	files := turn.changed(steps)
	if left := len(files) - most; left > 0 {
		out["changed_files_left_out"] = left
		files = files[left:]
	}
	if len(files) > 0 {
		for i := range files {
			files[i] = below(files[i], turn.dir())
		}
		out["changed_files"] = files
	}
	return out
}

func (turn turnNow) dir() string { return cmp.Or(turn.sess.WorktreePath, turn.sess.CWD) }

// changed are the files a turn changed so far, the latest last. What a command
// wrote is not known until the turn has ended.
func (turn turnNow) changed(steps []domain.ToolRun) (files []string) {
	for _, run := range steps {
		for _, path := range wrote(run) {
			if !filepath.IsAbs(path) && filepath.IsAbs(turn.dir()) {
				path = filepath.Join(turn.dir(), path)
			}
			files = append(slices.DeleteFunc(files, func(f string) bool { return f == path }), path)
		}
	}
	return files
}

// below writes a path as seen from a directory that it is in.
func below(path, dir string) string {
	if rel, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return path
}

func isBelow(path, dir string) bool {
	return filepath.IsAbs(dir) && protocol.IsWithinScopeRoots(path, []string{dir})
}

// repositoryAt is the root of the checkout that a directory is in, and all the names its
// repository goes by. Two checkouts with one in common are of the same repository.
func repositoryAt(ctx context.Context, h *Hub, node domain.NodeID, dir string) (root string, names []string) {
	info := h.nodes.lookedAt(ctx, node, dir)
	root = cmp.Or(info.GitRoot, info.Dir, dir)
	names = []string{string(node) + "|" + cmp.Or(info.Repository, root)}
	deepest, id := 0, ""
	near := func(on domain.NodeID, path, repository string) {
		in := isBelow(dir, path)
		if info.GitRoot != "" { // or it could be another repository around this one
			in = path == info.GitRoot || path == dir
		}
		if in && on == node && repository != "" && len(path) > deepest {
			deepest, id = len(path), repository
		}
	}
	if projects, err := h.store.ListProjects(ctx); err == nil {
		for _, p := range projects {
			for _, f := range p.Folders {
				near(f.NodeID, f.Path, f.RepositoryID)
			}
		}
	}
	if known, err := h.repoState(ctx); err == nil {
		for _, g := range known.groups() {
			for _, c := range g.Locations {
				near(c.Node, c.Path, g.ID)
			}
		}
	}
	if id != "" {
		names = append(names, id)
	}
	return root, names
}

const (
	besideLimit = 700 // characters
	besideMost  = 3   // places
	besideRepos = 8   // that are looked at
	besideAge   = 3 * 24 * time.Hour
)

// tellBeside adds to what a turn is told which other changes there are to the repository it
// is about to work in: those in other worktrees that are in no branch of a remote yet, and
// the files that turns under way are changing. It is put together when the turn goes out:
// one that waited in line for another would hear of work that is long done.
func tellBeside(ctx context.Context, h *Hub, node domain.NodeID, p protocol.DispatchCommandParams) string {
	if p.PermissionMode == domain.PermPlan || p.OnlyTool != "" {
		return p.LedgerBlock
	}
	sess, err := h.store.GetSession(ctx, p.SessionID)
	th, e := h.store.GetThread(ctx, p.ThreadID)
	if err != nil || e != nil || !h.localProfileAllowed(ctx, th) {
		return p.LedgerBlock
	}
	if by := worksFor(ctx, h, sess); by.Name != theOwner && by.Name != itself {
		return p.LedgerBlock
	}
	list := openBeside(ctx, h, node, th, p.CWD)
	known := map[string]bool{}
	for _, c := range list {
		known[c.root] = true
	}
	for _, c := range turnsChanging(ctx, h, node, sess, th, p.CWD) {
		if c.sess.NodeID != node || !known[c.root] {
			list = append(list, c)
		}
	}
	if len(list) == 0 {
		return p.LedgerBlock
	}
	const end = "\n</alex_delta>"
	block := cmp.Or(strings.TrimSuffix(p.LedgerBlock, end), "<alex_delta>")
	limit := min(besideLimit, hookLimit-utf8.RuneCountInString(block+end))
	for most := 5; most >= 0; most-- {
		var b strings.Builder
		fmt.Fprintf(&b, "\n[同时在改] %s 时，别处还有这些改动没合进去。要动同样的文件或者做同一件事，先用 %s 传 thread_id 看它做到哪，要协调就用 alex_session_send 告诉它。", h.now().Local().Format("15:04"), recapTool)
		for _, c := range list[:min(besideMost, len(list))] {
			b.WriteString("\n- " + c.where(ctx, h, node))
			latest := c.files[max(0, len(c.files)-most):]
			if b.WriteString("：" + strings.Join(latest, "、")); len(latest) < c.total {
				fmt.Fprintf(&b, " 等 %d 个文件", c.total)
			}
		}
		if left := len(list) - besideMost; left > 0 {
			fmt.Fprintf(&b, "\n- 另有 %d 处", left)
		}
		if note := strings.ReplaceAll(b.String(), "</", `<\/`); utf8.RuneCountInString(note) <= limit {
			return block + note + end
		}
	}
	return p.LedgerBlock
}

// besideChange is one place where the repository is being changed.
type besideChange struct {
	turnNow                     // whose, if that is known
	root    string              // of its checkout, left out if it is the one this turn works in
	files   []string            // as seen from there
	total   int                 // also those left out
	open    protocol.OpenChange // what Git has on record
}

func (c besideChange) where(ctx context.Context, h *Hub, node domain.NodeID) string {
	var parts []string
	if c.thread.ID != "" {
		parts = append(parts, "《"+plainLabel(feishu.CleanThreadTitle(c.thread.Title), 30)+"》"+string(c.thread.ID))
	}
	if c.sess.ID != "" && c.sess.NodeID != node {
		parts = append(parts, "在设备 "+nameOfDevice(ctx, h, c.sess.NodeID)+" 上")
	} else if c.root != "" {
		parts = append(parts, "在 "+c.root)
	}
	if c.open.Branch != "" {
		parts = append(parts, "分支 "+plainLabel(c.open.Branch, 60))
	}
	if c.open.Commits > 0 {
		parts = append(parts, fmt.Sprintf("已提交 %d 个：%s", c.open.Commits, plainLabel(c.open.Subject, 50)))
	}
	return strings.Join(parts, "，")
}

// openBeside asks the device what other worktrees have, the latest first.
func openBeside(ctx context.Context, h *Hub, node domain.NodeID, th domain.Thread, cwd string) (list []besideChange) {
	dirs := []string{cwd}
	if !filepath.IsAbs(cwd) {
		dirs = repositoriesFor(ctx, h, node, th.ID)
	}
	found := make([]protocol.WorkdirInfo, len(dirs))
	var all sync.WaitGroup
	for i, dir := range dirs {
		all.Go(func() { found[i], _ = h.nodes.changesAt(ctx, node, dir) })
	}
	all.Wait()
	seen := map[string]bool{}
	for _, info := range found {
		for _, open := range info.Open {
			if seen[open.Dir] {
				continue
			}
			seen[open.Dir] = true
			c := besideChange{root: open.Dir, files: open.Files, total: open.Total, open: open}
			id, err := h.store.WhoWorksIn(ctx, node, open.Dir, h.now().Add(-besideAge))
			if err == nil && id == th.ID {
				continue // its own
			}
			if who, e := h.store.GetThread(ctx, id); err == nil && e == nil && h.localProfileAllowed(ctx, who) {
				c.thread = who
			}
			list = append(list, c)
		}
	}
	slices.SortStableFunc(list, func(a, b besideChange) int { return b.open.At.Compare(a.open.At) })
	return list
}

// repositoriesFor are those of its project on that device. A conversation that was given no
// directory makes a worktree of its own there. Until it is in a project itself, that of the
// conversation which handed the work out counts.
func repositoriesFor(ctx context.Context, h *Hub, node domain.NodeID, tid domain.ThreadID) (dirs []string) {
	from, _ := h.store.DeskSentFrom(ctx)
	ids := append([]domain.ThreadID{tid}, from[tid]...)
	filed, err := h.store.FiledThreads(ctx, ids)
	if err != nil {
		return nil
	}
	i := slices.IndexFunc(ids, func(id domain.ThreadID) bool { return filed[id].Project != "" })
	projects, err := h.store.ListProjects(ctx)
	if i < 0 || err != nil {
		return nil
	}
	for _, p := range projects {
		for _, f := range p.Folders {
			if p.ID == filed[ids[i]].Project && f.NodeID == node && f.VCS == "git" && len(dirs) < besideRepos {
				dirs = append(dirs, f.Path)
			}
		}
	}
	return dirs
}

// turnsChanging are the turns under way that change the repository, by the steps they have
// reported. These may be on another device, or in this very checkout.
func turnsChanging(ctx context.Context, h *Hub, node domain.NodeID, sess domain.Session, th domain.Thread, cwd string) (list []besideChange) {
	if !filepath.IsAbs(cwd) {
		return nil
	}
	now := turnsBeside(ctx, h, sess, th)
	if len(now) == 0 {
		return nil
	}
	root, names := repositoryAt(ctx, h, node, cwd)
	for _, turn := range now {
		steps, err := h.store.StepsSince(ctx, turn.thread.ID, turn.began)
		files := turn.changed(steps)
		if err != nil || len(files) == 0 {
			continue
		}
		its := ""
		if filepath.IsAbs(turn.sess.CWD) {
			at, others := repositoryAt(ctx, h, turn.sess.NodeID, turn.sess.CWD)
			if slices.ContainsFunc(others, func(n string) bool { return slices.Contains(names, n) }) {
				its = cmp.Or(turn.sess.WorktreePath, at)
			}
		}
		if its == "" && turn.sess.NodeID == node { // it was begun elsewhere and came here
			its = root
		}
		dirs := []string{its}
		if its != root {
			dirs = append(dirs, turn.dir()) // the same one, if there is a link in its path
		}
		var in []string
		for _, f := range files {
			if i := slices.IndexFunc(dirs, func(dir string) bool { return isBelow(f, dir) }); i >= 0 {
				in = append(in, below(f, dirs[i]))
			}
		}
		if len(in) > 0 {
			if its == root {
				its = ""
			}
			list = append(list, besideChange{turnNow: turn, root: its, files: in, total: len(in)})
		}
	}
	slices.SortFunc(list, func(a, b besideChange) int {
		return cmp.Or(b.began.Compare(a.began), cmp.Compare(a.thread.ID, b.thread.ID))
	})
	return list
}
