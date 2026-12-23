package hub

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// The database is one that 9e87eba0 left behind, the last version to try a failing
// task forever: three of its daily tasks have failed four days in a row, one works,
// and a reminder lies ahead. What failed then ended nothing and must not now.
func TestTasksOfAnOlderAlexGoOn(t *testing.T) {
	zipped, err := os.Open("testdata/tasks-9e87eba0.db.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zipped.Close() }()
	from, err := gzip.NewReader(zipped)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "alex.db")
	to, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(to, from); err != nil {
		t.Fatal(err)
	}
	if err = to.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := newAwayRig(t)
	r.forward(time.Date(2026, 12, 27, 1, 10, 0, 0, time.UTC).Sub(r.now())) // it was closed at 1:04
	device, was := r.h.nodes.conn("nod_test"), r.h
	h := New(st, was.vault, was.cfg)
	h.SetClock(r.now)
	h.nodes.attachConn("nod_test", device)
	if err := st.UpsertNode(t.Context(), must(was.store.GetNode(t.Context(), "nod_test"))); err != nil { // it says what it can do now
		t.Fatal(err)
	}
	h.feishuMgr.activeClient, h.feishuClient = was.feishuMgr.activeClient, was.feishuClient
	r.h, r.n = h, &ownerNotices{hub: h}
	if err := rescheduleCron(t.Context(), h); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if n := h.TickTriggers(t.Context()); n != 0 {
			t.Fatalf("%d runs right after the upgrade", n)
		}
		r.wait(time.Minute)
	}
	r.want(0)
	list, err := st.ListTriggers(t.Context())
	if err != nil || len(list) != 5 {
		t.Fatalf("%d tasks %v", len(list), err)
	}
	for _, tr := range list {
		if !tr.Enabled || tr.LastError != "" {
			t.Errorf("%s: enabled=%v %q", tr.Name, tr.Enabled, tr.LastError)
		}
		if got := listed(t, h, tr.ID); (got.LastRun == nil) != (tr.Kind == "once") {
			t.Errorf("%s ran last: %+v", tr.Name, got.LastRun)
		}
	}
	// From now on they have three tries like any other.
	for day := range triggerFailures {
		r.forward(24 * time.Hour)
		if n := h.TickTriggers(t.Context()); n != 4 {
			t.Fatalf("%d runs on day %d", n, day+1)
		}
		waitForCondition(t, 3*time.Second, func() bool {
			running, _ := st.ListSessionsByStatus(t.Context(), domain.SessionRunning)
			for _, s := range running {
				r.fail(SendResult{SessionID: s.ID, ThreadID: s.ThreadID}, domain.ErrAuthInvalid, "login expired")
			}
			live, err := st.LiveTurns(t.Context(), "")
			return err == nil && len(live) == 0
		}, "all of them to fail")
	}
	h.TickTriggers(t.Context())
	if list, err = st.ListTriggers(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, tr := range list {
		if tr.Enabled != (tr.Kind == "once") {
			t.Errorf("%s after three failures: enabled=%v", tr.Name, tr.Enabled)
		}
	}
}
