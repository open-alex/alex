package hub

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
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
	besideMost  = 3   // conversations
)

// tellBeside adds to what a turn is told which other conversations are changing the
// repository it is about to work in. It is put together when the turn goes out: one
// that waited in line for another would hear of work that is long done.
func tellBeside(ctx context.Context, h *Hub, node domain.NodeID, p protocol.DispatchCommandParams) string {
	if p.PermissionMode == domain.PermPlan || p.BoundedWork || p.OnlyTool != "" || !filepath.IsAbs(p.CWD) {
		return p.LedgerBlock
	}
	sess, err := h.store.GetSession(ctx, p.SessionID)
	th, e := h.store.GetThread(ctx, p.ThreadID)
	if err != nil || e != nil {
		return p.LedgerBlock
	}
	now := turnsBeside(ctx, h, sess, th)
	if len(now) == 0 {
		return p.LedgerBlock
	}
	type change struct {
		turnNow
		root  string
		files []string // as seen from there
	}
	var list []change
	root, names := repositoryAt(ctx, h, node, p.CWD)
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
			list = append(list, change{turn, its, in})
		}
	}
	if len(list) == 0 {
		return p.LedgerBlock
	}
	slices.SortFunc(list, func(a, b change) int {
		return cmp.Or(b.began.Compare(a.began), cmp.Compare(a.thread.ID, b.thread.ID))
	})
	const end = "\n</alex_delta>"
	block := cmp.Or(strings.TrimSuffix(p.LedgerBlock, end), "<alex_delta>")
	limit := min(besideLimit, hookLimit-utf8.RuneCountInString(block+end))
	for most := 5; most >= 0; most-- {
		var b strings.Builder
		fmt.Fprintf(&b, "\n[同时在改] %s 时，这些对话也在改这个仓库。要动同样的文件，先用 %s 传 thread_id 看它做到哪，要协调就用 alex_session_send 告诉它。", h.now().Local().Format("15:04"), recapTool)
		for _, c := range list[:min(besideMost, len(list))] {
			fmt.Fprintf(&b, "\n- 《%s》%s", plainLabel(feishu.CleanThreadTitle(c.thread.Title), 30), c.thread.ID)
			if c.sess.NodeID != node {
				fmt.Fprintf(&b, "，在设备 %s 上", nameOfDevice(ctx, h, c.sess.NodeID))
			} else if c.root != root {
				fmt.Fprintf(&b, "，在 %s", c.root)
			}
			latest := c.files[max(0, len(c.files)-most):]
			if b.WriteString("：" + strings.Join(latest, "、")); len(latest) < len(c.files) {
				fmt.Fprintf(&b, " 等 %d 个文件", len(c.files))
			}
		}
		if left := len(list) - besideMost; left > 0 {
			fmt.Fprintf(&b, "\n- 另有 %d 条", left)
		}
		if note := strings.ReplaceAll(b.String(), "</", `<\/`); utf8.RuneCountInString(note) <= limit {
			return block + note + end
		}
	}
	return p.LedgerBlock
}
