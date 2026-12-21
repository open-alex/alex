package hub

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/collab"
	"github.com/open-alex/alex/internal/domain"
)

// Keep just the fingerprint of each generated line in the owner's file.
// Ownership of an edited line passes to the owner, including a deletion.
func (p *personalSettings) fieldFor(key string) (*string, int) {
	if key == "chat-name" {
		return &p.Name, 64
	}
	if strings.HasPrefix(key, "chat-style-") {
		return &p.Style, 1000
	}
	t, _ := collab.Lookup(key)
	switch t.Kind {
	case "协作":
		return &p.Style, 1000
	case "关注":
		return &p.Focus, 1000
	case "工具":
		return &p.Tools, 1000
	default:
		return &p.Preferences, 2000
	}
}
func lineID(line string) string { return domain.ComputeHash(strings.TrimSpace(line))[:24] }
func findLine(lines []string, hash string) int {
	return slices.IndexFunc(lines, func(line string) bool { return lineID(line) == hash })
}
func (p *personalSettings) retainManualEdits(previous personalSettings) {
	p.Generated = previous.Generated
	p.Excluded = previous.Excluded
	for key, fingerprint := range p.Generated {
		text, _ := p.fieldFor(key)
		if findLine(strings.Split(*text, "\n"), fingerprint) < 0 {
			delete(p.Generated, key)
			if !slices.Contains(p.Excluded, key) {
				p.Excluded = append(p.Excluded, key)
			}
		}
	}
	slices.Sort(p.Excluded)
}

func (s nativeJob) included(f collab.Finding, now time.Time) (string, bool) {
	if f.Last < now.Add(-time.Duration(s.Days)*24*time.Hour).Unix() {
		return "", false
	}
	switch s.Decisions[f.Key] {
	case "reject", "forget":
		return "", false
	case "pin":
		if v := s.Corrections[f.Key]; v != "" {
			return v, true
		}
		return f.Label, !f.Conflict && f.Support > 0
	}
	if f.Conflict || f.Support == 0 || f.Grade != "长期偏好" && f.Grade != "近期关注" {
		return "", false
	}
	if len(s.Summaries) > 0 {
		return f.Label, s.isSummary(f.Key)
	}
	if len(s.Reviewers) > 0 && !s.Reviewed {
		return "", false
	}
	if len(s.Receipts) > 0 && !s.agree(f.Key) {
		return "", false
	}
	return f.Label, true
}
func (p *personalSettings) mergeFindings(job nativeJob, chat sessionDraft, now time.Time) bool {
	if job.Status == "running" || job.Status == "interrupted" || job.Status == "partial" && len(job.Reviewers) > 0 && !job.Reviewed {
		return false
	}
	desired := map[string]string{}
	var focus []collab.Finding
	for _, f := range job.Findings {
		if f.Kind == "关注" && job.Decisions[f.Key] != "pin" {
			if _, ok := job.included(f, now); ok {
				focus = append(focus, f)
			}
			continue
		}
		if value, ok := job.included(f, now); ok {
			desired[f.Key] = value
		}
	}
	slices.SortStableFunc(focus, func(a, b collab.Finding) int {
		if a.Sessions != b.Sessions {
			return b.Sessions - a.Sessions
		}
		return int(b.Last - a.Last)
	})
	for _, f := range focus[:min(4, len(focus))] {
		desired[f.Key] = f.Label
	}
	keys := make([]string, 0, len(collab.Topics)+len(chat.Facts))
	for _, t := range collab.Topics {
		keys = append(keys, t.Key)
	}
	// Only explicit first-person statements from authenticated owner turns.
	// Older unverified web messages never enter this path.
	names := 0
	for _, f := range chat.Facts {
		if f.Field == "name" {
			names++
		}
	}
	for _, f := range chat.Facts {
		key := "chat-" + f.Field + "-" + lineID(f.Text)
		if f.Field == "name" {
			if names != 1 {
				continue
			}
			key = "chat-name"
		}
		desired[key] = f.Text
		keys = append(keys, key)
	}
	changed := false
	for key, hash := range p.Generated {
		value, _ := p.fieldFor(key)
		lines := strings.Split(*value, "\n")
		i := findLine(lines, hash)
		if i < 0 {
			if !slices.Contains(p.Excluded, key) {
				p.Excluded = append(p.Excluded, key)
			}
		} else {
			if desired[key] != "" && lineID(desired[key]) == hash {
				continue
			}
			*value = strings.TrimSpace(strings.Join(slices.Delete(lines, i, i+1), "\n"))
		}
		delete(p.Generated, key)
		changed = true
	}
	for _, key := range keys {
		t, _ := collab.Lookup(key)
		text := desired[key]
		if text == "" || slices.Contains(p.Excluded, key) || p.Generated[key] != "" {
			continue
		}
		field, limit := p.fieldFor(key)
		if key == "chat-name" && *field != "" {
			continue
		}
		if findLine(strings.Split(*field, "\n"), lineID(text)) >= 0 {
			continue
		}
		// Do not introduce an inference which opposes an explicit manual instruction.
		if t.Opposite != "" {
			opposite, _ := collab.Lookup(t.Opposite)
			manual := strings.ToLower(p.Style + "\n" + p.Preferences)
			if slices.ContainsFunc(opposite.Terms, func(x string) bool { return strings.Contains(manual, x) }) {
				continue
			}
		}
		next := strings.TrimSpace(*field + "\n" + text)
		if utf8.RuneCountInString(next) > limit {
			continue
		}
		if p.Generated == nil {
			p.Generated = map[string]string{}
		}
		p.Generated[key] = lineID(text)
		*field = next
		changed = true
	}
	slices.Sort(p.Excluded)
	return changed
}

// The durable evidence job is the recovery record for an interrupted file
// write. Reconcile on startup, after a completed run, and on settings reads.
func (h *Hub) syncProfileLocked(ctx context.Context) (personalSettings, error) {
	current, e := h.readSettings()
	if e != nil {
		return current, e
	}
	job, e := h.nativeState(ctx)
	if e != nil {
		return current, e
	}
	var chat sessionDraft
	if enabled, err := h.store.GetSystemState(ctx, profileAutoKey); err != nil && err != sql.ErrNoRows {
		return current, err
	} else if enabled != "" {
		chat, e = h.profileDraft(ctx, false)
		if e != nil {
			return current, e
		}
	}
	if job.ID == "" && len(current.Generated) == 0 && len(chat.Facts) == 0 {
		return current, nil
	}
	if !current.mergeFindings(job, chat, h.now()) {
		return current, nil
	}
	if err := h.writeSettings(current); err != nil {
		return current, err
	}
	return h.readSettings()
}
func (h *Hub) syncProfile(ctx context.Context) error {
	if h.cfg.HomeDir == "" {
		return nil
	}
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	_, e := h.syncProfileLocked(ctx)
	return e
}
func (h *Hub) personalGeneration(generation string) (string, error) {
	if h.cfg.HomeDir == "" {
		return generation, nil
	}
	p, e := h.readSettings()
	if e != nil {
		return generation, nil
	}
	if len(p.Generated) == 0 && len(p.Excluded) == 0 {
		return generation, nil
	}
	return domain.ComputeHash(generation, p.Revision), nil
}
