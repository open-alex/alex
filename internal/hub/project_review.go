package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	reviewCursor  = "unfiled-before"
	suggestionKey = "project-suggestion"
)

func requestSuggestions(h *Hub) {
	select {
	case h.projectReview <- struct{}{}:
	default:
	}
}

// New messages already go through considerProject. Coalesce their requests for
// suggestions, and walk one page of older work per tick, even across restarts.
func watchUnfiled(ctx context.Context, h *Hub) {
	tick := time.NewTicker(15 * time.Minute)
	defer tick.Stop()
	reviewUnfiled(ctx, h, true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			reviewUnfiled(ctx, h, true)
		case <-h.projectReview:
			reviewUnfiled(ctx, h, false)
		}
	}
}

func reviewUnfiled(ctx context.Context, h *Hub, periodic bool) {
	projects := toChooseFrom(ctx, h)
	if projects == nil {
		return
	}
	var before string
	if periodic {
		before, _ = h.store.GetSystemState(ctx, reviewCursor)
	}
	ids, next, err := unfiledPage(ctx, h, before)
	if err != nil {
		return
	}
	if periodic {
		for _, id := range ids {
			if ctx.Err() != nil {
				return
			}
			found := lookForProject(ctx, h, id)
			recordAutomatic(ctx, h, found.moved)
		}
		_ = h.store.SetSystemState(ctx, reviewCursor, next)
	}
	if len(ids) > 1 && currentSuggestion(ctx, h) == nil {
		suggestProject(ctx, h, ids, projects)
	}
}

// Keep the undo record even if later scans find nothing.
func recordAutomatic(ctx context.Context, h *Hub, moved []store.MovedIn) {
	if len(moved) == 0 {
		return
	}
	h.filings.mu.Lock()
	defer h.filings.mu.Unlock()
	_ = changeFiling(ctx, h, func(f *filing) {
		if !f.Running {
			if len(f.For) == 0 || len(f.Moved) >= mostFiledBack || h.now().Sub(f.Ended) > filingNews {
				*f = filing{}
			}
			f.Ended = h.now()
			for _, one := range moved {
				if !slices.Contains(f.For, one.To) {
					f.For = append(f.For, one.To)
				}
			}
		}
		f.add(moved)
	})
}

type projectSuggestion struct {
	Key     string            `json:"key"`
	Threads []domain.ThreadID `json:"threads"`
	Titles  []string          `json:"titles,omitempty"`
}

type projectSample struct {
	id     domain.ThreadID
	matter decide.Matter
	upto   string
}

// Only include material the local classifier ruled out for the current
// catalogue. An uncertain answer is not evidence that a new project is needed.
func projectSamples(ctx context.Context, h *Hub, ids []domain.ThreadID, projects []store.Project) []projectSample {
	among := projectSet(projects)
	var out []projectSample
	for _, id := range ids {
		th, err := h.store.GetThread(ctx, id)
		if err != nil {
			continue
		}
		m, upto, ok := projectMaterial(ctx, h, th)
		if ok && (len(projects) == 0 || h.store.FoundNoProject(ctx, id, upto, among)) {
			out = append(out, projectSample{id, m, upto})
		}
	}
	return out
}

func suggestionFor(a, b projectSample, among string) projectSuggestion {
	return projectSuggestion{
		Key:     domain.ComputeHash(among, string(a.id), a.upto, string(b.id), b.upto),
		Threads: []domain.ThreadID{a.id, b.id},
		Titles:  []string{cmp.Or(a.matter.Title, shorten(a.matter.First, 60)), cmp.Or(b.matter.Title, shorten(b.matter.First, 60))},
	}
}

func suggestProject(ctx context.Context, h *Hub, ids []domain.ThreadID, projects []store.Project) {
	all := projectSamples(ctx, h, ids, projects)
	among := projectSet(projects)
	for i, a := range all {
		if i+1 == len(all) || ctx.Err() != nil {
			return
		}
		var known []store.TitleInProject
		byID := map[domain.ThreadID]projectSample{}
		for _, b := range all[i+1:] {
			known = append(known, store.TitleInProject{Thread: b.id, Title: b.matter.Title + " " + b.matter.First})
			byID[b.id] = b
		}
		var others []decide.Matter
		var options []projectSample
		parts := []string{among, a.upto}
		for _, one := range mostLike(known, a.matter)[:min(8, len(known))] {
			b := byID[one.Thread]
			others, options = append(others, b.matter), append(options, b)
			parts = append(parts, b.upto)
		}
		key, signature := "project-compared:"+string(a.id), domain.ComputeHash(parts...)
		if last, _ := h.store.GetSystemState(ctx, key); last == signature {
			continue
		}
		v, ok := inPassing(ctx, h, decide.RelatedProject(a.matter, others), onThisDevice, addressPatience)
		if !ok {
			return
		}
		_ = h.store.SetSystemState(ctx, key, signature)
		if v.Sure < decide.SureOfProject {
			continue
		}
		for j, b := range options {
			if v.Choice == fmt.Sprintf("T%d", j+1) {
				s := suggestionFor(a, b, among)
				s.Titles = nil // re-read only for the owner, never persist message text here
				raw, _ := json.Marshal(s)
				if h.store.SetSystemState(ctx, suggestionKey, string(raw)) == nil {
					h.bus.Publish("project.filing", map[string]any{})
				}
				return
			}
		}
	}
}

// Recheck on display and again on confirmation, including manual exclusions,
// archived conversations, privacy and subsequent changes to the catalogue.
func currentSuggestion(ctx context.Context, h *Hub) *projectSuggestion {
	raw, err := h.store.GetSystemState(ctx, suggestionKey)
	var s projectSuggestion
	if err != nil || json.Unmarshal([]byte(raw), &s) != nil || len(s.Threads) != 2 {
		return nil
	}
	projects := toChooseFrom(ctx, h)
	if projects == nil {
		return nil
	}
	var list []domain.Thread
	for _, id := range s.Threads {
		th, err := h.store.GetThread(ctx, id)
		if err != nil {
			return nil
		}
		if away, err := h.store.Archived(ctx, id); err != nil || away {
			return nil
		}
		list = append(list, th)
	}
	ids, err := eligibleThreads(ctx, h, list)
	if err != nil || len(ids) != 2 {
		return nil
	}
	pair := projectSamples(ctx, h, ids, projects)
	if len(pair) != 2 {
		return nil
	}
	fresh := suggestionFor(pair[0], pair[1], projectSet(projects))
	if fresh.Key != s.Key {
		return nil
	}
	return &fresh
}

func answerSuggestion(ctx context.Context, h *Hub, key string, name *string) (string, error) {
	defer meetTurn(h, suggestionKey)()
	s := currentSuggestion(ctx, h)
	if s == nil || s.Key != key {
		return "", say.Errorf("建议已变化，请刷新后再试")
	}
	var id string
	if name != nil {
		var err error
		id, err = h.store.CreateProjectFor(ctx, strings.TrimSpace(*name), s.Threads)
		if err != nil {
			return "", err
		}
		h.bus.Publish("project.updated", map[string]string{"id": id})
		h.bus.Publish("thread.filed", map[string]any{})
		startFiling(ctx, h, id)
	}
	s.Titles = nil
	raw, _ := json.Marshal(s)
	_, _ = h.store.TakeSystemState(ctx, suggestionKey, string(raw))
	h.bus.Publish("project.filing", map[string]any{})
	return id, nil
}
