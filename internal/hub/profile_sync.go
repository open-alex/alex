package hub

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
)

// Only the fingerprint of a line that Alex wrote down is kept in the owner's
// file. A line he changed is his own from then on, and so is one he removed.
func (p *personalSettings) fieldFor(key string) (*string, int) {
	switch {
	case key == "chat-name":
		return &p.Name, 64
	case strings.HasPrefix(key, "chat-style-"):
		return &p.Style, 1000
	}
	return &p.Preferences, 2000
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

// mergeFacts brings the profile in line with what the owner said about himself.
func (p *personalSettings) mergeFacts(chat sessionDraft) bool {
	desired := map[string]string{}
	var keys []string
	for _, f := range chat.Facts { // the latest name comes first and counts
		key := "chat-" + f.Field + "-" + lineID(f.Text)
		if f.Field == "name" {
			key = "chat-name"
		}
		if desired[key] == "" {
			desired[key] = f.Text
			keys = append(keys, key)
		}
	}
	changed := false
	for key, hash := range p.Generated {
		if !strings.HasPrefix(key, "chat-") { // an earlier version worked it out. The line stays and is the owner's.
			delete(p.Generated, key)
			changed = true
			continue
		}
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
			// The line stays and is the owner's from now on.
			if desired[key] == "" && !chat.known[hash] {
				delete(p.Generated, key)
				changed = true
				continue
			}
			*value = strings.TrimSpace(strings.Join(slices.Delete(lines, i, i+1), "\n"))
		}
		delete(p.Generated, key)
		changed = true
	}
	for _, key := range keys {
		text := desired[key]
		if slices.Contains(p.Excluded, key) || p.Generated[key] != "" {
			continue
		}
		field, limit := p.fieldFor(key)
		if key == "chat-name" && *field != "" || findLine(strings.Split(*field, "\n"), lineID(text)) >= 0 {
			continue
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

// What he said is the record. An interrupted write is made up for on startup and
// whenever the settings are read.
func (h *Hub) syncProfileLocked(ctx context.Context) (personalSettings, error) {
	current, e := h.readSettings()
	if e != nil {
		return current, e
	}
	chat, e := h.profileDraft(ctx, false)
	if e != nil {
		return current, e
	}
	if len(current.Generated) == 0 && len(chat.Facts) == 0 {
		return current, nil
	}
	if !current.mergeFacts(chat) {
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
