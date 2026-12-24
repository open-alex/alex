package hub

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestNamedRepositoriesSayWhereTheyAre(t *testing.T) {
	h := newTestHub(t)
	copies := []protocol.RepositoryIdentity{
		{Path: "/home/me/old/Alex", Main: "/home/me/old/Alex", Remote: "github.com/open-alex/alex", DiscoveryOnly: true},
		{Path: "/work/Alex", Main: "/work/Alex", Remote: "github.com/open-alex/alex"},
		{Path: "/work/Alex-wt/fix-login", Main: "/work/Alex", Remote: "github.com/open-alex/alex"},
		{Path: "/work/ledger", Main: "/work/ledger"},
		{Path: "/home/me/diary", Main: "/home/me/diary", DiscoveryOnly: true},
		{Path: "/work/x", Main: "/work/x"},
	}
	for _, name := range []string{"mac", "other"} {
		if err := h.store.UpsertNode(t.Context(), domain.Node{ID: domain.NodeID("nod_" + name), Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(repositoryState{Nodes: []repositoryNode{{Node: "nod_mac", Data: protocol.RepositoryInventory{Copies: copies}}}})
	if err := h.store.SetSystemState(t.Context(), mapKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	// He calls it something else in a project of his.
	if _, err := h.store.SaveProject(t.Context(), store.Project{Name: "家用", Repositories: []store.RepositoryLink{{ID: repoIdentity("nod_mac", copies[3]), Name: "ledger", Alias: "账本", MetadataOnly: true}}}); err != nil {
		t.Fatal(err)
	}
	for words, want := range map[string]string{
		"Alex 仓库里判断上下文窗口的函数在哪？": "「alex」在 /work/Alex。",
		"看看alex，再看 ledger":      "「alex」在 /work/Alex；「ledger」在 /work/ledger。",
		"看看 alex.":              "「alex」在 /work/Alex。",
		"fix-login 改到哪了":        "「fix-login」在 /work/Alex-wt/fix-login。",
		"把上个月的记进账本":             "「账本」在 /work/ledger。",
		"diary 里写了啥":            "「diary」在 /home/me/diary。",
		"alex-web 和 alex.db":    "",
		"~/.alex 里有什么":          "",
		"问问 Alexander":          "",
		"x 是多少":                 "",
		"那个派活的工具在哪":             "",
	} {
		got := namedRepositories(t.Context(), h, "nod_mac", ".", words)
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%s: %q", words, got)
		}
	}
	for _, cwd := range []string{"/work/Alex", "/work/Alex/internal"} {
		if got := namedRepositories(t.Context(), h, "nod_mac", cwd, "Alex 的测试怎么跑"); got != "" {
			t.Errorf("standing in %s it is told %q", cwd, got)
		}
	}
	if got := namedRepositories(t.Context(), h, "nod_mac", "/work/Alex", "ledger 怎么调 Alex 的接口"); !strings.Contains(got, "/work/ledger") || strings.Contains(got, "「alex」") {
		t.Errorf("standing in one of two it is told %q", got)
	}
	if got := namedRepositories(t.Context(), h, "nod_other", ".", "Alex 的测试怎么跑"); !strings.Contains(got, "「alex」只在 mac 上，现在不在线。") {
		t.Errorf("a device without it is told %q", got)
	}
	if err := h.store.DeleteNode(t.Context(), "nod_mac"); err != nil {
		t.Fatal(err)
	}
	if got := namedRepositories(t.Context(), h, "nod_other", ".", "Alex 的测试怎么跑"); got != "" {
		t.Errorf("after the owner has removed that one it is told %q", got)
	}
}

func TestNamedRepositoriesAreSaidOnceInAConversation(t *testing.T) {
	h := newTestHub(t)
	sess := domain.Session{ID: "ses_1", CLISessionRef: "native", Status: domain.SessionCompleted}
	owner := ownerContext{Named: "[仓库目录] 「alex」在 /work/Alex"}
	block, stamp := h.turnDelta(t.Context(), sess, false, owner, domain.WorkingStateLedger{}, "")
	if !strings.Contains(block, "/work/Alex") {
		t.Fatalf("not told: %q", block)
	}
	if err := h.store.SetSystemState(t.Context(), contextKey(sess), stamp); err != nil {
		t.Fatal(err)
	}
	if block, _ = h.turnDelta(t.Context(), sess, true, owner, domain.WorkingStateLedger{}, ""); block != "" {
		t.Fatalf("told again: %q", block)
	}
}
