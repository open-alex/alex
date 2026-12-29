package hub

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// workedIn are the directories a conversation worked in, the likeliest first: where it
// changed files last, and where it was begun. It may have gone to another repository,
// or to another worktree, without anybody telling Alex.
func workedIn(ctx context.Context, h *Hub, sess domain.Session) (dirs []string) {
	add := func(dir string) {
		if filepath.IsAbs(dir) && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	steps, _ := h.store.ListToolRunsByThread(ctx, sess.ThreadID, 1000)
	for _, file := range slices.Backward(turnNow{sess: sess}.changed(steps)) {
		if add(filepath.Dir(file)); len(dirs) == 20 {
			break
		}
	}
	for _, dir := range append([]string{sess.WorktreePath, sess.CWD}, sess.ScopeRoots...) {
		add(dir)
	}
	return dirs
}

// findCommit has the device find the repository of the commit that a wait is for, in the
// directory that was named or where the conversation worked. The one of its project is
// only the last to be looked at. What is not found now is not waited for: nothing would
// ever come of it, and the owner would be asked why.
func findCommit(ctx context.Context, h *Hub, q *waitRequest, sess domain.Session, named string, project store.HostedProject) error {
	if !gitObject.MatchString(q.Commit) || !branchText.MatchString(q.Branch) || strings.Contains(q.Branch, "..") {
		return say.Errorf("请指定提交和完整分支引用")
	}
	node, dirs := sess.NodeID, []string{named}
	if named == "" {
		dirs = workedIn(ctx, h, sess)
		if project.Repository != "" && (len(dirs) == 0 || node == project.NodeID) {
			node = project.NodeID
			if !slices.Contains(dirs, project.Repository) {
				dirs = append(dirs, project.Repository)
			}
		}
	} else if !filepath.IsAbs(named) && !strings.HasPrefix(named, "~/") {
		return say.Errorf("目录要写绝对路径")
	}
	if len(dirs) == 0 {
		return say.Errorf("这条对话没有用到哪个目录，不知道该到哪个仓库查提交")
	}
	raw, err := h.nodes.callRPC(ctx, node, protocol.MethodFindCommit, protocol.CommitQuery{Dirs: dirs, Commit: q.Commit, Branch: q.Branch}, h.nodes.patience)
	var place protocol.CommitPlace
	if err == nil {
		err = json.Unmarshal(raw, &place)
	}
	switch refused, ok := errors.AsType[*protocol.WireError](err); {
	case ok && refused.Ours:
		return refused
	case errors.Is(err, errOldDevice):
		return errOldDevice
	case err != nil || place.Repository == "":
		return say.Errorf("设备 %s 没有回应，没法核对提交在哪个仓库", nameOfDevice(ctx, h, node))
	}
	q.Node, q.Repository = node, place.Repository
	if q.Subject = plainLabel(q.Subject, 95); q.Subject == "" {
		q.Subject = plainLabel(place.Subject, 95)
	}
	return nil
}
