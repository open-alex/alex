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
	}
	if req.FiledIn == "" {
		return nil
	}
	if req.program {
		return say.Errorf("请在本人网页打开项目")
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
	_, err := h.store.FileInProject(ctx, id, store.Filed{Project: req.FiledIn, By: store.ByOwner.By})
	if errors.Is(err, sql.ErrNoRows) {
		return say.Errorf("选的项目已经不在了，请换一个")
	}
	return err
}
