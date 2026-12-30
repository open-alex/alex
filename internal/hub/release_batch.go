package hub

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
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
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-h.releaseChecks:
		}
		boards := readBoards(h.cfg.HomeDir)
		if len(boards) == 0 {
			continue
		}
		origins := batchOrigins(ctx, h)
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
func batchOrigins(ctx context.Context, h *Hub) map[batchRepo]string {
	out := map[batchRepo]string{}
	projects, _ := h.store.ListProjects(ctx)
	for _, project := range projects {
		for _, f := range project.Folders {
			if f.Remote != "" {
				out[batchRepo{f.NodeID, f.Path}] = f.Remote
			}
		}
	}
	inventory, _ := h.repoState(ctx)
	for _, device := range inventory.Nodes {
		for _, repo := range device.Data.Copies {
			if repo.Remote != "" {
				out[batchRepo{device.Node, repo.Main}] = repo.Remote
			}
		}
	}
	return out
}

func checkBatch(ctx context.Context, h *Hub, board publishingBoard, origins map[batchRepo]string) error {
	live := latestLive(board)
	if live.Commit == "" {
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
		if !h.nodes.IsOnline(p.Node) || !gitObject.MatchString(p.Commit) {
			continue
		}
		if origin := origins[batchRepo{p.Node, p.Repo}]; origin != "" && board.repository != "" && !strings.EqualFold(origin, board.repository) {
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
