package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/capability"
	"github.com/open-alex/alex/internal/collab"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/version"
)

type deviceRow struct{ Version, Commit, Status string }

func deviceInList(t *testing.T, h *Hub, id domain.NodeID) deviceRow {
	t.Helper()
	w := webCall(t, h, http.MethodGet, "/api/v1/nodes", nil, nil)
	var list struct {
		Nodes []struct {
			ID domain.NodeID
			deviceRow
		} `json:"nodes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, n := range list.Nodes {
		if n.ID == id {
			return n.deviceRow
		}
	}
	t.Fatalf("device %q is not listed", id)
	return deviceRow{}
}

// oldDevice speaks as a program that does not report its version. Without
// answers it is 3.0.0, which refreshes its catalog and stays silent on requests
// it does not know. With answers it is a later 3.0.1, such as 44bb23c5.
func oldDevice(t *testing.T, url, id, token string, answers map[string]string) (heard func() []string, leave func()) {
	t.Helper()
	program := ""
	if answers != nil {
		program = `"managed_version":2,"managed_codex":true,`
	}
	ctx := t.Context()
	c, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{
		"Authorization": {"Bearer " + token}, "X-Alex-Node-ID": {id},
	}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var methods []string
	registered := make(chan struct{})
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"jsonrpc":"2.0","id":"reg","method":"node.register","params":{`+program+`
		"project_dirs":true,"workdir_probe":true,"protocol_version":1,
		"node_name":"Studio","labels":{"os":"darwin"},"harnesses":[{"Harness":"fake","Status":"ready"}],"last_node_event_seq":0}}`)); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var msg protocol.WireMessage
			_ = json.Unmarshal(data, &msg)
			if msg.ID == "reg" {
				close(registered)
				continue
			}
			mu.Lock()
			methods = append(methods, msg.Method)
			mu.Unlock()
			if msg.Method == protocol.MethodNodeRefreshCatalog {
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"jsonrpc":"2.0","id":"`+msg.ID+`","result":{"harnesses":[{"Harness":"fake","Status":"ready"}]}}`))
			} else if answer := answers[msg.Method]; answer != "" {
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"jsonrpc":"2.0","id":"`+msg.ID+`","result":`+answer+`}`))
			}
		}
	}()
	select {
	case <-registered:
	case <-time.After(5 * time.Second):
		t.Fatal("the Hub did not accept an old device")
	}
	return func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), methods...)
		}, func() {
			_ = c.Close(websocket.StatusNormalClosure, "stop")
		}
}

func addDevice(t *testing.T, h *Hub, id domain.NodeID) (url, token string) {
	t.Helper()
	token = "device-" + string(id)
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: id, Name: "Studio", AuthTokenHash: store.HashToken(token), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(h.nodes.ServeWS))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), token
}

func TestNewHubTellsOwnerToUpdateAnOldDevice(t *testing.T) {
	h := newTestHub(t)
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	heard, _ := oldDevice(t, url, string(id), token, nil)

	if row := deviceInList(t, h, id); row.Status != "online" || row.Version != "" || row.Commit != "" {
		t.Fatalf("unexpected version for an old device: %+v", row)
	}
	// The last scan found one checkout before the Hub was updated.
	last := repositoryState{Nodes: []repositoryNode{{Node: id, Name: "Studio", Data: protocol.RepositoryInventory{Copies: []protocol.RepositoryIdentity{{Path: "/work/app", Main: "/work/app"}}}}}}
	if err := h.saveRepoState(t.Context(), &last); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, path string
		body       any
	}{
		{"join a repository to a project", "/api/v1/projects/map", map[string]any{"Action": "link", "Revision": 1, "Name": "app", "Repos": []string{last.groups()[0].ID}}},
		{"scan repositories", "/api/v1/projects/map", map[string]any{"Action": "scan", "Revision": 1, "Nodes": []string{string(id)}}},
		{"import repositories", "/api/v1/projects/repositories", map[string]any{"action": "scan", "node": id}},
		{"find sessions for the profile", "/api/v1/settings/native-profile", map[string]any{"Action": "preview", "Days": 30}},
		{"find skills", "/api/v1/settings/skills/preview", map[string]any{"Node": id}},
		{"find connections", "/api/v1/settings/discovery", map[string]any{"Node": id, "Kind": "mcp"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- webCall(t, h, http.MethodPost, tc.path, tc.body, nil) }()
			select {
			case w := <-done:
				if !strings.Contains(w.Body.String(), "版本太旧，更新后再试") {
					t.Fatalf("the owner is not told to update: %d %s", w.Code, w.Body)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("still waiting for a device that will never answer")
			}
		})
	}
	if now, err := h.repoState(t.Context()); err != nil || len(now.groups()) != 1 {
		t.Fatalf("a refused scan emptied the last list: %+v %v", now, err)
	}

	// Everything it already understood keeps working.
	if w := webCall(t, h, http.MethodPost, "/api/v1/nodes/studio/refresh-catalog", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("an old device lost a request it knows: %d %s", w.Code, w.Body)
	}
	if got := heard(); len(got) != 1 || got[0] != protocol.MethodNodeRefreshCatalog {
		t.Fatalf("sent %v to an old device", got)
	}
}

func TestDeviceWithoutAVersionStillDoesWhatItKnows(t *testing.T) {
	h := newTestHub(t)
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	oldDevice(t, url, string(id), token, map[string]string{
		capability.Method:            `{"Items":[{"ID":"calendar","Name":"calendar"}]}`,
		protocol.MethodRepoScan:      `{"root":"/work","paths":["/work/app"]}`,
		protocol.MethodRepositoryMap: `{"Copies":[{"Path":"/work/app","Main":"/work/app"}]}`,
		protocol.MethodSkillSource:   `[{"Skill":"weekly"}]`,
		collab.ModelMethod:           `{"Model":"sonnet","Problem":"","Accepted":["tests"]}`,
	})
	if row := deviceInList(t, h, id); row.Status != "online" || row.Version != "" {
		t.Fatalf("this device reports a version: %+v", row)
	}

	for _, tc := range []struct {
		name, path, want string
		body             any
	}{
		{"find connections", "/api/v1/settings/discovery", "calendar", map[string]any{"Node": id, "Kind": "mcp"}},
		{"import repositories", "/api/v1/projects/repositories", "/work/app", map[string]any{"action": "scan", "node": id}},
		{"scan repositories", "/api/v1/projects/map", "/work/app", map[string]any{"Action": "scan", "Nodes": []string{string(id)}}},
		{"find skills", "/api/v1/settings/skills/preview", "weekly", map[string]any{"Node": id}},
	} {
		if w := webCall(t, h, http.MethodPost, tc.path, tc.body, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body)
		}
	}
	// The daily profile needs a second device to review what the first one wrote.
	if _, _, err := h.EnsureDefaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := h.judgeNative(t.Context(), "profile", nativeReviewer{Node: id, Harness: "cc"}, collab.VerdictRequest{}); got.Result.Problem != "" || got.Result.Model != "sonnet" {
		t.Errorf("review for the profile: %+v", got.Result)
	}

	// Only silence makes its version the likely reason.
	if _, err := h.nodes.callRPC(t.Context(), id, collab.Method, nil, 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "没有回应") || !strings.Contains(err.Error(), "版本太旧，更新后再试") {
		t.Errorf("no answer to a later request: %v", err)
	}
	if _, err := h.nodes.callRPC(t.Context(), id, protocol.MethodNodeFSRead, nil, 50*time.Millisecond); err == nil || strings.Contains(err.Error(), "版本") {
		t.Errorf("no answer to a request every device knows: %v", err)
	}
}

func TestDeviceVersionIsKeptWhileOfflineAndClearedByAnOldProgram(t *testing.T) {
	h := newTestHub(t)
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	d, err := node.NewDaemon(ctx, node.DaemonConfig{NodeID: string(id), NodeName: "Studio", NodeDir: t.TempDir(), HubWSURL: url, BearerToken: token})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = d.Run(ctx) }()
	connected, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := d.WaitConnected(connected); err != nil {
		t.Fatal(err)
	}

	row := deviceInList(t, h, id)
	if row.Version != version.Version || row.Commit != version.Commit {
		t.Fatalf("the device runs %s %s, the page shows %+v", version.Version, version.Commit, row)
	}
	var status struct {
		Version struct{ Version, Commit string } `json:"version"`
	}
	if err := json.Unmarshal(webCall(t, h, http.MethodGet, "/api/v1/status", nil, nil).Body.Bytes(), &status); err != nil || status.Version.Version != row.Version || status.Version.Commit != row.Commit {
		t.Fatalf("the same build differs from Alex itself: %+v %+v %v", status, row, err)
	}

	// It says that a turn there can have less rights than the last one.
	if !setsRights(h, domain.Session{NodeID: id, Harness: domain.HarnessCodex, PermissionMode: domain.PermPlan}, false) {
		t.Error("a reminder would lose the conversation on this device")
	}

	// A device that is one step behind the Hub refuses at once.
	started := time.Now()
	_, err = h.nodes.callRPC(ctx, id, "hub.added_next_year", nil, 20*time.Second)
	if err == nil || !strings.Contains(err.Error(), "版本太旧，更新后再试") || time.Since(started) > 3*time.Second {
		t.Fatalf("after %s: %v", time.Since(started), err)
	}

	stop()
	_ = d.Close(context.Background())
	for end := time.Now().Add(5 * time.Second); deviceInList(t, h, id).Status != "offline"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the device never went offline")
		}
	}
	if gone := deviceInList(t, h, id); gone.Version != row.Version || gone.Commit != row.Commit {
		t.Fatalf("an offline device lost its last known version: %+v", gone)
	}

	oldDevice(t, url, string(id), token, nil)
	if back := deviceInList(t, h, id); back.Version != "" || back.Commit != "" {
		t.Fatalf("an old program still shows the newer version: %+v", back)
	}
}
