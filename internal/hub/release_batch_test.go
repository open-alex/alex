package hub

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

func TestDeskReleaseBatch(t *testing.T) {
	h, mac := newerDesk(t)
	ctx := t.Context()
	h.cfg.HomeDir = t.TempDir()
	change, old, batch := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	var probes atomic.Int32
	mac.answer = func(msg protocol.WireMessage) any {
		switch msg.Method {
		case protocol.MethodCommitFacts:
			return protocol.CommitFacts{Commit: change, Repository: "/work/site"}
		case protocol.MethodProjectProbe:
			var q protocol.ProjectProbe
			if json.Unmarshal(msg.Params, &q) != nil || q.Repository != "/work/site" || q.Kind != "git" || q.Commit != change || q.Name != "example.org/team/site" {
				t.Errorf("probe: %+v", q)
			}
			switch probes.Add(1) {
			case 1:
				return &protocol.WireError{Code: -32003, Message: "unknown commit"}
			case 2:
				return protocol.ProbeResult{Detail: "not available"}
			}
			return protocol.ProbeResult{Ready: q.Branch == batch}
		}
		return nil
	}
	res := chat(t, h, "修正页边距", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)
	if _, why := calls(t, h, cmd, protocol.ProductTool, map[string]any{"products": []map[string]any{{"kind": "code", "title": "页边距", "note": "适配打印", "commit": change}}}); why != "" {
		t.Fatal(why)
	}
	mac.answers(cmd, "已提交")
	if err := switchDesk(ctx, h, true); err != nil {
		t.Fatal(err)
	}
	want := func(state string) {
		t.Helper()
		if rows := deskRows(t, h); len(rows) != 1 || rows[0].State != state {
			t.Fatalf("want %s: %+v", state, rows)
		}
	}
	board := func(tip string) publishingBoard {
		t.Helper()
		writeBoard(t, h, "site", "example.org/team/site", map[string]any{"commit": change[:7] + "1", "state": "checking"}, map[string]any{"commit": tip, "state": "live", "version": "2.0"}, map[string]any{"commit": old, "state": "live", "version": "1.0"})
		b, ok := readBoard(h.cfg.HomeDir, "site")
		if !ok {
			t.Fatal("no board")
		}
		return b
	}
	check := func(b publishingBoard) {
		t.Helper()
		if err := checkBatch(ctx, h, b, nil); err != nil {
			t.Fatal(err)
		}
	}
	b := board(old)
	want(unverified)
	if err := checkBatch(ctx, h, b, map[batchRepo]string{{mac.id, "/work/site"}: "example.org/other/site"}); err != nil {
		t.Fatal(err)
	}
	if probes.Load() != 0 {
		t.Fatal("reading progress or an unrelated board queried a device")
	}
	check(b)
	want(unverified)
	check(b)
	want(unverified)
	check(b)
	want(undelivered)
	check(b)
	if got := probes.Load(); got != 3 {
		t.Fatalf("rechecked a known miss: %d", got)
	}
	b = board(batch)
	want(unverified) // the old miss says nothing about this version
	mac.drop()
	check(b)
	want(unverified)
	mac.connect()
	// An obsolete positive answer cannot update a newer board.
	board(old)
	check(b)
	want(undelivered)
	b = board(batch)
	timed, err := h.store.Results(ctx, "")
	if err != nil || len(timed) != 1 {
		t.Fatalf("%+v %v", timed, err)
	}
	check(b)
	want(delivered)
	result, err := resultViews(ctx, h, "")
	if err != nil || len(result) != 1 || len(result[0].Products) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	// Learning what went out with a batch is not news of the matter.
	if !result[0].Changed.Equal(timed[0].Changed) || !result[0].Products[0].Changed.Equal(timed[0].Products[0].Changed) {
		t.Fatalf("the check moved its time: %v %v", timed[0].Changed, result[0].Changed)
	}
	p := result[0].Products[0]
	if p.Commit != change || p.Version != "2.0" || p.State != releaseLive || !p.Known {
		t.Fatalf("batch receipt: %+v", p)
	}
	// Subsequent notes are not evidence of an uncommitted change.
	recent := Progress{Done: []ProgressItem{{Thread: res.ThreadID, Since: time.Now(), changed: time.Now(), Live: liveNone}}}
	if err := showDesk(ctx, h, readDesk(ctx, h), &recent); err != nil || len(recent.Desk) != 1 || recent.Desk[0].State != delivered {
		t.Fatalf("%+v %v", recent.Desk, err)
	}
	recent.Done[0].Files = []string{"left.go"}
	if err := showDesk(ctx, h, readDesk(ctx, h), &recent); err != nil || len(recent.Desk) != 1 || recent.Desk[0].State != undelivered {
		t.Fatalf("%+v %v", recent.Desk, err)
	}
}

func TestDeskFileOnlyReply(t *testing.T) {
	h, mac := ownerDesk(t)
	sayOnWeb(viaLocal)(t, h, "", "整理调研笔记")
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "笔记已整理"}))
	mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{"files": []protocol.TurnFile{{Path: "notes.md", Added: 5}}}))
	if err := switchDesk(t.Context(), h, true); err != nil {
		t.Fatal(err)
	}
	if rows := deskRows(t, h); len(rows) != 1 || rows[0].State != "replied" {
		t.Fatalf("file-only reply: %+v", rows)
	}
}
