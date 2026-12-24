package hub

import (
	"context"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

const (
	// deviceSilence is how long a device may say nothing. It reports every 30
	// seconds, so three reports in a row are missing then.
	deviceSilence = 90 * time.Second
	// deviceGone is when Alex stops waiting for what ran on a device. Before that
	// the turn may well go on over there, and doing it again would do it twice.
	deviceGone = 24 * time.Hour
	// Devices need a while to find a Hub that has just started or woken up.
	timeToReturn = 10 * time.Minute
)

// awake is how long the Hub has been up without its computer sleeping.
type awake struct{ since, last time.Time }

func (a *awake) settle(ctx context.Context, h *Hub) {
	now := h.now().Round(0) // the wall clock: the other one stops while a Mac sleeps
	if gap := now.Sub(a.last); gap < 0 || gap > timeToReturn/2 {
		a.since = now
	}
	a.last = now
	if now.Sub(a.since) >= timeToReturn {
		_, _ = h.ReconcileOfflineOrphans(ctx, deviceGone)
	}
}

func settleAway(ctx context.Context, h *Hub) {
	var hub awake
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		hub.settle(ctx, h)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// lost reports whether nothing was heard from a device for so long that its
// turns are given up. since counts for one that is no longer known.
func lost(ctx context.Context, h *Hub, node domain.NodeID, since time.Time, age time.Duration) bool {
	if h.nodes.IsOnline(node) {
		return false
	}
	if n, err := h.store.GetNode(ctx, node); err == nil {
		since = n.LastSeenAt
	}
	return h.now().Sub(since) > age
}

type turnPlace struct {
	State string      `json:"state"`
	Text  string      `json:"text"`
	Last  *store.Sign `json:"last,omitempty"` // of the turn that runs
}

// placeOf is whereAt for the page of a conversation, and nil between turns.
func placeOf(ctx context.Context, h *Hub, th domain.Thread) *turnPlace {
	if !slices.Contains([]string{"starting", "queued", "running"}, th.Status) {
		return nil
	}
	state, text := whereAt(ctx, h, th)
	place := &turnPlace{State: state, Text: text}
	if last, err := h.store.GetLatestSessionByThread(ctx, th.ID); err == nil && state == "running" {
		if sign, err := h.store.LastSign(ctx, th.ID, last.ID); err == nil && !sign.At.IsZero() {
			place.Last = &sign
		}
	}
	return place
}

// startQueued starts what waited for a device to come back.
func startQueued(ctx context.Context, h *Hub, node domain.NodeID) {
	for _, turn := range h.slots.Next(node) {
		h.dispatchPromoted(ctx, turn)
	}
}
