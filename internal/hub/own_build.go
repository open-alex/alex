package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/version"
)

const (
	ownBuildKey = "own-build"
	noCommit    = "dev" // what a plain `go build` leaves, see version.go
)

// ownBuild is what Alex itself ran when it was last started, and when that took
// the place of another build. The program file cannot tell that.
type ownBuild struct {
	Version string    `json:"version"`
	Commit  string    `json:"commit"`
	Since   time.Time `json:"since,omitzero"`
}

// ownBuildOnRecord tells whether what is on record is the build that runs now.
func ownBuildOnRecord(ctx context.Context, h *Hub) (kept ownBuild, same bool) {
	raw, err := h.store.GetSystemState(ctx, ownBuildKey)
	same = err == nil && json.Unmarshal([]byte(raw), &kept) == nil && kept.Version == version.Current().Label() && kept.Commit == version.Commit
	return kept, same
}

// noteOwnBuild runs at every start. Builds without a commit all look the same, so
// nothing is said of when one of those came. They are still put on record, or a
// release that comes back after one would seem never to have been away.
func noteOwnBuild(ctx context.Context, h *Hub) {
	if _, same := ownBuildOnRecord(ctx, h); same {
		return
	}
	now := ownBuild{Version: version.Current().Label(), Commit: version.Commit}
	if now.Commit != noCommit {
		now.Since = h.startedAt.UTC()
	}
	raw, err := json.Marshal(now)
	if err == nil {
		err = h.store.SetSystemState(ctx, ownBuildKey, string(raw))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "alex: 没能记下这一版是什么时候换上的: %v\n", err)
	}
}

// ownBuildSince is zero if that is not known.
func ownBuildSince(ctx context.Context, h *Hub) time.Time {
	if kept, same := ownBuildOnRecord(ctx, h); same {
		return kept.Since
	}
	return time.Time{}
}

// aboutAlex describes the Alex that answers to the executor that asks.
func aboutAlex(ctx context.Context, h *Hub, now time.Time) map[string]any {
	about := map[string]any{
		"version": version.Current().Label(), "commit": version.Commit,
		"in_use_since": "没有记录", "started": agoToo(h.startedAt, now),
	}
	if version.Commit == noCommit {
		about["commit"], about["in_use_since"] = "没有提交号，不是正式构建", "没有提交号，看不出是什么时候换上的"
	} else if since := ownBuildSince(ctx, h); !since.IsZero() {
		about["in_use_since"] = agoToo(since, now)
	}
	return about
}

// sameBuild compares what a device runs with this Alex.
func sameBuild(n domain.Node) any {
	switch {
	case n.Version == "" && n.Commit == "":
		return "没有上报"
	case n.Commit == "" || n.Commit == noCommit || version.Commit == noCommit:
		return "没有提交号，看不出来"
	}
	return n.Version == version.Version && n.Commit == version.Commit
}
