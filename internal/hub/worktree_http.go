package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// ToolRunSummary matches the Web ADE ToolRunSummaryBar REST contract.
type ToolRunSummary struct {
	Scope          domain.StepScope `json:"scope,omitzero"`
	SessionID      string           `json:"session_id,omitempty"`
	ProgressBefore string           `json:"progress_before,omitempty"`
	ID             string           `json:"id"`
	MessageID      string           `json:"message_id,omitempty"`
	Kind           string           `json:"kind,omitempty"`
	Tool           string           `json:"tool"`
	DisplayName    string           `json:"display_name,omitempty"`
	IsInternal     bool             `json:"is_internal,omitempty"`
	Target         string           `json:"target,omitempty"`
	Path           string           `json:"path,omitempty"`
	InputPreview   string           `json:"input_preview,omitempty"`
	OutputPreview  string           `json:"output_preview,omitempty"`
	Status         string           `json:"status"` // "running" | "ok" | "error" | "denied" | "pending"
	DurationMS     int64            `json:"duration_ms,omitempty"`
	Output         string           `json:"output,omitempty"`
	StartedAt      string           `json:"started_at,omitempty"`
	CompletedAt    string           `json:"completed_at,omitempty"`

	Pictures []domain.Picture `json:"pictures,omitempty"`
}

// ThreadExtras bundles optional fields appended to GET /api/v1/threads/{id}.
type ThreadExtras struct {
	ToolRuns []ToolRunSummary `json:"tool_runs"`
}

type worktreeDiffResp struct {
	CopyState    string                  `json:"copy_state,omitempty"`
	CopyCommit   string                  `json:"copy_commit,omitempty"`
	Branch       string                  `json:"branch"`
	SavedBranch  string                  `json:"saved_branch,omitempty"`
	BaseRef      string                  `json:"base_ref"`
	DirtyCount   int                     `json:"dirty_count"`
	AheadCount   int                     `json:"ahead_count"`
	Files        []node.WorktreeFileStat `json:"files"`
	Diff         string                  `json:"diff"`
	WorktreePath string                  `json:"worktree_path"`
	RepoRoot     string                  `json:"repo_root"`
	Isolated     bool                    `json:"isolated"`
	Clipped      bool                    `json:"clipped"`
	ReadOnly     bool                    `json:"read_only,omitempty"`
	CanUndo      bool                    `json:"can_undo"`
	UndoNote     string                  `json:"undo_note,omitempty"`
	Ignored      []string                `json:"ignored,omitempty"`
	IgnoredKey   string                  `json:"ignored_key,omitempty"`
	Losses       []string                `json:"losses,omitempty"`
	LossesKey    string                  `json:"losses_key,omitempty"`
	Whole        bool                    `json:"whole"`
	Shared       bool                    `json:"shared,omitempty"`
	Goes         int                     `json:"goes"`
	Both         []string                `json:"both,omitempty"`
	Merged       []string                `json:"merged,omitempty"`
	Clash        []string                `json:"clash,omitempty"`
	Why          map[string]string       `json:"why,omitempty"`
	Less         []string                `json:"less,omitempty"`
	Key          string                  `json:"key,omitempty"`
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
			repoRoot, ok := node.ProbeGitRoot(ctx, sess.CWD) // he may have chosen a directory in there
			if !ok || !filepath.IsAbs(sess.CWD) {
				return node.WorktreeRecord{}, os.ErrNotExist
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

// BuildThreadExtras returns persisted tool_runs (falling back to in-memory) for
// GET /api/v1/threads/{id}.
func (h *Hub) BuildThreadExtras(ctx context.Context, sess domain.Session) ThreadExtras {
	window, err := h.store.ThreadWindow(ctx, sess.ThreadID, 100, "")
	if err != nil {
		return ThreadExtras{}
	}
	return ThreadExtras{ToolRuns: h.windowTools(ctx, sess, window)}
}

func (h *Hub) windowTools(ctx context.Context, sess domain.Session, window store.ThreadWindow) []ToolRunSummary {
	if !window.AllowMemory || window.Newer || len(window.ToolRuns) > 0 {
		h.restorePublicProgress(ctx, window.ToolRuns)
		return toolRunsShown(window.ToolRuns)
	}
	// Legacy in-memory entries can lack a session id. Their bucket is
	// scoped to this session, and an attached entry still needs its reply.
	visible := make(map[string]bool)
	for _, m := range window.Messages {
		if m.ThreadID == sess.ThreadID && m.SessionID == sess.ID && m.SenderType == "assistant" && !m.Recalled {
			visible[string(m.ID)] = true
		}
	}
	runs := listToolRuns(sess.ID)
	out := runs[:0]
	for _, r := range runs {
		if (r.SessionID == "" || r.SessionID == string(sess.ID)) && (r.MessageID == "" || visible[r.MessageID]) {
			out = append(out, r)
		}
	}
	return out
}

func toolRunsShown(list []domain.ToolRun) []ToolRunSummary {
	runs := make([]ToolRunSummary, 0, len(list))
	for _, r := range list {
		r = bareStep(r)
		lbl := protocol.HumanizeTool(r.Tool)
		s := ToolRunSummary{
			Scope:          r.Scope,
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
			Pictures:       r.Pictures,
		}
		if !r.StartedAt.IsZero() {
			s.StartedAt = r.StartedAt.UTC().Format(time.RFC3339Nano)
		}
		if r.CompletedAt != nil && !r.CompletedAt.IsZero() {
			s.CompletedAt = r.CompletedAt.UTC().Format("2006-01-02T15:04:05.000Z07:00")
		}
		runs = append(runs, s)
	}
	return runs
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
	of := r.URL.Query().Get("of")
	if of != protocol.LastTurn {
		of = protocol.AllTurns
	}
	diff, err := changesOf(r.Context(), h, sess, of)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	files := diff.Files
	if files == nil {
		files = []node.WorktreeFileStat{}
	}
	writeJSON(w, http.StatusOK, worktreeDiffResp{
		CopyState:    diff.CopyState,
		CopyCommit:   diff.CopyCommit,
		Branch:       diff.Branch,
		SavedBranch:  diff.SavedBranch,
		BaseRef:      diff.BaseRef,
		DirtyCount:   len(files),
		AheadCount:   diff.AheadCommits,
		Files:        files,
		Diff:         diff.Diff,
		WorktreePath: diff.WorktreePath,
		RepoRoot:     diff.RepoRoot,
		Isolated:     diff.Isolated,
		Clipped:      diff.Clipped,
		ReadOnly:     diff.ReadOnly,
		CanUndo:      diff.CanUndo,
		UndoNote:     diff.UndoNote,
		Ignored:      diff.Ignored,
		IgnoredKey:   diff.IgnoredKey,
		Losses:       diff.Losses,
		LossesKey:    diff.LossesKey,
		Whole:        diff.Whole,
		Shared:       diff.Shared,
		Goes:         diff.Goes,
		Both:         diff.Both,
		Merged:       diff.Merged,
		Clash:        diff.Clash,
		Why:          diff.Why,
		Less:         diff.Less,
		Key:          diff.Key,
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
		Agreed string `json:"agreed"` // the key of the changes he saw
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	sess, err := h.store.GetSession(r.Context(), sessionID)
	if err != nil {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	if !h.AtRest(r.Context(), sess.ThreadID) {
		http.Error(w, say.T("这条对话还在做，先停下它再放回去"), http.StatusConflict)
		return
	}
	res, _, err := putBack(r.Context(), h, sess, protocol.TurnUndoRequest{SessionID: sess.ID, Keep: body.Keep, Agreed: body.Agreed}, backWord{})
	var refused *protocol.WireError
	if errors.As(err, &refused) && refused.Code == protocol.CodeInUse {
		word := backWord{Session: sess.ID, Keep: body.Keep, Agreed: body.Agreed, Waits: backWaits(r.Context(), h, sess)}
		if _, err = word.wait(context.WithoutCancel(r.Context()), h, sess); err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"waits": true, "message": say.T(waitsForOthers)})
			return
		}
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"merged":  len(res.Left) == 0,
		"message": isBack(r.Context(), h, sess.ThreadID, res),
		"cleaned": res.Cleaned,
		"files":   res.Files,
		"less":    res.Less,
		"left":    res.Left,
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
	if !h.AtRest(r.Context(), sess.ThreadID) {
		http.Error(w, say.T("这条对话还在做，先停下它再清理"), http.StatusConflict)
		return
	}
	if err := dropCopy(r.Context(), h, sess, protocol.TurnUndoRequest{SessionID: sess.ID, Force: body.Force, Agreed: body.Agreed}); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cleaned": true})
}

// HandleSessionUndo serves /api/v1/sessions/{id}/undo: GET says what it would
// come to, POST does it for the turn named there.
func (h *Hub) HandleSessionUndo(w http.ResponseWriter, r *http.Request, sessionID domain.SessionID) {
	var body struct {
		Turn string `json:"turn"`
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
	done, err := undoTurn(r.Context(), h, sess, body.Turn)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, done)
}
