package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// Where the time goes that Alex has a turn. Between tookDispatch and tookSettle the
// device has it, see protocol.TurnParts.
const (
	tookHandOn    = "hand_on"      // since the turn ended that it follows
	tookJudge     = "judge"        // the classifier
	tookDevice    = "device"       // one that is away, or that looks at its executors again
	tookDirectory = "directory"    // what a device finds there
	tookMemory    = "memory"       // what is remembered of this
	tookOther     = "other"        // all else before it is saved
	tookSave      = "save"         // from the first word of it that is kept
	tookDispatch  = store.TurnSent // the wait for a place on the device included
	tookSettle    = "settle"       // a handoff to another device included
)

var turnParts = slices.Concat([]string{tookHandOn, tookJudge, tookDevice, tookDirectory, tookMemory, tookOther, tookSave, tookDispatch}, protocol.TurnParts, []string{tookSettle})

// turnClock goes along in the context of a turn. It is in one part at any moment, so the
// parts add up to all of the time.
type turnClock struct {
	mu    sync.Mutex
	part  string
	since time.Time
	took  map[string]time.Duration // nil if it only tells when the turn before has ended
}

type turnClockKey struct{}

func clockOf(ctx context.Context) *turnClock {
	c, _ := ctx.Value(turnClockKey{}).(*turnClock)
	return c
}

// timed starts the clock where a sentence comes in, or goes out after it waited.
func timed(ctx context.Context) context.Context {
	c := &turnClock{part: tookOther, since: time.Now(), took: map[string]time.Duration{}}
	if before := clockOf(ctx); before != nil && before.took != nil {
		return ctx
	} else if before != nil {
		c.took[tookHandOn] = c.since.Sub(before.since)
	}
	return context.WithValue(ctx, turnClockKey{}, c)
}

// turnEnded is for what is done about the end of a turn.
func turnEnded(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnClockKey{}, &turnClock{since: time.Now()})
}

// turnTo begins another part and returns the one it was in.
func turnTo(ctx context.Context, part string) (was string) {
	c := clockOf(ctx)
	if c == nil || c.took == nil {
		return part
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	c.took[c.part] += now.Sub(c.since)
	was, c.part, c.since = c.part, part, now
	return was
}

// during is for a part that ends where it is called: defer during(ctx, part)().
func during(ctx context.Context, part string) (over func()) {
	was := turnTo(ctx, part)
	return func() { turnTo(ctx, was) }
}

// readyToGo takes what is on the clock. Another attempt with it starts from zero.
func readyToGo(ctx context.Context) protocol.TurnTimes {
	out := protocol.TurnTimes{store.TurnReady: time.Now().UnixMilli()}
	turnTo(ctx, tookOther)
	if c := clockOf(ctx); c != nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		for part, d := range c.took {
			out[part] = d.Milliseconds()
		}
		clear(c.took)
	}
	return out
}

// tookToEnd is what the device said of a turn with its end, and how long that end took.
func tookToEnd(ctx context.Context, ev protocol.NodeEventParams) protocol.TurnTimes {
	var said struct {
		Took protocol.TurnTimes `json:"took"`
	}
	_ = json.Unmarshal(ev.Payload, &said)
	out := protocol.TurnTimes{}
	for _, part := range protocol.TurnParts {
		if ms, ok := said.Took[part]; ok {
			out[part] = ms
		}
	}
	if c := clockOf(ctx); c != nil {
		out[tookSettle] = time.Since(c.since).Milliseconds()
	}
	return out
}

// turnPart sums up one part of the latest attempts.
type turnPart struct {
	Part    string `json:"part"`
	Count   int    `json:"count"` // in so many it was there
	P50     *int64 `json:"p50_ms"`
	P90     *int64 `json:"p90_ms"`
	Max     *int64 `json:"max_ms"`
	Unknown int    `json:"unknown,omitempty"` // it ended, but its device does not tell this part, or it never came to it
}

func sumUpTurns(list []store.TurnTaking) []turnPart {
	out := make([]turnPart, 0, len(turnParts))
	for _, part := range turnParts {
		one, device := turnPart{Part: part}, slices.Contains(protocol.TurnParts, part)
		var all []int64
		for _, t := range list {
			for _, a := range t.Attempts {
				if ms, ok := a[part]; ok {
					all = append(all, ms)
				} else if _, over := a[tookSettle]; over && device {
					one.Unknown++
				}
			}
		}
		if one.Count = len(all); one.Count > 0 {
			slices.Sort(all)
			at := func(pct int) *int64 { return &all[(len(all)*pct-1)/100] }
			one.P50, one.P90, one.Max = at(50), at(90), at(100)
		}
		out = append(out, one)
	}
	return out
}

// turnTimes shows whoever looks after Alex where the time of the latest turns went:
// curl "http://127.0.0.1:<port>/api/v1/health/turns?last=200".
func turnTimes(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		last, err := strconv.Atoi(r.URL.Query().Get("last"))
		if err != nil {
			last = 200
		}
		list, err := h.store.LatestTimes(r.Context(), min(max(last, 1), 1000))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{"parts": sumUpTurns(list), "turns": list})
	}
}
