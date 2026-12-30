package hub

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func registered(t *testing.T, h *Hub, method, path string, want int) (page store.DeviceSessionPage) {
	t.Helper()
	w := webCall(t, h, method, path, nil, nil)
	if w.Code != want {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	if want == http.StatusOK && json.Unmarshal(w.Body.Bytes(), &page) != nil {
		t.Fatal(w.Body)
	}
	return page
}

// He may scan as often as he likes. What is gone from the device goes, what could
// not be read stays, and what Alex began itself is not there a second time.
func TestSessionsOfADeviceAreRegisteredOnce(t *testing.T) {
	h, mac := ownerDesk(t)
	const page = "/api/v1/nodes/nod_mac/sessions"
	if got := registered(t, h, "GET", page, 200); got.Total != 0 || !got.Scanned.IsZero() {
		t.Fatalf("%+v", got)
	}
	chat(t, h, "看看磁盘", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"cli_session_ref": "of-alex"})
	mac.answers(cmd, "还剩一半。")

	now := h.now()
	one := func(source, id, title string) protocol.DeviceSession {
		return protocol.DeviceSession{Source: source, ID: id, Title: title, Updated: now}
	}
	mac.outside(protocol.DeviceSessions{
		Sessions: []protocol.DeviceSession{one("codex", "a", "慢查询"), one("codex", "b", "接口文档"), one("cursor", "K", "结算页"), one("cc", "of-alex", "看看磁盘")},
		Sources:  []protocol.SessionSource{{Source: "codex", Count: 2}, {Source: "cursor", Count: 1}, {Source: "cc", Count: 1}},
	})
	for range 2 {
		if got := registered(t, h, "POST", page, 200); got.Total != 3 || got.Scanned.IsZero() || got.Sources[0].Count != 2 {
			t.Fatalf("%+v", got)
		}
	}
	if got := registered(t, h, "GET", page+"?source=cursor&q=k", 200); got.Total != 1 || got.Sessions[0].Title != "结算页" {
		t.Fatalf("%+v", got)
	}

	mac.outside(protocol.DeviceSessions{
		Sessions: []protocol.DeviceSession{one("codex", "b", "接口文档二")},
		Sources:  []protocol.SessionSource{{Source: "codex", Count: 1}, {Source: "cursor", Problem: "有的记录读不出来"}},
	})
	got := registered(t, h, "POST", page, 200)
	titles := []string{}
	for _, s := range got.Sessions {
		titles = append(titles, s.Title)
	}
	if slices.Sort(titles); !slices.Equal(titles, []string{"接口文档二", "结算页"}) {
		t.Fatalf("%v", titles)
	}

	mac.outside(protocol.DeviceSessions{Sessions: []protocol.DeviceSession{one("elsewhere", "z", "")}})
	registered(t, h, "POST", page, 409)
	if w := webCall(t, h, "GET", page, nil, func(r *http.Request) { r.Header.Del("X-Alex-Web") }); w.Code != 403 {
		t.Fatalf("anybody can read them: %d", w.Code)
	}
	mac.drop()
	registered(t, h, "POST", page, 409)
	if got = registered(t, h, "GET", page, 200); got.Total != 2 {
		t.Fatalf("they went with the connection: %+v", got)
	}
	if err := h.store.DeleteNode(t.Context(), domain.NodeID("nod_mac")); err != nil {
		t.Fatal(err)
	}
	if left, err := h.store.DeviceSessions(t.Context(), store.DeviceSessionQuery{Node: "nod_mac", Limit: 10}); err != nil || left.Total != 0 || len(left.Sources) != 0 {
		t.Fatalf("%+v %v", left, err)
	}
}

func TestAssistantRegistersSessionsWhenAsked(t *testing.T) {
	h, mac := ownerDesk(t)
	mac.outside(protocol.DeviceSessions{
		Sessions: []protocol.DeviceSession{{Source: "codex", ID: "a", Title: "慢查询"}},
		Sources:  []protocol.SessionSource{{Source: "codex", Count: 1}},
	})
	chat(t, h, "扫描一下 mac 上的会话，注册到 alex", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	if _, refused := calls(t, h, cmd, deviceSessionsTool, map[string]any{"scan": true}); refused == "" {
		t.Fatal("it did not say which device")
	}
	if _, refused := calls(t, h, cmd, deviceSessionsTool, map[string]any{"device": "windows"}); !strings.Contains(refused, "windows") {
		t.Fatal(refused)
	}
	out, refused := calls(t, h, cmd, deviceSessionsTool, map[string]any{"device": "MAC", "scan": true})
	if raw, _ := json.Marshal(out); refused != "" || !strings.Contains(string(raw), "慢查询") || !strings.Contains(string(raw), "/nodes/nod_mac") {
		t.Fatalf("%s %s", refused, raw)
	}
}

// A repository tells the project only where it is in one alone. For the rest the
// assistant may suggest, and nothing is in a project before the owner says so.
func TestSessionsGoIntoProjectsWhenHeAgrees(t *testing.T) {
	h, mac := ownerDesk(t)
	folder := func(remote string) []store.ProjectFolder {
		id := protocol.RepositoryIdentity{Remote: remote}.ID("")
		return []store.ProjectFolder{{NodeID: "nod_mac", Path: "/w/" + remote, VCS: "git", GitRoot: "/w/" + remote, RepositoryID: id, Remote: remote}}
	}
	ids := map[string]string{}
	for name, remote := range map[string]string{"Shop": "example.org/me/shop", "Work": "example.org/me/work", "Oncall": "example.org/me/work"} {
		id, err := h.store.LinkRepositoryFolders(t.Context(), "", name, folder(remote))
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	one := func(id, remote string) protocol.DeviceSession {
		return protocol.DeviceSession{Source: "codex", ID: id, Title: "说 " + id, Repo: remote, RepoID: protocol.RepositoryIdentity{Remote: remote}.ID("")}
	}
	mac.outside(protocol.DeviceSessions{
		Sessions: []protocol.DeviceSession{one("a", "example.org/me/shop"), one("b", "example.org/me/work"), one("c", "example.org/me/work"), {Source: "codex", ID: "d", Title: "hi"}},
		Sources:  []protocol.SessionSource{{Source: "codex", Count: 4}},
	})
	const page = "/api/v1/nodes/nod_mac/sessions"
	registered(t, h, "POST", page, 200)
	if got := registered(t, h, "GET", page+"?suggested=1", 200); got.Total != 1 || got.Suggested != 1 || got.Sessions[0].ID != "a" || got.Sessions[0].Project != ids["Shop"] {
		t.Fatalf("%+v", got)
	}
	chat(t, h, "把这些会话归到项目里", map[string]string{"harness": "cc"})
	cmd := mac.dispatched(1)
	suggest := func(id, project string) map[string]any {
		return map[string]any{"device": "mac", "suggest": []map[string]string{{"source": "codex", "id": id, "project_id": project}}}
	}
	if out, refused := calls(t, h, cmd, deviceSessionsTool, suggest("b", ids["Oncall"])); refused != "" || out["suggested"] != 1.0 {
		t.Fatal(out, refused)
	}
	if out, _ := calls(t, h, cmd, deviceSessionsTool, suggest("c", "prj_nowhere")); out["suggested"] != 0.0 {
		t.Fatal(out)
	}
	in := func(name string) int {
		return registered(t, h, "GET", "/api/v1/projects/"+ids[name]+"/sessions", 200).Total
	}
	if got := registered(t, h, "GET", "/api/v1/device-sessions", 200); got.Total != 4 || got.Sessions[0].Node != "nod_mac" {
		t.Fatalf("%+v", got)
	}
	if in("Shop")+in("Oncall") != 0 {
		t.Fatal("he has not agreed yet")
	}
	file := func(id, project string) {
		t.Helper()
		if w := webCall(t, h, "POST", page+"/filing", map[string]any{"sessions": []map[string]string{{"source": "codex", "id": id, "project_id": project}}}, nil); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	file("a", ids["Shop"])
	when := func() time.Time { return registered(t, h, "GET", page+"?q=a", 200).Sessions[0].Filed }
	filed := when()
	if file("a", ids["Shop"]); filed.IsZero() || !when().Equal(filed) {
		t.Fatalf("filed at %v, then again at %v", filed, when())
	}
	file("b", "") // not that one, and no other
	registered(t, h, "POST", page, 200)
	if out, _ := calls(t, h, cmd, deviceSessionsTool, suggest("b", ids["Oncall"])); out["suggested"] != 0.0 {
		t.Fatal("his choice was changed")
	}
	if got := registered(t, h, "GET", page, 200); got.Suggested != 0 || got.Total != 4 || in("Shop") != 1 {
		t.Fatalf("%+v", got)
	}
	if err := h.store.DeleteProject(t.Context(), ids["Shop"]); err != nil {
		t.Fatal(err)
	}
	if got := registered(t, h, "GET", page+"?q=a", 200); got.Sessions[0].Project != "" || got.Sessions[0].By != "" {
		t.Fatalf("%+v", got)
	}
}
