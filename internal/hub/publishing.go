package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Whatever tool releases the changes of a project can write in a file of its own in this
// directory how far each of them is, see docs/release.md. Alex shows that and never writes it.
const (
	publishingDir    = "publishing"
	publishingBytes  = 1 << 20
	publishingBoards = 50
	publishingItems  = 50 // of each
	publishingLook   = 2 * time.Second
)

const (
	releaseLive   = "live"
	releaseFailed = "failed"
	releaseHeld   = "held"
)

var publishingStates = []string{"queued", "checking", releaseLive, releaseFailed, releaseHeld}

type publishingItem struct {
	includes   []string        // original commits confirmed by the publisher, not additional queue entries
	Group      string          `json:"group,omitempty"`
	Commit     string          `json:"commit,omitempty"`
	Title      string          `json:"title"`
	State      string          `json:"state"` // unknown for one that Alex has no word for
	Reason     string          `json:"reason,omitempty"`
	At         string          `json:"at,omitempty"`
	Version    string          `json:"version,omitempty"`
	Thread     domain.ThreadID `json:"thread_id,omitempty"` // that waits for this commit, or did lately
	Board      string          `json:"board"`               // each has a line of its own
	Project    string          `json:"project"`             // whose release it is, in words
	ProjectIDs []string        `json:"project_ids,omitempty"`
}

// publishingBoard is what one tool wrote. The name is that of its file.
type publishingBoard struct {
	name       string
	repository string
	items      []publishingItem
	written    time.Time
}

// releaseQuiet is how long a release tool may say nothing before what it holds counts as
// stuck. A round of checks can take an hour and writes only when it begins and ends.
const releaseQuiet = 3 * time.Hour

// boardFiles are the files that can be a board, by name.
func boardFiles(home string) (names []string) {
	if home == "" {
		return nil
	}
	entries, _ := os.ReadDir(filepath.Join(home, publishingDir))
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".json"); ok && e.Type().IsRegular() && !strings.HasPrefix(name, ".") && name != "" {
			if names = append(names, name); len(names) == publishingBoards {
				break
			}
		}
	}
	return names
}

func readBoards(home string) (boards []publishingBoard) {
	for _, name := range boardFiles(home) {
		if b, ok := readBoard(home, name); ok {
			boards = append(boards, b)
		}
	}
	return boards
}

// readBoard takes from a file what can be shown. It is somebody else's: one item
// that makes no sense must not hide the others, nor a long one fill the page.
func readBoard(home, name string) (b publishingBoard, ok bool) {
	if home == "" || name == "" || filepath.Base(name) != name {
		return b, false
	}
	return readPublishingFile(filepath.Join(home, publishingDir, name+".json"), name, publishingItems)
}

// A history file can vouch for an original commit, never supply a board,
// a queue entry, a wait target or the current deployment.
func releaseHistory(home string, board publishingBoard) []publishingItem {
	dir := filepath.Join(home, publishingDir, "history")
	if board.repository == "" {
		return nil
	}
	if stat, err := os.Lstat(dir); err != nil || !stat.IsDir() {
		return nil
	}
	history, ok := readPublishingFile(filepath.Join(dir, board.name+".json"), board.name, 0)
	if !ok || !strings.EqualFold(board.repository, history.repository) {
		return nil
	}
	return slices.DeleteFunc(history.items, func(it publishingItem) bool {
		return len(it.includes) == 0 || it.Version == ""
	})
}

func fullCommitID(id string) bool {
	return (len(id) == 40 || len(id) == 64) && gitObject.MatchString(id)
}

func readPublishingFile(path, name string, limit int) (b publishingBoard, ok bool) {
	about, err := os.Lstat(path)
	if err != nil || !about.Mode().IsRegular() || about.Size() > publishingBytes {
		return b, false
	}
	b.written = about.ModTime()
	file, err := os.Open(path)
	if err != nil {
		return b, false
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, publishingBytes))
	var board struct {
		Repository string            `json:"repository"`
		Items      []json.RawMessage `json:"items"`
	}
	if err != nil || json.Unmarshal(raw, &board) != nil {
		return b, false
	}
	b.name, b.repository = name, strings.TrimSuffix(strings.Trim(strings.TrimSpace(board.Repository), "/"), ".git")
	for _, one := range board.Items {
		var record struct {
			publishingItem
			Includes json.RawMessage `json:"includes"`
		}
		if json.Unmarshal(one, &record) != nil {
			continue
		}
		it := record.publishingItem
		it.Thread, it.ProjectIDs = "", nil // nobody but Alex says which one waits, or whose it is
		it.Board, it.Project = name, shorten(name, 60)
		if it.Commit = strings.ToLower(strings.TrimSpace(it.Commit)); !gitObject.MatchString(it.Commit) {
			it.Commit = ""
		}
		if it.State == releaseLive && fullCommitID(it.Commit) {
			var originals []string
			if json.Unmarshal(record.Includes, &originals) == nil {
				for _, id := range originals {
					id = strings.ToLower(strings.TrimSpace(id))
					if fullCommitID(id) {
						it.includes = append(it.includes, id)
					}
				}
			}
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
		it.Group = strings.TrimSpace(it.Group)
		it.Reason, it.Version = shorten(it.Reason, 8000), shorten(it.Version, 60)
		if b.items = append(b.items, it); len(b.items) == limit {
			break
		}
	}
	return b, true
}

// Only an abbreviated request permits a prefix match. A SHA-1 is not
// an abbreviation of a SHA-256.
func releaseMatches(id, request string) bool {
	return request != "" && (id == request || !fullCommitID(request) && strings.HasPrefix(id, request))
}

// find is the latest that the board has of a commit, which may be written short.
func (b publishingBoard) find(commit string) (publishingItem, bool) {
	commit = strings.ToLower(commit)
	i := slices.IndexFunc(b.items, func(it publishingItem) bool {
		return releaseMatches(it.Commit, commit)
	})
	if i < 0 {
		return publishingItem{}, false
	}
	// A short name may match several revisions. Multiple reports for
	// one revision are fine, but a different revision cannot end its wait.
	if !fullCommitID(commit) && slices.ContainsFunc(b.items[i+1:], func(it publishingItem) bool {
		return it.Commit != b.items[i].Commit && releaseMatches(it.Commit, commit)
	}) {
		return publishingItem{}, false
	}
	return b.items[i], true
}

func findRelease(boards []publishingBoard, commit string) (publishingItem, bool) {
	for _, b := range boards {
		if it, ok := b.find(commit); ok {
			return it, true
		}
	}
	return publishingItem{}, false
}

// nameProjects says whose release each board is: that of the projects with its repository.
// If there is none, or more than one, the name of the file says it.
func nameProjects(boards []publishingBoard, projects []store.Project) {
	for _, b := range boards {
		var ids []string
		name := ""
		for _, p := range projects {
			if b.repository != "" && slices.ContainsFunc(p.Repositories, func(r store.RepositoryLink) bool { return strings.EqualFold(r.Remote, b.repository) }) {
				ids, name = append(ids, p.ID), p.Name
			}
		}
		for i := range b.items {
			b.items[i].ProjectIDs = ids
			if len(ids) == 1 {
				b.items[i].Project = name
			}
		}
	}
}

// A wait for a release is over once the tool is done with the commit, whichever way that
// went: what did not go live has to be seen to as well.
func checkRelease(ctx context.Context, h *Hub, c store.MissionControl, q waitRequest) conditionStatus {
	board, ok := readBoard(h.cfg.HomeDir, q.Board)
	if !ok {
		return conditionStatus{note: say.T("暂时读不到这个项目的发布记录")}
	}
	it, ok := board.find(q.Commit)
	if !ok {
		return conditionStatus{ask: true, note: say.T("发布记录里已经没有这个提交，等不到结果了")}
	}
	var note string
	switch it.State {
	case releaseLive:
		note = say.T("「%s」已上线", it.Title)
		if it.Version != "" {
			note += say.T("，版本 %s", it.Version)
		}
	case releaseFailed:
		note = say.T("「%s」没过检查，没有上线", it.Title)
	case releaseHeld:
		note = say.T("「%s」被扣住，没有上线", it.Title)
	default: // it has its turn to come, and nothing about that is his to decide
		return conditionStatus{goesOn: h.now().Sub(board.written) < releaseQuiet}
	}
	if it.Reason != "" {
		note += say.T("。原因：%s", it.Reason)
	}
	if c.WaitID != "" { // the board does not keep it for ever
		if err := h.store.SetSystemState(ctx, waitReleaseKey(c.WaitID), it.State); err != nil {
			return conditionStatus{note: store.RedactAndBoundPreview(err.Error(), 300)}
		}
	}
	return conditionStatus{ready: true, note: note}
}

// releaseOver tells that the tool is done with a commit, whichever way that went.
func releaseOver(state string) bool {
	return state == releaseLive || state == releaseFailed || state == releaseHeld
}

func waitReleaseKey(id domain.TriggerID) string { return "wait_release:" + string(id) }

// releaseOf is how far the release of the commit is that a wait is for, or was. It is empty
// if no tool has said anything of it. came is what is kept under waitReleaseKey.
func releaseOf(came string, q waitRequest, boards []publishingBoard) string {
	switch q.Kind {
	case waitRelease:
		if came != "" {
			return came
		}
		// The page may see a receipt before the next poll. Only the
		// publisher bound to this wait can vouch for its commit.
		for _, b := range boards {
			if b.name == q.Board {
				if it, ok := b.find(q.Commit); ok && it.State == releaseLive {
					return releaseLive
				}
				break
			}
		}
		return "queued"
	case "git":
		it, _ := findRelease(boards, q.Commit)
		return it.State
	}
	return ""
}

// waitedCommits are the commits that conversations wait for right now, the latest wait
// first, and then the releases that conversations went on after lately, as whoever sees
// one that failed looks for where that is dealt with. They may be written short.
func waitedCommits(ctx context.Context, h *Hub) (all []waitRequest, err error) {
	controls, err := h.store.Controls(ctx)
	open, e := h.store.OpenWaits(ctx, nil)
	lately, e2 := h.store.WaitPage(ctx, "", "", "", waitPage)
	if err = cmp.Or(err, e, e2); err != nil {
		return nil, err
	}
	for i, tr := range append(open, lately...) {
		var q waitRequest
		if json.Unmarshal([]byte(tr.ScheduleExpr), &q) != nil || q.Kind != "git" && q.Kind != waitRelease || q.Commit == "" || q.Thread == "" {
			continue
		}
		waits := tr.Enabled && !tr.PausedByRestore && controls[tr.MissionID].WaitID == tr.ID
		if i < len(open) && waits || i >= len(open) && q.Kind == waitRelease && tr.RunCount > 0 {
			q.Commit = strings.ToLower(q.Commit)
			all = append(all, q)
		}
	}
	return all, nil
}

func publishingRoutes(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/publishing", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !h.ownerBrowserRequest(r) || r.Header.Get(fromTheCommandLine) != "" {
			http.Error(w, say.T("请在本人网页查看发布"), http.StatusForbidden)
			return
		}
		items := []publishingItem{}
		if boards := readBoards(h.cfg.HomeDir); len(boards) > 0 {
			projects, err := h.store.ListProjects(r.Context())
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			nameProjects(boards, projects)
			for _, b := range boards {
				items = append(items, b.items...)
			}
			waits, err := waitedCommits(r.Context(), h)
			if err != nil && !errors.Is(err, context.Canceled) {
				deviceLog.Printf("publishing: which conversations wait is not known: %v", err)
			}
			for i, it := range items {
				if n := slices.IndexFunc(waits, func(q waitRequest) bool {
					return releaseMatches(it.Commit, q.Commit) && (q.Board == "" || q.Board == it.Board)
				}); n >= 0 {
					items[i].Thread = waits[n].Thread
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
	})
}

// endReleaseWaits has the waits looked at now whose release has come out one way or another.
// One whose commit is not on the board is left to the check of each minute: that asks the
// owner about it, and a board may be without it for a moment.
func endReleaseWaits(ctx context.Context, h *Hub) (any bool, err error) {
	open, err := h.store.OpenWaits(ctx, nil)
	if err != nil {
		return false, err
	}
	var over []domain.TriggerID
	for _, tr := range open {
		var q waitRequest
		if json.Unmarshal([]byte(tr.ScheduleExpr), &q) != nil || q.Kind != waitRelease {
			continue
		}
		board, _ := readBoard(h.cfg.HomeDir, q.Board)
		if it, _ := board.find(q.Commit); releaseOver(it.State) {
			over = append(over, tr.ID)
		}
	}
	if len(over) == 0 {
		return false, nil
	}
	return h.store.LookAtWaits(ctx, over, h.now())
}

// watchPublishing tells open pages when one of the files is another one than before, and has
// what waits for a release go on. check asks for that, as only one worker may do it. Alex
// starts anew with many a release, so it is asked for once after a start as well.
func watchPublishing(ctx context.Context, h *Hub, check chan<- struct{}) {
	if h.cfg.HomeDir == "" {
		return
	}
	look := func() map[string]os.FileInfo {
		seen := map[string]os.FileInfo{}
		dir := filepath.Join(h.cfg.HomeDir, publishingDir)
		history, _ := os.Lstat(filepath.Join(dir, "history"))
		for _, name := range boardFiles(h.cfg.HomeDir) {
			path := filepath.Join(dir, name+".json")
			if about, err := os.Lstat(path); err == nil {
				seen[path] = about
			}
			if history != nil && history.IsDir() {
				path = filepath.Join(dir, "history", name+".json")
				if about, err := os.Lstat(path); err == nil {
					seen[path] = about
				}
			}
		}
		return seen
	}
	go watchBatches(ctx, h)
	was := look()
	followReleases(ctx, h) // it may have moved on while Alex was not running
	moved := true
	tick := time.NewTicker(publishingLook)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := look()
		same := maps.EqualFunc(was, now, func(a, b os.FileInfo) bool {
			return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
		})
		if was = now; !same {
			followReleases(ctx, h)
			h.bus.Publish("publishing.updated", map[string]any{})
			moved = true
		}
		if !moved {
			continue
		}
		over, err := endReleaseWaits(ctx, h)
		if moved = err != nil; over {
			select {
			case check <- struct{}{}:
			default: // one look at all of them is already to come
			}
		}
	}
}
