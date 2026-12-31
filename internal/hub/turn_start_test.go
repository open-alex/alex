package hub

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// One conversation waits for its earlier files, up to half a minute. What the owner
// answers and stops elsewhere on that device gets there all the same, and so does a
// stop for the one that waits: it never begins.
func TestATurnThatWaitsForItsFilesHoldsUpNothing(t *testing.T) {
	h := newTestHub(t)
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
	plan, err := h.assets.Store(t.Context(), strings.NewReader("图"), "平面图.png", "image/png", "", "", domain.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	hand, dir := realDevice(t, h), t.TempDir()
	does := func(sid domain.SessionID, events ...protocol.AdapterEvent) {
		for _, ev := range events {
			ev.SessionID = sid
			hand.events <- ev
		}
	}
	drawing := mustSend(t, h, map[string]any{"prompt": "看看平面图", "harness": "fake", "model": "one", "cwd": dir, "asset_ids": []string{plan.ID}})
	does((<-hand.asked).SessionID, protocol.AdapterEvent{Kind: "started", CLISessionID: "native-a"}, protocol.AdapterEvent{Kind: "completed"})
	waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), drawing.ThreadID) }, "the first turn to end")
	logs := mustSend(t, h, map[string]any{"prompt": "清理旧日志", "harness": "fake"})
	busy := (<-hand.asked).SessionID
	does(busy, protocol.AdapterEvent{Kind: "started", CLISessionID: "native-b"}, protocol.AdapterEvent{Kind: "approval", ApprovalID: "apr_logs", ApprovalKind: domain.ApprovalToolPerm, ApprovalBody: `{"command":"rm old.log"}`})
	waitForCondition(t, 5*time.Second, func() bool { return openThread(t, h, logs.ThreadID).Session.Status == domain.SessionWaitingApproval }, "the approval")

	hand.line.Lock()
	open := func() { hand.line.Unlock() }
	defer func() { open() }()
	next := mustSend(t, h, map[string]any{"thread_id": drawing.ThreadID, "prompt": "接着说", "harness": "fake", "model": "two"})
	if w := webCall(t, h, "POST", "/api/v1/approvals/apr_logs/resolve", map[string]any{"approved": true}, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	soon := time.After(5 * time.Second)
	select {
	case <-hand.allowed:
	case <-soon:
		t.Fatal("the approval waits for the files of another conversation")
	}
	mustStop(t, h, logs.ThreadID, "")
	select {
	case sid := <-hand.stopped:
		if sid != busy {
			t.Errorf("stopped %s, not %s", sid, busy)
		}
	case <-soon:
		t.Fatal("the stop waits for the files of another conversation")
	}
	does(busy, protocol.AdapterEvent{Kind: "error"})

	// Where it works is settled already, so what is asked about files there does not depend on luck.
	note := filepath.Join(dir, "note.txt")
	for method, p := range map[string]any{
		protocol.MethodNodeFSWrite: protocol.NodeFSWriteParams{SessionID: next.SessionID, Path: note, Content: "灯", ScopeRoots: []string{dir}},
		protocol.MethodNodeFSRead:  protocol.NodeFSReadParams{SessionID: next.SessionID, Path: dir + "/plan.txt", ScopeRoots: []string{dir}},
	} {
		if _, err := h.nodes.callRPC(t.Context(), openThread(t, h, drawing.ThreadID).Session.NodeID, method, p, 5*time.Second); err != nil && !strings.Contains(err.Error(), "no such file") {
			t.Errorf("%s: %v", method, err)
		}
	}

	mustStop(t, h, drawing.ThreadID, "")
	waitForCondition(t, 5*time.Second, func() bool { return openThread(t, h, drawing.ThreadID).Session.Status == domain.SessionInterrupted }, "the turn that waits to end")
	open()
	open = func() {}
	if said := openThread(t, h, drawing.ThreadID).said(); !strings.HasSuffix(said, "已停止，还没开始做。") || strings.Contains(said, "没有取到") {
		t.Errorf("the page shows\n%s", said)
	}
	mustSend(t, h, map[string]any{"thread_id": drawing.ThreadID, "prompt": "还是说说吧", "harness": "fake", "model": "two"})
	if req := <-hand.asked; !strings.HasPrefix(req.UserPrompt, "还是说说吧") || len(req.Attachments) != 1 {
		t.Errorf("%s began: %q with %d files", next.SessionID, req.UserPrompt, len(req.Attachments))
	}
}
