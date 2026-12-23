package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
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
	UndoRefs []string         `json:"undo_refs"`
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

// BuildThreadExtras returns persisted tool_runs (falling back to in-memory),
// worktree status, and undo_refs for GET /api/v1/threads/{id}.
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
	extras := ThreadExtras{
		ToolRuns: runs,
		UndoRefs: []string{},
	}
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
	targetDir := sess.WorktreePath
	if targetDir == "" {
		targetDir = sess.CWD
	}
	if targetDir != "" {
		if h.isLocalNode(ctx, sess.NodeID) {
			if _, err := os.Stat(targetDir); err == nil {
				if refs, rErr := node.ListTurnRefs(ctx, targetDir, string(sess.ID)); rErr == nil && len(refs) > 0 {
					extras.UndoRefs = refs
				}
			}
		} else if h.nodes != nil && h.nodes.IsOnline(sess.NodeID) {
			if refs, rErr := h.nodes.ListTurnRefs(ctx, sess.NodeID, protocol.NodeGitListRefsParams{
				SessionID: sess.ID,
				Dir:       targetDir,
			}); rErr == nil && len(refs) > 0 {
				extras.UndoRefs = refs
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
	})
}

// HandleSessionWorktreeMerge serves POST /api/v1/sessions/{id}/worktree/merge.
func (h *Hub) HandleSessionWorktreeMerge(w http.ResponseWriter, r *http.Request, sessionID domain.SessionID) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Keep bool `json:"keep"`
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
	diffBefore, _ := node.DiffWorktree(r.Context(), rec)
	res, err := node.MergeWorktree(r.Context(), rec, body.Keep)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{
			"merged":  false,
			"branch":  diffBefore.Branch,
			"message": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"merged":        true,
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
		Force bool `json:"force"`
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
	diffBefore, _ := node.DiffWorktree(r.Context(), rec)
	if err := node.CleanWorktree(r.Context(), rec, body.Force); err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "uncommitted changes") {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{
			"cleaned": false,
			"branch":  diffBefore.Branch,
			"message": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"cleaned": true,
		"branch":  diffBefore.Branch,
	})
}

// HandleSessionUndo serves POST /api/v1/sessions/{id}/undo.
func (h *Hub) HandleSessionUndo(w http.ResponseWriter, r *http.Request, sessionID domain.SessionID) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Ref   string `json:"ref"`
		Force bool   `json:"force"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	sess, err := h.store.GetSession(r.Context(), sessionID)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	targetDir := sess.WorktreePath
	if targetDir == "" {
		targetDir = sess.CWD
	}
	if targetDir == "" {
		http.Error(w, "session has no workdir bound", http.StatusBadRequest)
		return
	}
	if h.isLocalNode(r.Context(), sess.NodeID) {
		if _, statErr := os.Stat(targetDir); statErr == nil {
			res, uErr := node.UndoTurn(r.Context(), targetDir, string(sess.ID), body.Ref, body.Force)
			if uErr != nil {
				status := http.StatusBadRequest
				if errors.Is(uErr, node.ErrUndoDirtyWorktree) {
					status = http.StatusConflict
				}
				writeJSON(w, status, map[string]any{
					"error":        uErr.Error(),
					"diff_summary": res.Summary,
					"restored_ref": res.RestoredRef,
				})
				return
			}
			lookAfterUndo(r.Context(), h, sess.NodeID, targetDir)
			writeJSON(w, http.StatusOK, map[string]any{
				"restored_ref": res.RestoredRef,
				"turn_index":   res.TurnIndex,
			})
			return
		}
	}
	if h.nodes == nil || !h.nodes.IsOnline(sess.NodeID) {
		http.Error(w, "target node offline", http.StatusBadGateway)
		return
	}
	rpcRes, err := h.nodes.UndoTurn(r.Context(), sess.NodeID, protocol.NodeGitUndoParams{
		SessionID: sess.ID,
		Dir:       targetDir,
		Ref:       body.Ref,
		Force:     body.Force,
	})
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "uncommitted external modifications") {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	lookAfterUndo(r.Context(), h, sess.NodeID, targetDir)
	writeJSON(w, http.StatusOK, map[string]any{
		"restored_ref": rpcRes.RestoredRef,
		"turn_index":   rpcRes.TurnIndex,
	})
}
