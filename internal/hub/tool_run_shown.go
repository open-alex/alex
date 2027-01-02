package hub

import (
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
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
	Turn           string           `json:"turn,omitempty"` // the sentence it was done for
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

	More    bool        `json:"more,omitempty"`    // it has a text that was left out, see briefSteps
	Changed *lineCounts `json:"changed,omitempty"` // read from that text
}

// lineCounts is how many lines an edit put in and took out.
type lineCounts struct {
	Added   int `json:"added"`
	Removed int `json:"removed"`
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
			Turn:           string(r.InputID),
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

// briefSteps is what a page needs that asks with steps=brief: it reads the text of a
// step that ended well from stepShown when the step is opened. Those from began on
// are complete, see turnBegan. Path and Output only repeat Target and OutputPreview,
// for pages that were opened before there was a brief form.
func briefSteps(runs []ToolRunSummary, began time.Time) []ToolRunSummary {
	for i := range runs {
		r := &runs[i]
		r.Path, r.Output = "", ""
		if r.shownUnopened() || r.startedFrom(began) {
			continue
		}
		left := r.OutputPreview
		r.OutputPreview = ""
		if r.Kind != "command" {
			r.Changed = linesChanged(left)
			left += r.InputPreview
			r.InputPreview = ""
		} else if r.InputPreview == r.Target {
			r.InputPreview = "" // a longer command is cut off in Target
		}
		r.More = strings.TrimSpace(left) != ""
	}
	return runs
}

// shownUnopened is for what a page says before anybody opens it: what went wrong
// and why, thoughts, and what helpers were told and reported.
func (r ToolRunSummary) shownUnopened() bool {
	return r.Status != "ok" || r.Kind == "thinking" || r.Kind == "agent" || r.Scope.Agent == r.ID
}

func (r ToolRunSummary) startedFrom(t time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, r.StartedAt)
	return err != nil || !at.Before(t)
}

// turnBegan is when the turn was asked for that is at work. Without one it is now.
func turnBegan(th domain.Thread, w store.ThreadWindow) (began time.Time) {
	if !atWork(th) || w.Newer {
		return time.Now()
	}
	for _, m := range w.Messages {
		if m.ID == w.CurrentInput {
			began = m.CreatedAt
		}
	}
	return began
}

// The page reads the same from the steps that come complete, see parseDiffStats.
// Its \s has these spaces.
var (
	linesAdded   = regexp.MustCompile(`(?:^|[\s\v\p{Z}\x{feff}])\+(\d+)(?:$|[\s\v\p{Z}\x{feff},;])`)
	linesRemoved = regexp.MustCompile(`(?:^|[\s\v\p{Z}\x{feff}])-(\d+)(?:$|[\s\v\p{Z}\x{feff},;])`)
)

func linesChanged(text string) *lineCounts {
	added, removed := linesAdded.FindStringSubmatch(text), linesRemoved.FindStringSubmatch(text)
	if added == nil && removed == nil {
		return nil
	}
	n := func(found []string) (n int) {
		if found != nil {
			n, _ = strconv.Atoi(found[1])
		}
		return n
	}
	return &lineCounts{Added: n(added), Removed: n(removed)}
}

// stepShown serves GET /api/v1/steps/{step}, all of one step. Whoever may read a
// conversation may read its steps, but not those of an answer it no longer shows.
func stepShown(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		run, err := h.store.ShownToolRun(r.Context(), r.PathValue("step"))
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, say.T("没有找到，请刷新后再试"), http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, toolRunsShown([]domain.ToolRun{run})[0])
	}
}
