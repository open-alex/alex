package hub

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// mayBeginIn is for a conversation that he begins in a project. One that goes on stays
// where it is listed.
func mayBeginIn(ctx context.Context, h *Hub, req *SendRequest) error {
	// A continuation never files its current thread. Keep an explicit filing
	// choice for a possible new conversation opened from the queue.
	if req.ThreadID != "" && req.program {
		req.FiledIn = ""
		return nil
	}
	if req.FiledIn != "" && req.program {
		return say.Errorf("请在本人网页打开项目")
	}
	if req.FiledIn == "" {
		// Capture an explicit project before routing can choose a work directory.
		req.FiledIn = req.ProjectID
	}
	if req.FiledIn == "" {
		return nil
	}
	projects, err := h.store.ListProjects(ctx)
	if err == nil && !slices.ContainsFunc(projects, func(p store.Project) bool { return p.ID == req.FiledIn }) {
		err = say.Errorf("选的项目已经不在了，请换一个")
	}
	return err
}

// fileBegun lists a new conversation in the project he began it in. That is his own choice,
// so neither its directory nor what is said there moves it.
func fileBegun(ctx context.Context, h *Hub, req SendRequest, id domain.ThreadID) error {
	if req.FiledIn == "" {
		return nil
	}
	// A dispatch may start in an existing topic. Its project cannot move
	// older conversations that the owner has already put elsewhere.
	var err error
	if req.program || req.firing != nil || req.controlNotice != "" {
		err = h.store.FileDispatched(ctx, id, req.FiledIn)
	} else {
		_, err = h.store.FileInProject(ctx, id, store.Filed{Project: req.FiledIn, By: store.ByOwner.By})
	}
	if errors.Is(err, sql.ErrNoRows) {
		return say.Errorf("选的项目已经不在了，请换一个")
	}
	return err
}
