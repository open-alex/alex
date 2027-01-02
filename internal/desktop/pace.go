package desktop

import (
	"math"
	"time"
)

const (
	slowest = 300_000
	fastest = 40_000_000
	first   = 8_000_000
	// What waits on its way longer than this is felt.
	queued = 45 * time.Millisecond
	// So long is somebody asked what came in before it counts as gone.
	forgotten = 1500 * time.Millisecond
)

// pace finds how many bits a second the way to the page takes, from how long the pictures
// were under way. The two clocks differ, so only what comes on top of the shortest trip
// counts. It is the same for both ways there.
type pace struct {
	rate     int
	shortest time.Duration // trip, by the two clocks
	since    time.Time     // when the shortest was last looked for anew
	next     time.Duration // the shortest since then
	turned   time.Time     // when the rate was changed last
	late     int           // in a row
	wait     time.Duration // on top of the shortest, smoothed
	used     int           // bits since turned
}

func newPace() *pace {
	return &pace{rate: first, shortest: math.MaxInt64, next: math.MaxInt64}
}

// came says when something that was sent had arrived. big is one that stands alone, which
// is long under way because it is large.
func (p *pace) came(sent, arrived time.Duration, bytes int, big bool, now time.Time) {
	trip := arrived - sent
	// The clocks drift and ways change, so a trip that was shorter long ago is let go.
	if now.Sub(p.since) > 20*time.Second {
		if p.next != math.MaxInt64 {
			p.shortest = p.next
		}
		p.next, p.since = math.MaxInt64, now
	}
	p.next, p.shortest = min(p.next, trip), min(p.shortest, trip)
	over := trip - p.shortest
	p.wait += (over - p.wait) / 8
	p.used += bytes * 8
	if big {
		return
	}
	if over > queued {
		p.late++
	} else {
		p.late = 0
	}
	age := now.Sub(p.turned)
	switch {
	case p.late >= 3 && age > 250*time.Millisecond:
		p.turn(float64(p.rate)*0.75, now)
	case over < queued/2 && age > 300*time.Millisecond:
		// More is only asked for by who uses what it has.
		if float64(p.used) > 0.5*float64(p.rate)*age.Seconds() {
			p.turn(float64(p.rate)*1.15, now)
		} else if age > time.Second {
			p.turn(float64(p.rate), now)
		}
	}
}

// lost is told how many of the packets sent lately did not come.
func (p *pace) lost(gone, all int, now time.Time) {
	if all >= 20 && gone*100 > all*8 && now.Sub(p.turned) > 300*time.Millisecond {
		p.turn(float64(p.rate)*(1-0.5*float64(gone)/float64(all)), now)
	}
}

// stuck is when nothing comes back any more.
func (p *pace) stuck(now time.Time) {
	if now.Sub(p.turned) > 500*time.Millisecond {
		p.turn(float64(p.rate)*0.5, now)
	}
}

func (p *pace) turn(rate float64, now time.Time) {
	p.rate = min(max(int(rate), slowest), fastest)
	p.turned, p.late, p.used = now, 0, 0
}

// fit is how large a picture should be: no larger than the page shows it, nor than what the
// way there can carry sharply.
func fit(w, h, roomW, roomH, rate int) (int, int) {
	scale := 1.0
	if roomW > 0 && roomH > 0 {
		scale = min(scale, max(float64(roomW)/float64(w), 0.2), max(float64(roomH)/float64(h), 0.2))
	}
	most := math.Inf(1)
	switch {
	case rate < 700_000:
		most = 0.6e6
	case rate < 1_800_000:
		most = 1.1e6
	case rate < 4_000_000:
		most = 2.4e6
	}
	if size := float64(w) * float64(h) * scale * scale; size > most {
		scale *= math.Sqrt(most / size)
	}
	even := func(v float64) int { return max(int(math.Round(v/2))*2, 2) }
	return even(float64(w) * scale), even(float64(h) * scale)
}
