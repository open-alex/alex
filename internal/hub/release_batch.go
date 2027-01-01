package hub

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// Boards are newest first. Never fall back to an older version just because
// the current version has no usable commit ID.
func latestLive(b publishingBoard) publishingItem {
	for _, it := range b.items {
		if it.State == releaseLive {
			return it
		}
	}
	return publishingItem{}
}

// Only this worker waits for devices. The timer also catches a device that
// was offline at startup, and a batch that arrived in its clone later.
func watchBatches(ctx context.Context, h *Hub) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	var looked time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-h.releaseChecks:
		}
		if now := h.now(); now.Sub(looked) >= pushedEvery {
			looked = now
			lookForPushed(ctx, h)
		}
		boards := readBoards(h.cfg.HomeDir)
		if len(boards) == 0 {
			continue
		}
		origins, err := batchOrigins(ctx, h)
		if err != nil {
			if ctx.Err() == nil {
				deviceLog.Printf("products: cannot look up release repositories: %v", err)
			}
			continue
		}
		for _, board := range boards {
			if err := checkBatch(ctx, h, board, origins); err != nil && ctx.Err() == nil {
				deviceLog.Printf("products: cannot check published batch: %v", err)
			}
		}
	}
}

type batchRepo struct {
	node domain.NodeID
	dir  string
}

// Avoid asking a device about unrelated projects. For repositories not yet
// indexed the device can still verify the origin and both objects locally.
func batchOrigins(ctx context.Context, h *Hub) (map[batchRepo]string, error) {
	out := map[batchRepo]string{}
	add := func(node domain.NodeID, path, remote string) {
		if node == "" || path == "" || remote == "" {
			return
		}
		key := batchRepo{node, path}
		if was, ok := out[key]; ok && !strings.EqualFold(was, remote) {
			remote = "" // conflicting registrations cannot vouch for either origin
		}
		out[key] = remote
	}
	projects, err := h.store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	for _, project := range projects {
		for _, f := range project.Folders {
			add(f.NodeID, f.Path, f.Remote)
			add(f.NodeID, f.GitRoot, f.Remote)
		}
	}
	inventory, err := h.repoState(ctx)
	if err != nil {
		return nil, err
	}
	for _, device := range inventory.Nodes {
		for _, repo := range device.Data.Copies {
			add(device.Node, repo.Main, repo.Remote)
			add(device.Node, repo.Path, repo.Remote)
		}
	}
	return out, nil
}

// Both direct and ported commits must agree with the known checkout.
// Keep the matching scope per board so that a different project's receipt
// cannot suppress this project's receipt of the same commit.
func followBoards(ctx context.Context, h *Hub, boards []publishingBoard) (moved []domain.ThreadID, err error) {
	if len(boards) == 0 {
		return nil, nil
	}
	origins, err := batchOrigins(ctx, h)
	if err != nil {
		return nil, err
	}
	now := h.now()
	for _, board := range boards {
		var conflicts []store.ReleaseCheckout
		for key, origin := range origins {
			if board.repository != "" && !strings.EqualFold(board.repository, origin) {
				conflicts = append(conflicts, store.ReleaseCheckout{Node: key.node, Repo: key.dir})
			}
		}
		versions := map[string]string{}
		for _, items := range [][]publishingItem{board.items, releaseHistory(h.cfg.HomeDir, board)} {
			for _, it := range items {
				for _, id := range it.includes {
					if _, seen := versions[id]; !seen {
						versions[id] = it.Version
					}
				}
			}
		}
		if len(versions) > 0 {
			updated, err := h.store.RecordInclusions(ctx, versions, conflicts)
			moved = append(moved, updated...)
			if err != nil {
				return moved, err
			}
		}
		var list []store.Release
		for _, it := range board.items {
			if it.State != "unknown" {
				list = append(list, store.Release{Commit: it.Commit, State: it.State, Version: it.Version, Reason: it.Reason})
			}
		}
		updated, err := h.store.FollowReleases(ctx, list, now, conflicts...)
		moved = append(moved, updated...)
		if err != nil {
			return moved, err
		}
	}
	if len(boards) < len(boardFiles(h.cfg.HomeDir)) {
		return moved, nil // one cannot be read now, and nobody knows what it lists
	}
	var listed []string
	for _, board := range boards {
		for _, it := range board.items {
			if it.Commit != "" {
				listed = append(listed, it.Commit)
			}
		}
	}
	updated, err := h.store.LeaveQueue(ctx, listed)
	return append(moved, updated...), err
}

func checkBatch(ctx context.Context, h *Hub, board publishingBoard, origins map[batchRepo]string) error {
	live := latestLive(board)
	if !fullCommitID(live.Commit) {
		return nil
	}
	candidates, err := h.store.ReleaseCandidates(ctx, board.name, live.Commit)
	if err != nil || len(candidates) == 0 {
		return err
	}
	for _, p := range candidates {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !h.nodes.IsOnline(p.Node) || !fullCommitID(p.Commit) {
			continue
		}
		if origin, known := origins[batchRepo{p.Node, p.Repo}]; known && board.repository != "" && !strings.EqualFold(origin, board.repository) {
			continue
		}
		// The device checks both objects in this exact checkout, and when
		// the board names an origin it must match that repository too.
		q := protocol.ProjectProbe{Kind: "git", Repository: p.Repo, Commit: p.Commit, Branch: live.Commit, Name: board.repository}
		raw, err := h.nodes.callRPC(ctx, p.Node, protocol.MethodProjectProbe, q, 6*time.Second)
		var answer struct {
			Ready        *bool
			Detail       string
			Idle, Failed bool
			PatchChecked bool `json:"patch_checked"`
		}
		if err != nil || json.Unmarshal(raw, &answer) != nil || answer.Ready == nil || answer.Detail != "" || answer.Idle || answer.Failed || !*answer.Ready && !answer.PatchChecked {
			continue // missing object, incomplete history, or an older device
		}
		// A board can move while the request is away. Never apply its old
		// version to the new batch, even if their subjects are alike.
		now, ok := readBoard(h.cfg.HomeDir, board.name)
		current := latestLive(now)
		if !ok || !strings.EqualFold(now.repository, board.repository) || current.Commit != live.Commit {
			return nil
		}
		changed, err := h.store.RecordInRelease(ctx, p, board.name, live.Commit, current.Version, *answer.Ready)
		if err != nil {
			return err
		}
		if changed {
			h.bus.Publish("results.updated", map[string]any{})
			if *answer.Ready {
				h.bus.Publish("thread.updated", map[string]any{"thread_id": p.Thread})
			}
		}
	}
	return nil
}
