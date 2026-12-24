package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// A conversation whose device is away goes on with one that can do the work, and
// Alex says so. It waits only for what is nowhere else.
func TestAConversationDoesNotWaitForADeviceThatIsAway(t *testing.T) {
	h, mac, far := twoDevices(t)
	h.startedAt = time.Now().Add(-time.Minute)
	d := sorted(t, h)
	d.knows(map[string][2]string{
		"再列三个小的": {decide.Say, "列出最大的几个文件"}, "图里标题放大": {decide.Say, "画一张架构图"}, "再查一遍": {decide.Say, "查只在这台的目录"}, "合并进去": {decide.Say, "改到一半的活"},
	})
	big := mustSend(t, h, map[string]any{"prompt": "列出最大的几个文件", "harness": "cc", "node": "macbook-pro", "cwd": "/work/both"})
	cmd := far.dispatched(1)
	far.works(cmd, "cli-far")
	far.answers(cmd, "最大的是 server.go。")
	drawn := mustSend(t, h, map[string]any{"prompt": "画一张架构图", "harness": "cc", "node": "macbook-pro"})
	cmd = far.dispatched(2)
	far.event(cmd.SessionID, protocol.EventToolCompleted, ending(cmd, map[string]any{"id": "draw", "kind": "command", "tool": "Bash", "target": "dot -o map.svg", "status": "ok"}))
	far.rest(2)
	only := mustSend(t, h, map[string]any{"prompt": "查只在这台的目录", "harness": "cc", "node": "macbook-pro", "cwd": "/work/far"})
	far.rest(3)
	half := mustSend(t, h, map[string]any{"prompt": "改到一半的活", "harness": "cc", "node": "macbook-pro", "cwd": "/work/both"})
	cmd = far.dispatched(4)
	far.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "cli-half", "worktree_path": "/work/both/.alex/half"})
	far.rest(4)
	far.drop()

	res := atHome(t, h, "再列三个小的", nil)
	cmd = mac.dispatched(1)
	if res.ThreadID != big.ThreadID || cmd.CWD != "/work/both" || cmd.Harness != domain.HarnessCC || !strings.Contains(cmd.LedgerBlock, "最大的是 server.go") {
		t.Fatalf("%+v\n%+v", res, cmd)
	}
	const stay = "在 macbook-pro 上做的文件还留在那边"
	if said := openThread(t, h, big.ThreadID).said(); !strings.Contains(said, "macbook-pro 不在线，换到了 mac") || strings.Contains(said+cmd.LedgerBlock, stay) || strings.Contains(cmd.LedgerBlock, "要等 macbook-pro 连上") {
		t.Fatal(said)
	}
	mac.rest(1)
	atHome(t, h, "图里标题放大", nil) // needs no directory at all
	if cmd = mac.rest(2); cmd.ThreadID != drawn.ThreadID {
		t.Fatalf("%+v", cmd)
	}
	if !strings.Contains(cmd.LedgerBlock, "要等 macbook-pro 连上") {
		t.Fatal(cmd.LedgerBlock)
	}
	if said := openThread(t, h, drawn.ThreadID).said(); !strings.Contains(said, stay) {
		t.Fatal(said)
	}
	for text, c := range map[string]struct {
		in   domain.ThreadID
		want string
	}{"再查一遍": {only.ThreadID, "「查只在这台的目录」用的目录只在 macbook-pro 上，它现在不在线"}, "合并进去": {half.ThreadID, "「改到一半的活」改到一半的文件只在 macbook-pro 上，它现在不在线"}} {
		w := webCall(t, h, "POST", "/api/v1/intake/send", map[string]string{"prompt": text}, viaLocal)
		if w.Code < 400 || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d %s", text, w.Code, w.Body)
		}
	}
	// Whoever is named is waited for.
	if got := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "接着画", "thread_id": drawn.ThreadID, "node": "macbook-pro"}, viaLocal); got.Code < 400 || !strings.Contains(got.Body.String(), "macbook-pro 不在线") {
		t.Errorf("%d %s", got.Code, got.Body)
	}
	if n := mac.count(protocol.MethodDispatchCommand); n != 2 {
		t.Fatalf("%d turns", n)
	}
}

// Two copies of a repository are the same one, wherever they are on the disk.
func TestTheSameRepositoryIsFoundOnTheOtherDevice(t *testing.T) {
	h, _, _ := twoDevices(t)
	found := func(id domain.NodeID, copies ...protocol.RepositoryIdentity) repositoryNode {
		return repositoryNode{Node: id, Data: protocol.RepositoryInventory{Copies: copies}}
	}
	raw, _ := json.Marshal(repositoryState{Nodes: []repositoryNode{
		found("nod_macbook-pro", protocol.RepositoryIdentity{Path: "/work/far", Main: "/work/far", Remote: "git.example/team/atlas"}, protocol.RepositoryIdentity{Path: "/work/secret", Main: "/work/secret", Remote: "git.example/team/other"}),
		found("nod_mac", protocol.RepositoryIdentity{Path: "/src/atlas", Main: "/src/atlas", Remote: "git.example/team/atlas"}, protocol.RepositoryIdentity{Path: "/src/other", Main: "/src/other", Remote: "git.example/team/other", DiscoveryOnly: true}),
	}})
	if err := h.store.SetSystemState(t.Context(), mapKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{"/work/far": "/src/atlas", "/work/far/web/src": "/src/atlas/web/src", "/work/farther": "", "/work/secret": ""} {
		if got, err := sameRepository(t.Context(), h, "nod_macbook-pro", dir, "nod_mac"); err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", dir, got, err, want)
		}
	}
}
