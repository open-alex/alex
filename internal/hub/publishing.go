package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

// Whatever tool releases the owner's changes can write in a file of the data directory
// how far each of them is, see docs/release.md. Alex shows that and never writes it.
const (
	publishingFile  = "publishing.json"
	publishingBytes = 1 << 20
	publishingItems = 50
	publishingLook  = 2 * time.Second
)

var publishingStates = []string{"queued", "checking", "live", "failed", "held"}

type publishingItem struct {
	Commit  string          `json:"commit,omitempty"`
	Title   string          `json:"title"`
	State   string          `json:"state"` // unknown for one that Alex has no word for
	Reason  string          `json:"reason,omitempty"`
	At      string          `json:"at,omitempty"`
	Version string          `json:"version,omitempty"`
	Thread  domain.ThreadID `json:"thread_id,omitempty"` // that waits for this commit
}

// readPublishing takes from the file what can be shown. It is somebody else's: one item
// that makes no sense must not hide the others, nor a long one fill the page.
func readPublishing(home string) []publishingItem {
	path := filepath.Join(home, publishingFile)
	if about, err := os.Stat(path); home == "" || err != nil || !about.Mode().IsRegular() || about.Size() > publishingBytes {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, publishingBytes))
	var board struct {
		Items []json.RawMessage `json:"items"`
	}
	if err != nil || json.Unmarshal(raw, &board) != nil {
		return nil
	}
	var out []publishingItem
	for _, one := range board.Items {
		var it publishingItem
		if json.Unmarshal(one, &it) != nil {
			continue
		}
		it.Thread = "" // nobody but Alex says which one waits
		if it.Commit = strings.ToLower(strings.TrimSpace(it.Commit)); !gitObject.MatchString(it.Commit) {
			it.Commit = ""
		}
		if it.Title = shorten(it.Title, 200); it.Title == "" {
			it.Title = shorten(it.Commit, 9)
		}
		if it.Title == "" {
			continue
		}
		if !slices.Contains(publishingStates, it.State) {
			it.State = "unknown"
		}
		if _, err := time.Parse(time.RFC3339, it.At); err != nil {
			it.At = ""
		}
		it.Reason, it.Version = shorten(it.Reason, 8000), shorten(it.Version, 60)
		if out = append(out, it); len(out) == publishingItems {
			break
		}
	}
	return out
}

// waitedCommits are the commits that conversations wait for right now, the latest wait
// first. They may be written short.
func waitedCommits(ctx context.Context, h *Hub) ([]waitRequest, error) {
	controls, err := h.store.Controls(ctx)
	if err != nil {
		return nil, err
	}
	type since struct {
		at time.Time
		q  waitRequest
	}
	var all []since
	for mid, c := range controls {
		if c.WaitID == "" {
			continue
		}
		tr, err := h.store.GetTrigger(ctx, c.WaitID)
		if err != nil || tr.Kind != "condition" || tr.MissionID != mid || !tr.Enabled || tr.PausedByRestore {
			continue
		}
		var q waitRequest
		if json.Unmarshal([]byte(tr.ScheduleExpr), &q) != nil || q.Kind != "git" || q.Commit == "" || q.Thread == "" {
			continue
		}
		q.Commit = strings.ToLower(q.Commit)
		all = append(all, since{c.Since, q})
	}
	slices.SortFunc(all, func(a, b since) int { return b.at.Compare(a.at) })
	out := make([]waitRequest, len(all))
	for i, one := range all {
		out[i] = one.q
	}
	return out, nil
}

func publishingRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/publishing", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !h.ownerBrowserRequest(r) || r.Header.Get(fromTheCommandLine) != "" {
			http.Error(w, say.T("请在本人网页查看发布"), http.StatusForbidden)
			return
		}
		items := readPublishing(h.cfg.HomeDir)
		if len(items) > 0 {
			waits, err := waitedCommits(r.Context(), h)
			if err != nil && !errors.Is(err, context.Canceled) {
				deviceLog.Printf("publishing: which conversations wait is not known: %v", err)
			}
			for i, it := range items {
				if n := slices.IndexFunc(waits, func(q waitRequest) bool { return it.Commit != "" && strings.HasPrefix(it.Commit, q.Commit) }); n >= 0 {
					items[i].Thread = waits[n].Thread
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": append([]publishingItem{}, items...)})
	})
}

// watchPublishing tells open pages when the file is another one than before.
func watchPublishing(ctx context.Context, h *Hub) {
	if h.cfg.HomeDir == "" {
		return
	}
	look := func() os.FileInfo {
		about, _ := os.Stat(filepath.Join(h.cfg.HomeDir, publishingFile))
		return about
	}
	was := look()
	followReleases(ctx, h) // it may have moved on while Alex was not running
	tick := time.NewTicker(publishingLook)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := look()
		same := was == nil && now == nil
		if was != nil && now != nil {
			same = os.SameFile(was, now) && was.Size() == now.Size() && was.ModTime().Equal(now.ModTime())
		}
		if was = now; !same {
			followReleases(ctx, h)
			h.bus.Publish("publishing.updated", map[string]any{})
		}
	}
}
