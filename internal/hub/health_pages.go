package hub

import (
	"cmp"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// pageLeft is how long a page counts as used after the last thing somebody did on it. How
// late news reaches one that was left open on another computer troubles nobody, and it has
// drowned what the page in front of the owner measured.
const pageLeft = 5 * time.Minute

// pushed takes in how late news reached a page. idle is how long ago, in milliseconds,
// somebody last did something there. A page from before this was told does not say.
func (m *healthMonitor) pushed(from string, idle *int64, samples []time.Duration) {
	if idle == nil || *idle < 0 || *idle > pageLeft.Milliseconds() {
		return
	}
	for _, d := range samples {
		m.observe(pushTime, d)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.bucket(time.Now().Unix() / 60)
	for _, d := range samples {
		if len(b.pages[from]) < 4096 {
			b.pages[from] = append(b.pages[from], float64(d.Microseconds())/1000)
		}
	}
}

// slowest names the page that waited longest for its news in that minute. Its owner holds m.mu.
func (b *healthBucket) slowest() (from string) {
	var most float64
	for name, list := range b.pages {
		if late := percentile(slices.Clone(list), 95); late > most || late == most && name < from {
			from, most = name, late
		}
	}
	return from
}

func percentile(list []float64, pct int) float64 {
	slices.Sort(list)
	return list[(len(list)*pct-1)/100]
}

// farAddress is where a request comes from. A proxy adds the one it heard from at the end,
// so what comes before that is only claimed. Every address of this computer is the same one.
func farAddress(r *http.Request) netip.Addr {
	said := r.Header.Values("X-Forwarded-For")
	last := r.RemoteAddr
	if len(said) > 0 {
		last = said[len(said)-1]
		last = strings.TrimSpace(last[strings.LastIndex(last, ",")+1:])
	}
	if host, _, err := net.SplitHostPort(last); err == nil {
		last = host
	}
	at, err := netip.ParseAddr(last)
	if err != nil {
		return netip.Addr{}
	}
	at = at.Unmap().WithZone("")
	own, _ := net.InterfaceAddrs()
	if at.IsLoopback() || slices.ContainsFunc(own, func(a net.Addr) bool {
		p, err := netip.ParsePrefix(a.String())
		return err == nil && p.Addr().Unmap() == at
	}) {
		return netip.AddrFrom4([4]byte{127, 0, 0, 1})
	}
	return at
}

// Systems as a browser names them, with what a device calls the same. An iPhone also says
// Mac OS X, and Android also says Linux.
var browserSystems = []struct{ says, name, os string }{
	{"iPhone", "iPhone", "ios"}, {"iPad", "iPad", "ios"}, {"Android", "Android", "android"},
	{"Macintosh", "Mac", "darwin"}, {"Windows", "Windows", "windows"}, {"Linux", "Linux", "linux"},
}

// pageFrom tells in front of which device a page is open: the one that is connected from the
// same address and has the system of that browser. At one address there can be several, and
// a phone. Then it is the system and the address.
func pageFrom(h *Hub, r *http.Request) string {
	at := farAddress(r)
	var system, os string
	for _, s := range browserSystems {
		if strings.Contains(r.UserAgent(), s.says) {
			system, os = s.name, s.os
			break
		}
	}
	nodes, err := h.store.ListNodes(r.Context())
	if err != nil || !at.IsValid() {
		return system
	}
	h.nodes.mu.RLock()
	defer h.nodes.mu.RUnlock()
	nodes = slices.DeleteFunc(nodes, func(n domain.Node) bool {
		c := h.nodes.conns[n.ID]
		return c == nil || c.from != at || n.Labels["os"] != os
	})
	if len(nodes) == 1 {
		return cmp.Or(nodes[0].Name, string(nodes[0].ID))
	}
	return strings.TrimSpace(system + " " + at.String())
}
