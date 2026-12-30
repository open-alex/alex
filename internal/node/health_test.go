package node

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestHealthProcessTotals(t *testing.T) {
	m := processTotals(map[int]domain.SessionID{10: "one", 12: "two", 17: "gone"}, "10 1 0.5 100\n11 10 1.0 12\n12 11 2 9\n13 12 3 20\n14 1 100 99\n")
	if len(m) != 2 || m["one"].RSS != 112*1024 || m["one"].CPU != 1.5 || m["two"].RSS != 29*1024 || m["two"].CPU != 5 {
		t.Fatal(m)
	}
}
func TestHealthSample(t *testing.T) {
	d := Daemon{cfg: DaemonConfig{NodeDir: t.TempDir()}}
	s := d.sample(t.Context(), nil)
	if s.Cores < 1 || s.Memory == nil || s.Free == nil || s.Disk == nil || s.Load == nil || *s.Memory > 100 || *s.Disk > 100 || s.Work != nil {
		t.Fatalf("local counters %+v", s)
	}
}
