package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

const (
	timelineSeenKey = "timeline-seen"
	awayAfter       = time.Hour
	awayListed      = 20
)

// timelineSeen is how far the owner has read, on whichever device, and what
// happened the last time he was away.
type timelineSeen struct {
	ID   domain.MessageID `json:"id"`
	At   time.Time        `json:"at"`
	Away *awayStretch     `json:"away,omitempty"`
}

type awayStretch struct {
	From   time.Time  `json:"from"`
	To     time.Time  `json:"to"`
	Done   int        `json:"done"`
	Failed int        `json:"failed"`
	Owner  int        `json:"owner"`
	Items  []awayItem `json:"items"`
}

type awayItem struct {
	Thread timelineThread `json:"thread"`
	State  string         `json:"state"`
	Note   string         `json:"note,omitempty"`
}

func readSeen(ctx context.Context, h *Hub) (s timelineSeen, err error) {
	raw, err := h.store.GetSystemState(ctx, timelineSeenKey)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &s)
	}
	return s, err
}

// seenAndAway is what the newest page shows of that. A stretch that is not on
// record yet is one from which he has just come back.
func seenAndAway(ctx context.Context, h *Hub) (*timelineSeen, *awayStretch, error) {
	s, err := readSeen(ctx, h)
	if err != nil {
		return nil, nil, err
	}
	away, left, err := lastAway(ctx, h, s)
	if !left {
		away = s.Away
	}
	if s.Away = nil; s.ID == "" {
		return nil, away, err
	}
	return &s, away, err
}

// lastAway is the latest stretch since he last looked here in which he was away
// and something happened. Whatever he says, wherever, means that he was there.
func lastAway(ctx context.Context, h *Hub, s timelineSeen) (away *awayStretch, left bool, err error) {
	said, err := h.store.SaidLately(ctx, theOwner, s.At)
	if err != nil {
		return nil, false, err
	}
	there := []time.Time{h.now()}
	for _, one := range said {
		there = append(there, one.At)
	}
	if s.ID != "" {
		there = append(there, s.At)
	} else {
		there = there[:min(len(there), 2)] // nobody knows what he has seen before
	}
	slices.SortFunc(there, func(a, b time.Time) int { return b.Compare(a) })
	for i := 1; i < len(there); i++ {
		if there[i-1].Sub(there[i]) < awayAfter {
			continue
		}
		left = true
		if away, err = whatHappened(ctx, h, there[i], there[i-1]); err != nil || away != nil {
			return away, true, err
		}
	}
	return nil, left, nil
}

// whatHappened counts what came to an end or began to wait for him meanwhile, by
// how the same things stand on the board.
func whatHappened(ctx context.Context, h *Hub, from, to time.Time) (*awayStretch, error) {
	p, err := progressSince(ctx, h, from)
	if err != nil {
		return nil, err
	}
	a := &awayStretch{From: from.UTC(), To: to.UTC(), Items: []awayItem{}}
	count := func(list []ProgressItem, state string, n *int) {
		for _, it := range list {
			if failed := it.Phase == "failed" || it.Phase == "outcome_unknown"; !it.Since.After(from) || it.Since.After(to) || state != "done" && failed != (state == "failed") {
				continue
			}
			if *n++; len(a.Items) < awayListed {
				a.Items = append(a.Items, awayItem{timelineThread{ID: it.Thread, Title: it.Title, Mission: it.Mission}, state, it.Detail})
			}
		}
	}
	count(p.Owner, "owner", &a.Owner)
	count(slices.Concat(p.Owner, p.Interrupted), "failed", &a.Failed)
	count(p.Done, "done", &a.Done)
	if a.Owner+a.Failed+a.Done == 0 {
		return nil, nil
	}
	return a, nil
}

func (h *Hub) timelineSeen(w http.ResponseWriter, r *http.Request) {
	if !mayReadTimeline(h, w, r) {
		return
	}
	var body struct {
		ID domain.MessageID `json:"id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil || body.ID == "" {
		http.Error(w, say.T("请指明是哪一条"), http.StatusBadRequest)
		return
	}
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	ctx := r.Context()
	s, err := readSeen(ctx, h)
	var away *awayStretch
	var left bool
	if err == nil {
		away, left, err = lastAway(ctx, h, s)
	}
	if s.ID, s.At = body.ID, h.now().UTC(); left {
		s.Away = away
	}
	if err == nil {
		var raw []byte
		if raw, err = json.Marshal(s); err == nil {
			err = h.store.SetSystemState(ctx, timelineSeenKey, string(raw))
		}
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if left {
		h.bus.Publish("timeline.updated", map[string]any{})
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}
