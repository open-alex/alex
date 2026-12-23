package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// ToolRunSummary matches the Web ADE ToolRunSummaryBar REST contract.
type ToolRunSummary struct {
	SessionID      string `json:"session_id,omitempty"`
	ProgressBefore string `json:"progress_before,omitempty"`
	ID             string `json:"id"`
	MessageID      string `json:"message_id,omitempty"`
	Kind           string `json:"kind,omitempty"`
	Tool           string `json:"tool"`
	DisplayName    string `json:"display_name,omitempty"`
	IsInternal     bool   `json:"is_internal,omitempty"`
	Target         string `json:"target,omitempty"`
	Path           string `json:"path,omitempty"`
	InputPreview   string `json:"input_preview,omitempty"`
	OutputPreview  string `json:"output_preview,omitempty"`
	Status         string `json:"status"` // "running" | "ok" | "error" | "denied" | "pending"
	DurationMS     int64  `json:"duration_ms,omitempty"`
	Output         string `json:"output,omitempty"`
	StartedAt      string `json:"started_at,omitempty"`
	CompletedAt    string `json:"completed_at,omitempty"`
}

// WorktreeStatus matches the Web ADE WorktreeBar REST contract.
type WorktreeStatus struct {
	Branch       string `json:"branch"`
	BaseRef      string `json:"base_ref,omitempty"`
	NodeName     string `json:"node_name,omitempty"`
	DirtyCount   int    `json:"dirty_count"`
	AheadCount   int    `json:"ahead_count"`
	WorktreePath string `json:"worktree_path"`
	RepoRoot     string `json:"repo_root"`
}

// ThreadExtras bundles optional fields appended to GET /api/v1/threads/{id}.
type ThreadExtras struct {
	ToolRuns []ToolRunSummary `json:"tool_runs"`
	Worktree *WorktreeStatus  `json:"worktree"`
}

type worktreeDiffResp struct {
	Branch       string                  `json:"branch"`
	BaseRef      string                  `json:"base_ref"`
	DirtyCount   int                     `json:"dirty_count"`
	AheadCount   int                     `json:"ahead_count"`
	Files        []node.WorktreeFileStat `json:"files"`
	Diff         string                  `json:"diff"`
	WorktreePath string                  `json:"worktree_path"`
	RepoRoot     string                  `json:"repo_root"`
	Isolated     bool                    `json:"isolated"`
	Clipped      bool                    `json:"clipped"`
	CanUndo      bool                    `json:"can_undo"`
	UndoNote     string                  `json:"undo_note,omitempty"`
	Ignored      []string                `json:"ignored,omitempty"`
	IgnoredKey   string                  `json:"ignored_key,omitempty"`
	Losses       []string                `json:"losses,omitempty"`
	LossesKey    string                  `json:"losses_key,omitempty"`
}

var (
	toolRunsMu sync.RWMutex
	toolRunsBy = make(map[domain.SessionID][]ToolRunSummary)
)

const maxToolRunsPerSession = 100

// RecordToolRun appends a bounded tool execution record for a session.
func RecordToolRun(sessionID domain.SessionID, run ToolRunSummary) {
	if sessionID == "" {
		return
	}
	toolRunsMu.Lock()
	defer toolRunsMu.Unlock()
	list := append(toolRunsBy[sessionID], run)
	if len(list) > maxToolRunsPerSession {
		list = list[len(list)-maxToolRunsPerSession:]
	}
	toolRunsBy[sessionID] = list
}

func listToolRuns(sessionID domain.SessionID) []ToolRunSummary {
	toolRunsMu.RLock()
	defer toolRunsMu.RUnlock()
	src := toolRunsBy[sessionID]
	if len(src) == 0 {
		return []ToolRunSummary{}
	}
	out := make([]ToolRunSummary, len(src))
	copy(out, src)
	return out
}

// findWorktreeForSession locates a session's WorktreeRecord across local journal.db files
// or falls back to git root probing directly on sess.WorktreePath. The disk of
// another device is not this one, even where its paths look the same.
func (h *Hub) findWorktreeForSession(ctx context.Context, sess domain.Session) (node.WorktreeRecord, error) {
	if !h.isLocalNode(ctx, sess.NodeID) {
		return node.WorktreeRecord{}, os.ErrNotExist
	}
	journal := "" // any of them leads to all the turns on this machine
	if h.cfg.HomeDir != "" {
		nodesDir := filepath.Join(h.cfg.HomeDir, "nodes")
		if entries, err := os.ReadDir(nodesDir); err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				jp := filepath.Join(nodesDir, e.Name(), "journal.db")
				if _, sErr := os.Stat(jp); sErr != nil {
					continue
				}
				journal = jp
				recs, lErr := node.ListJournalWorktrees(ctx, jp, e.Name())
				if lErr != nil {
					continue
				}
				for _, r := range recs {
					if r.SessionID == string(sess.ID) || (sess.WorktreePath != "" && filepath.Clean(r.WorktreePath) == filepath.Clean(sess.WorktreePath)) {
						return r, nil
					}
				}
			}
		}
	}
	if sess.WorktreePath != "" {
		if _, err := os.Stat(sess.WorktreePath); err == nil {
			repoRoot := sess.CWD
			if repoRoot == "" {
				if root, ok := node.ProbeGitRoot(ctx, sess.WorktreePath); ok {
					repoRoot = root
				}
			}
			return node.WorktreeRecord{
				SessionID:    string(sess.ID),
				WorktreePath: sess.WorktreePath,
				RepoRoot:     repoRoot,
				JournalPath:  journal,
				Exists:       true,
			}, nil
		}
	}
	return node.WorktreeRecord{}, os.ErrNotExist
}

func (h *Hub) isLocalNode(ctx context.Context, nodeID domain.NodeID) bool {
	if nodeID == "" {
		return true
	}
	n, err := h.store.GetNode(ctx, nodeID)
	if err != nil {
		return false
	}
	return n.Labels["local"] == "true" || n.Name == "local"
}

// BuildThreadExtras returns persisted tool_runs (falling back to in-memory)
// and worktree status for GET /api/v1/threads/{id}.
func (h *Hub) BuildThreadExtras(ctx context.Context, sess domain.Session) ThreadExtras {
	var runs []ToolRunSummary
	if dbRuns, err := h.store.ListToolRunsByThread(ctx, sess.ThreadID, 200); err == nil && len(dbRuns) > 0 {
		h.restorePublicProgress(ctx, dbRuns)
		runs = make([]ToolRunSummary, 0, len(dbRuns))
		for _, r := range dbRuns {
			lbl := protocol.HumanizeTool(r.Tool)
			s := ToolRunSummary{
				SessionID:      string(r.SessionID),
				ProgressBefore: r.ProgressBefore,
				ID:             r.ID,
				MessageID:      string(r.MessageID),
				Kind:           r.Kind,
				Tool:           r.Tool,
				DisplayName:    lbl.DisplayName,
				IsInternal:     lbl.IsInternal,
				Target:         r.Target,
				Path:           r.Target,
				InputPreview:   r.InputPreview,
				OutputPreview:  r.OutputPreview,
				Output:         r.OutputPreview,
				Status:         r.Status,
				DurationMS:     r.DurationMS,
			}
			if !r.StartedAt.IsZero() {
				s.StartedAt = r.StartedAt.UTC().Format("2006-01-02T15:04:05.000Z07:00")
			}
			if r.CompletedAt != nil && !r.CompletedAt.IsZero() {
				s.CompletedAt = r.CompletedAt.UTC().Format("2006-01-02T15:04:05.000Z07:00")
			}
			runs = append(runs, s)
		}
	} else {
		runs = listToolRuns(sess.ID)
	}
	extras := ThreadExtras{ToolRuns: runs}
	if rec, err := h.findWorktreeForSession(ctx, sess); err == nil {
		if diff, dErr := node.DiffWorktree(ctx, rec); dErr == nil {
			nodeName := rec.Node
			if nodeName == "" {
				if n, nErr := h.store.GetNode(ctx, sess.NodeID); nErr == nil {
					nodeName = n.Name
				}
			}
			extras.Worktree = &WorktreeStatus{
				Branch:       diff.Branch,
				BaseRef:      diff.BaseRef,
				NodeName:     nodeName,
				DirtyCount:   len(diff.Files),
				AheadCount:   diff.AheadCommits,
				WorktreePath: diff.WorktreePath,
				RepoRoot:     diff.RepoRoot,
			}
		}
	}
	return extras
}

// HandleSessionWorktreeDiff serves GET /api/v1/sessions/{id}/worktree/diff.
func (h *Hub) HandleSessionWorktreeDiff(w http.ResponseWriter, r *http.Request, sessionID domain.SessionID) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sess, err := h.store.GetSession(r.Context(), sessionID)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	diff, err := changesOf(r.Context(), h, sess)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	files := diff.Files
	if files == nil {
		files = []node.WorktreeFileStat{}
	}
	writeJSON(w, http.StatusOK, worktreeDiffResp{
		Branch:       diff.Branch,
		BaseRef:      diff.BaseRef,
		DirtyCount:   len(files),
		AheadCount:   diff.AheadCommits,
		Files:        files,
		Diff:         diff.Diff,
		WorktreePath: diff.WorktreePath,
		RepoRoot:     diff.RepoRoot,
		Isolated:     diff.Isolated,
		Clipped:      diff.Clipped,
		CanUndo:      diff.CanUndo,
		UndoNote:     diff.UndoNote,
		Ignored:      diff.Ignored,
		IgnoredKey:   diff.IgnoredKey,
		Losses:       diff.Losses,
		LossesKey:    diff.LossesKey,
	})
}

// HandleSessionWorktreeMerge serves POST /api/v1/sessions/{id}/worktree/merge.
func (h *Hub) HandleSessionWorktreeMerge(w http.ResponseWriter, r *http.Request, sessionID domain.SessionID) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Keep   bool   `json:"keep"`
		Agreed string `json:"agreed"` // the ignored_key of the changes he saw
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	sess, err := h.store.GetSession(r.Context(), sessionID)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	rec, err := h.findWorktreeForSession(r.Context(), sess)
	if err != nil {
		http.Error(w, "worktree not found for session", http.StatusNotFound)
		return
	}
	if !h.AtRest(r.Context(), sess.ThreadID) {
		http.Error(w, say.T("这条对话还在做，先停下它再合并"), http.StatusConflict)
		return
	}
	diffBefore, _ := node.DiffWorktree(r.Context(), rec)
	res, err := node.MergeWorktree(r.Context(), rec, body.Keep, body.Agreed)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	message, nothing := "", !res.MergedCommit && !res.AppliedPatch && len(res.CopiedFiles) == 0
	switch {
	case nothing && res.Problem != "":
		message = say.T("没有需要合并的改动。目录留着，因为%s", res.Problem)
	case res.Problem != "":
		message = say.T("改动已经合进去了。目录留着，因为%s", res.Problem)
	case nothing:
		message = say.T("没有需要合并的改动")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"merged":        true,
		"message":       message,
		"branch":        diffBefore.Branch,
		"merged_commit": res.MergedCommit,
		"cleaned":       res.Cleaned,
	})
}

// HandleSessionWorktreeClean serves POST /api/v1/sessions/{id}/worktree/clean.
func (h *Hub) HandleSessionWorktreeClean(w http.ResponseWriter, r *http.Request, sessionID domain.SessionID) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Force  bool   `json:"force"`
		Agreed string `json:"agreed"` // by force the losses_key, otherwise the ignored_key
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	sess, err := h.store.GetSession(r.Context(), sessionID)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	rec, err := h.findWorktreeForSession(r.Context(), sess)
	if err != nil {
		http.Error(w, "worktree not found for session", http.StatusNotFound)
		return
	}
	if !h.AtRest(r.Context(), sess.ThreadID) {
		http.Error(w, say.T("这条对话还在做，先停下它再清理"), http.StatusConflict)
		return
	}
	diffBefore, _ := node.DiffWorktree(r.Context(), rec)
	if err := node.CleanWorktree(r.Context(), rec, body.Force, body.Agreed); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"cleaned": true,
		"branch":  diffBefore.Branch,
	})
}

// HandleSessionUndo serves /api/v1/sessions/{id}/undo: GET says what it would
// come to, POST does it for the turn named there, or leaves one that got stuck
// where it is.
func (h *Hub) HandleSessionUndo(w http.ResponseWriter, r *http.Request, sessionID domain.SessionID) {
	var body struct {
		Turn  string `json:"turn"`
		Leave bool   `json:"leave"`
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Turn == "" {
			http.Error(w, say.T("请先看过要改回哪些文件，再确认撤销"), http.StatusBadRequest)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sess, err := h.store.GetSession(r.Context(), sessionID)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	done, err := undoTurn(r.Context(), h, sess, body.Turn, body.Leave)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, done)
}
