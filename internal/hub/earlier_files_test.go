package hub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// An earlier file that is gone must not keep the conversation from going on. The
// file a sentence brings itself has to be there.
func TestAnEarlierFileThatIsGoneIsLeftOut(t *testing.T) {
	h := newTestHub(t)
	dir := t.TempDir()
	h.assets = feishu.NewAssetStore(h.store, dir, 0)
	file := func(name string) domain.Asset {
		a, err := h.assets.Store(t.Context(), strings.NewReader(name), name, "text/plain", "", "", domain.VisibilityPrivate)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	lose := func(a domain.Asset) {
		if err := os.Remove(filepath.Join(dir, a.StoragePath)); err != nil {
			t.Fatal(err)
		}
	}
	hand := realDevice(t, h)
	var tid domain.ThreadID
	send := func(text, model string, files ...domain.Asset) {
		t.Helper()
		ids := []string{}
		for _, a := range files {
			ids = append(ids, a.ID)
		}
		res := mustSend(t, h, map[string]any{"thread_id": tid, "prompt": text, "harness": "fake", "model": model, "asset_ids": ids})
		tid = res.ThreadID
	}
	began := func() (names []string, req protocol.AdapterStartRequest) {
		t.Helper()
		select {
		case req = <-hand.asked:
		case <-time.After(5 * time.Second):
			t.Fatalf("no turn began:\n%s", openThread(t, h, tid).said())
		}
		for _, a := range req.Attachments {
			names = append(names, a.Name)
		}
		for _, ev := range []protocol.AdapterEvent{{Kind: "started", CLISessionID: "native-" + string(req.SessionID)}, {Kind: "message", Text: "看过了"}, {Kind: "completed"}} {
			ev.SessionID = req.SessionID
			hand.events <- ev
		}
		waitForCondition(t, 5*time.Second, func() bool { return h.AtRest(t.Context(), tid) }, "the turn to end")
		return names, req
	}

	budget, plan := file("预算.txt"), file("平面图.txt")
	send("看看这两份", "one", budget, plan)
	if names, _ := began(); len(names) != 2 {
		t.Fatalf("got %v", names)
	}
	lose(plan)
	send("接着说", "two", file("清单.txt"))
	names, req := began()
	if strings.Join(names, " ") != "清单.txt 预算.txt" {
		t.Errorf("the next one got %v", names)
	}
	if !strings.Contains(req.LedgerBlock, "之前的附件 平面图.txt 没有取到") {
		t.Errorf("it was not told: %s", req.LedgerBlock)
	}
	if said := openThread(t, h, tid).said(); strings.Count(said, "之前的附件 平面图.txt 没有取到，这一轮没有带。用得上的话请重新发一次。") != 1 {
		t.Errorf("the page shows\n%s", said)
	}

	own := file("新合同.txt")
	lose(own)
	send("看合同", "two", own)
	waitForCondition(t, 5*time.Second, func() bool { return openThread(t, h, tid).Session.Status == domain.SessionFailed }, "the turn to fail")
	if len(hand.asked) != 0 {
		t.Error("it began without the file it was about")
	}
}
