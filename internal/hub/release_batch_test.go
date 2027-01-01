package hub

import (
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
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
			case 3:
				return protocol.ProbeResult{Ready: false} // ancestry-only device
			}
			return protocol.ProbeResult{Ready: q.Branch == batch, PatchChecked: true}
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
	// A miss saved before patch comparison is neither display evidence nor
	// a reason to skip this exact batch after the device upgrades.
	if _, err := h.store.Writer().ExecContext(ctx, `INSERT INTO product_release_misses
 (product_id,commit_id,node_id,repository,board,tip)
 SELECT id,commit_id,node_id,repository,'site',? FROM products WHERE commit_id=?`, old, change); err != nil {
		t.Fatal(err)
	}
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
	want(unverified)
	check(b)
	want(undelivered)
	check(b)
	if got := probes.Load(); got != 4 {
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
	timed := everyResult(t, h)
	if len(timed) != 1 {
		t.Fatalf("%+v", timed)
	}
	check(b)
	want(delivered)
	result := everyResult(t, h)
	if len(result) != 1 || len(result[0].Products) != 1 {
		t.Fatalf("%+v", result)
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

func TestDeskRecoveredRelease(t *testing.T) {
	for _, state := range []string{releaseFailed, releaseHeld, "committed"} {
		t.Run(state, func(t *testing.T) {
			h, mac := newerDesk(t)
			ctx := t.Context()
			h.cfg.HomeDir = t.TempDir()
			change, tip := strings.Repeat("a", 40), strings.Repeat("b", 40)
			mac.answer = func(msg protocol.WireMessage) any {
				switch msg.Method {
				case protocol.MethodCommitFacts:
					return protocol.CommitFacts{Commit: change, Repository: "/work/site"}
				case protocol.MethodProjectProbe:
					return protocol.ProbeResult{Ready: state != "committed", PatchChecked: state == "committed"}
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
			old := map[string]any{"commit": change, "state": state, "reason": "old failure"}
			live := map[string]any{"commit": tip, "state": "live", "version": "2.0"}
			writeBoard(t, h, "site", "", live, old)
			followReleases(ctx, h)
			b, _ := readBoard(h.cfg.HomeDir, "site")
			if err := checkBatch(ctx, h, b, nil); err != nil {
				t.Fatal(err)
			}
			if state == "committed" {
				if rows := deskRows(t, h); len(rows) != 1 || rows[0].State != undelivered {
					t.Fatalf("missing negative evidence: %+v", rows)
				}
				// An edited port cannot be inferred from the title or a pending request.
				pending := map[string]any{"commit": strings.Repeat("c", 40), "state": "queued", "includes": []string{change}}
				live["includes"] = []string{change[:7], "bad"}
				writeBoard(t, h, "site", "", pending, live)
				followReleases(ctx, h)
				if got, err := h.store.ProductsIn(ctx, res.ThreadID); err != nil || len(got) != 1 || got[0].State != state {
					t.Fatalf("premature receipt: %+v %v", got, err)
				}
				live["includes"] = []string{strings.ToUpper(change), change}
				writeBoard(t, h, "site", "", live)
			}
			followReleases(ctx, h) // re-reading a stale failure must not undo a receipt
			got, err := h.store.ProductsIn(ctx, res.ThreadID)
			if err != nil || len(got) != 1 || got[0].Commit != change || got[0].State != releaseLive || got[0].Version != "2.0" || got[0].Reason != "" {
				t.Fatalf("receipt: %+v %v", got, err)
			}
			w := webCall(t, h, "GET", "/api/v1/progress", nil, viaDomain)
			var p Progress
			if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || len(p.Desk) != 1 || p.Desk[0].State != delivered {
				t.Fatalf("desk: %d %+v %v", w.Code, p.Desk, err)
			}
		})
	}
}

// He took a commit out of the queue, and did it again in another one. The first went on
// waiting for its release for good, and held up what the second had delivered.
func TestDeskCommitThatLeftTheQueue(t *testing.T) {
	first, again, other := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	h, mac := newerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	board := func(items ...map[string]any) {
		t.Helper()
		writeBoard(t, h, "site", "", append(items, map[string]any{"commit": other, "title": "别的", "state": releaseLive, "version": "1.0"})...)
		followReleases(t.Context(), h)
	}
	tid := chat(t, h, "换执行器接着做", map[string]string{"harness": "cc", "cwd": "/work/site"}).ThreadID
	waits := func(cmd protocol.DispatchCommandParams, commit string) {
		t.Helper()
		board(map[string]any{"commit": commit, "title": "换执行器", "state": "queued"})
		asks(t, h, cmd, map[string]any{"action": "wait", "until": "release", "commit": commit, "then": "核对"})
		mac.answers(cmd, "在排队。")
	}
	states := func() map[string]string {
		t.Helper()
		out := map[string]string{}
		for _, p := range must(h.store.ProductsIn(t.Context(), tid)) {
			out[p.Commit] = p.State
		}
		return out
	}
	waits(mac.dispatched(1), first)
	if got := states(); got[first] != "queued" {
		t.Fatalf("%v", got)
	}
	// A board that cannot be read says nothing about what is on it.
	writeBoard(t, h, "site", "")
	if err := os.WriteFile(boardAt(t, h, "site"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeBoard(t, h, "another", "", map[string]any{"commit": other, "title": "别的", "state": releaseLive, "version": "1.0"})
	followReleases(t.Context(), h)
	if got := states(); got[first] != "queued" {
		t.Fatalf("a broken board: %v", got)
	}
	board() // it was taken out, and nothing has taken its place yet
	if got := states(); got[first] != store.ProductCommitted {
		t.Fatalf("out of the queue: %v", got)
	}
	board(map[string]any{"commit": first, "title": "换执行器", "state": "queued"})
	if got := states(); got[first] != "queued" {
		t.Fatalf("back in the queue: %v", got)
	}
	tell(t, h, tid, "撤回，改完再排", nil)
	cmd := mac.dispatched(2)
	asks(t, h, cmd, map[string]any{"action": "cancel_wait"})
	waits(cmd, again)
	board(map[string]any{"commit": again, "title": "换执行器", "state": releaseLive, "version": "1.1"})
	if got := states(); got[first] != store.ProductReplaced || got[again] != releaseLive {
		t.Fatalf("done again: %v", got)
	}
}
