package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestProjectAgentProposal(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	ag, per, e := h.EnsureDefaults(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if e = h.store.UpsertNode(ctx, domain.Node{ID: "n", Name: "local"}); e != nil {
		t.Fatal(e)
	}
	chat, e := h.store.UpsertChat(ctx, domain.Chat{AgentID: ag.ID, PersonaID: per.ID, Channel: "web", ExternalChatID: "main"})
	if e != nil {
		t.Fatal(e)
	}
	th, e := h.store.CreateThread(ctx, domain.Thread{ChatID: chat.ID, AgentID: ag.ID, PersonaID: per.ID}, store.ByOwner)
	if e != nil {
		t.Fatal(e)
	}
	sess, e := h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: "n", Harness: domain.HarnessCodex, PermissionMode: domain.PermPlan, Status: domain.SessionRunning})
	if e != nil {
		t.Fatal(e)
	}
	inv := repositoryState{Nodes: []repositoryNode{{Node: "n", Name: "local", Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{
		{Path: "/private/atlas-ui", Main: "/private/atlas-ui", Remote: "example.invalid/org/atlas-ui", Manifests: []protocol.ManifestFact{{File: "package.json", Package: "npm:atlas", Requires: []string{"npm:shared"}}}},
		{Path: "/private/kit", Main: "/private/kit", Remote: "example.invalid/org/kit", Manifests: []protocol.ManifestFact{{File: "package.json", Package: "npm:shared"}}},
		{Path: "/private/extra", Main: "/private/extra", Remote: "example.invalid/other/docs", DiscoveryOnly: true},
	}}}}}
	if e = h.saveRepoState(ctx, &inv); e != nil {
		t.Fatal(e)
	}
	call := func(tool string, args any) protocol.MCPProxyResponse {
		b, _ := json.Marshal(args)
		return h.gateway.Handle(ctx, protocol.MCPProxyRequest{SessionID: sess.ID, NodeID: sess.NodeID, ToolName: tool, Arguments: b})
	}
	for _, tool := range protocol.Builtins() {
		if !tool.Project {
			continue
		}
		name := tool.Name
		if call(name, map[string]any{}).Allowed {
			t.Fatal("unbound session allowed", name)
		}
	}
	h.turnPrompt[sess.ID] = turnInput{extensionOwner: true}
	for _, name := range []string{"alex_get_project_meta", "alex_list_repositories", "alex_list_projects"} {
		r := call(name, map[string]any{})
		if !r.Allowed || strings.Contains(string(r.Result), "/private/") {
			t.Fatalf("%s denied or exposed paths: %s", name, r.Reason)
		}
	}
	r := call("alex_suggest_project_repositories", projectToolInput{Name: "Atlas"})
	var data struct {
		Candidates []repoSuggestion `json:"candidates"`
	}
	if !r.Allowed || json.Unmarshal(r.Result, &data) != nil || len(data.Candidates) != 2 || !strings.Contains(string(r.Result), "package.json") {
		t.Fatalf("no evidence %s %s", r.Reason, r.Result)
	}
	in := projectToolInput{Name: "Atlas", Revision: inv.Revision, Reasons: map[string]string{}}
	for _, c := range data.Candidates {
		in.Repos = append(in.Repos, c.ID)
		in.Reasons[c.ID] = c.Reasons[0]
	}
	in.Primary = in.Repos[0]
	r = call("alex_prepare_project", in)
	var draft struct {
		URL string `json:"review_url"`
	}
	if !r.Allowed || json.Unmarshal(r.Result, &draft) != nil || !strings.HasPrefix(draft.URL, "/projects?draft=") {
		t.Fatal(r.Reason, string(r.Result))
	}
	h.turnPrompt[sess.ID] = turnInput{extensionOwner: true, recognition: &projectRecognition{Auto: true}}
	if auto := call("alex_prepare_project", in); !auto.Allowed || strings.Contains(string(auto.Result), "review_url") {
		t.Errorf("a proposal still awaiting verification offered a premature link: %s", auto.Result)
	}
	h.turnPrompt[sess.ID] = turnInput{extensionOwner: true}
	fetch := func() int {
		return webCall(t, h, "GET", strings.Replace(draft.URL, "/projects?draft=", "/api/v1/projects/draft?id=", 1), nil, nil).Code
	}
	if fetch() != 200 {
		t.Fatal("owner cannot read proposal")
	}
	if p, e := h.store.ListProjects(ctx); e != nil || len(p) != 0 {
		t.Fatal("proposal changed a project")
	}
	if r := call("alex_prepare_project", projectToolInput{Name: "Atlas", Revision: inv.Revision, Reasons: map[string]string{}}); r.Allowed || !strings.Contains(r.Reason, "create_project") {
		t.Fatal("no word on how to make a project without repositories", r.Reason)
	}
	in.Revision++
	if call("alex_prepare_project", in).Allowed {
		t.Fatal("stale revision")
	}
	now := time.Now().Add(25 * time.Hour)
	h.SetClock(func() time.Time { return now })
	if fetch() != 409 {
		t.Fatal("expired proposal accepted")
	}
	inv.Nodes[0].Data.Copies = append(inv.Nodes[0].Data.Copies, protocol.RepositoryIdentity{Main: "/private/fork", Path: "/private/fork", Manifests: []protocol.ManifestFact{{File: "package.json", Package: "npm:shared"}}})
	if got := suggestRepositories(repositoryCards(inv, nil), "", "Atlas", "", nil); len(got) != 1 {
		t.Fatal("ambiguous matches", got)
	}
}

func TestMetadataOnlyProjectLinks(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	inv := repositoryState{Nodes: []repositoryNode{{Node: "a", Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{
		{Path: "/demo/first", Main: "/demo/first", Remote: "example.invalid/org/first", DiscoveryOnly: true},
		{Path: "/demo/second", Main: "/demo/second", Remote: "example.invalid/org/second", DiscoveryOnly: true},
	}}}}}
	if e := h.saveRepoState(ctx, &inv); e != nil {
		t.Fatal(e)
	}
	groups := inv.groups()
	ids := []string{groups[0].ID, groups[1].ID}
	for _, name := range []string{"Team", "Docs"} {
		w := webCall(t, h, "POST", "/api/v1/projects", map[string]any{"name": name, "map_revision": inv.Revision, "repository_ids": ids}, nil)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	projects, e := h.store.ListProjects(ctx)
	if e != nil || len(projects) != 2 {
		t.Fatal("projects", e)
	}
	for _, p := range projects {
		if len(p.Folders) != 0 || len(p.Repositories) != 2 || !p.Repositories[0].MetadataOnly {
			t.Fatal("derived execution grant", p)
		}
	}
	p := projects[0]
	old := p
	p.Repositories = p.Repositories[:1]
	if w := webCall(t, h, "POST", "/api/v1/projects", p, nil); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := webCall(t, h, "POST", "/api/v1/projects", old, nil); w.Code == 200 {
		t.Fatal("stale editor overwrote update")
	}
	if e := h.store.SetProjectPolicy(ctx, p.ID, &store.ProjectPolicy{NodeID: "a", Repository: "/demo/first", Check: "regression", Finish: "verify"}); e == nil {
		t.Fatal("metadata granted hosting")
	}
	forged := store.Project{Name: "forged", Repositories: []store.RepositoryLink{{ID: "untrusted", Name: "forged", MetadataOnly: true}}}
	if w := webCall(t, h, "POST", "/api/v1/projects", forged, nil); w.Code == 200 {
		t.Fatal("forged identity")
	}
}

func TestProjectProofBoundary(t *testing.T) {
	q := projectRecognition{Name: "Atlas"}
	cards := []repoCard{
		{ID: "front", Name: "atlas", Related: []repoEdge{{ID: "kit", File: "package.json", Package: "npm:kit"}, {ID: "unrelated", UsedBy: true}}},
		{ID: "kit", Name: "kit", Related: []repoEdge{{ID: "other", File: "go.mod", Package: "go:other"}}},
		{ID: "other", Name: "other"}, {ID: "unrelated", Name: "atlas-docs"},
	}
	ids := []string{"front", "kit", "other", "unrelated"}
	got := provenLinks(q, store.Project{}, cards, ids)
	if len(got) != 2 || got["front"] == "" || got["kit"] == "" {
		t.Fatal("wrong direct links", got)
	}
	dup := append(cards, repoCard{ID: "alias", Name: "Atlas"})
	if got = provenLinks(q, store.Project{}, dup, ids); len(got) != 0 {
		t.Fatal("ambiguous name selected", got)
	}
	q.Seeds = []string{"front"}
	if got = provenLinks(q, store.Project{}, dup, ids); len(got) != 2 || got["front"] == "" || got["kit"] == "" {
		t.Fatal("explicit seed ignored", got)
	}
	q.Seeds = nil
	cards[0].MetadataOnly = true
	if got = provenLinks(q, store.Project{}, cards, ids); len(got) > 0 {
		t.Fatal("one-time discovery granted automatic membership", got)
	}
	cards[0].MetadataOnly = false
	if got = provenLinks(q, store.Project{}, cards, []string{"kit"}); got["kit"] != "" {
		t.Fatal("model omitted anchor")
	}
}

func TestRecognitionOwnerScope(t *testing.T) {
	h := newTestHub(t)
	ctx := t.Context()
	inv := repositoryState{Nodes: []repositoryNode{{Node: "node", Name: "test"}}}
	if err := h.saveRepoState(ctx, &inv); err != nil {
		t.Fatal(err)
	}
	q := projectRecognition{Auto: true, Name: "Atlas", Revision: inv.Revision}
	in := map[string]any{"prompt": "仅用于测试", "permission_mode": "plan", "harness": "codex", "project_recognition": q}
	w := webCall(t, h, "POST", "/api/v1/chat/send", in, func(r *http.Request) { r.Header.Del("X-Alex-Web") })
	if w.Code == 200 {
		t.Fatal("unverified request")
	}
	in["permission_mode"] = "default"
	if w = webCall(t, h, "POST", "/api/v1/chat/send", in, nil); w.Code == 200 {
		t.Fatal("non-plan recognition request")
	}
	in["permission_mode"] = "plan"
	in["thread_id"] = "prior"
	if w = webCall(t, h, "POST", "/api/v1/chat/send", in, nil); w.Code == 200 {
		t.Fatal("existing conversation was repurposed")
	}
	if list, e := h.store.ListProjects(ctx); e != nil || len(list) > 0 {
		t.Fatal("rejected recognition changed a project")
	}
}

// Claude may have answered before, while a command was running. Its last answer
// is the suggestion. One within other words may be quoted.
func TestProjectAnswerIsTheLastOne(t *testing.T) {
	const words = "我先看一遍清单。"
	h, mac := ownerDesk(t)
	inv := repositoryState{Nodes: []repositoryNode{{Node: "a", Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{{Path: "/demo/first", Main: "/demo/first", Remote: "example.invalid/org/first", DiscoveryOnly: true}}}}}}
	if err := h.saveRepoState(t.Context(), &inv); err != nil {
		t.Fatal(err)
	}
	id := inv.groups()[0].ID
	object := `{"primary_id":"` + id + `","reasons":{"` + id + `":"名称相同"}}`
	fenced := "```json\n" + object + "\n```"
	for i, c := range []struct {
		answers []string
		read    bool
	}{
		{[]string{object}, true}, {[]string{fenced}, true}, {[]string{words, object}, true}, {[]string{words, fenced}, true},
		{[]string{words + "\n\n" + object}, false}, {[]string{object, words}, false},
	} {
		res := chat(t, h, "认一下仓库", map[string]string{"harness": "cc"})
		run := mac.dispatched(i + 1)
		h.mu.Lock()
		in := h.turnPrompt[run.SessionID]
		in.extensionOwner, in.recognition = true, &projectRecognition{Name: "First", Revision: inv.Revision}
		h.turnPrompt[run.SessionID] = in
		h.mu.Unlock()
		text := strings.Join(c.answers, "\n\n")
		for i, answer := range c.answers {
			mac.says(run, fmt.Sprint(i), answer)
		}
		mac.event(run.SessionID, protocol.EventAssistantMessage, ending(run, map[string]any{"text": text, "last_answer": len(c.answers[len(c.answers)-1])}))
		if got := openThread(t, h, res.ThreadID).said(); strings.Contains(got, "名称相同") != c.read || strings.Contains(got, "没有收到可核对的仓库关联依据") == c.read {
			t.Errorf("%q\nwas read as %s", c.answers, got)
		}
		mac.done(run)
		if got := wordsPage(t, h, res.ThreadID); strings.Contains(got, "primary_id") {
			t.Errorf("the page shows what is not meant to be read: %s", got)
		}
	}
}

// The page words the question itself, with the project's name in it. That names
// what to look up, not where to work: a limited device refuses a turn that only
// reads in a directory outside its own.
func TestRecognitionStaysOutOfTheProjectDirectory(t *testing.T) {
	h, mac := ownerDesk(t)
	mac.drop()
	mac.dirs = []string{"/work/atlas"}
	mac.runs = []domain.HarnessKind{domain.HarnessCC, domain.HarnessCodex}
	mac.connect()
	d := sorted(t, h)
	d.where = map[string]string{"Atlas": "Atlas"}
	onRecord(t, h, map[*stopDevice][]protocol.RepositoryIdentity{mac: {checkout("/work/atlas", "github.com/me/atlas")}})
	id, err := h.store.SaveProject(t.Context(), store.Project{Name: "Atlas", Folders: []store.ProjectFolder{{NodeID: mac.id, Path: "/work/atlas", VCS: "git"}}})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := h.repoState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p, err := h.store.ListProjects(t.Context())
	if err != nil || len(p) != 1 {
		t.Fatal(p, err)
	}
	q := projectRecognition{Name: "Atlas", Project: id, Version: p[0].Revision, Revision: inv.Revision}
	n := 0
	for _, harness := range []string{"cc", "codex"} {
		w := webCall(t, h, "POST", "/api/v1/chat/send", map[string]any{"prompt": "识别", "permission_mode": "plan", "harness": harness, "project_recognition": q}, viaDomain)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", harness, w.Code, w.Body)
		}
		n++
		if cmd := mac.rest(n); cmd.CWD != "." || cmd.PermissionMode != domain.PermPlan || string(cmd.Harness) != harness {
			t.Errorf("%s works in %q as %s, %s", harness, cmd.CWD, cmd.Harness, cmd.PermissionMode)
		}
	}
	// What the owner says himself still goes to the project he names.
	speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "看看 Atlas 的测试怎么跑", "harness": "cc"}, viaDomain)
	if cmd := mac.rest(n + 1); cmd.CWD != "/work/atlas" {
		t.Errorf("a sentence about the project went to %q", cmd.CWD)
	}
}
