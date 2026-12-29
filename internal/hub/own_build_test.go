package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/version"
)

func runsBuild(t *testing.T, label, commit string) {
	t.Helper()
	v, c := version.Version, version.Commit
	t.Cleanup(func() { version.Version, version.Commit = v, c })
	version.Version, version.Commit = label, commit
}

func TestAlexKnowsSinceWhenItRunsThisBuild(t *testing.T) {
	h, _ := ownerDesk(t)
	first := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	starts := func(at time.Time, label, commit string) time.Time {
		t.Helper()
		runsBuild(t, label, commit)
		h.startedAt = at
		noteOwnBuild(t.Context(), h)
		return ownBuildSince(t.Context(), h)
	}
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	if !ownBuildSince(t.Context(), h).IsZero() {
		t.Fatal("known before it was put on record")
	}
	if got := starts(first, "3.0.7", a); !got.Equal(first) {
		t.Fatalf("a new build: %v", got)
	}
	if got := starts(first.Add(time.Hour), "3.0.7", a); !got.Equal(first) {
		t.Fatalf("the same one started again: %v", got)
	}
	if got := starts(first.Add(2*time.Hour), "3.0.8", b); !got.Equal(first.Add(2 * time.Hour)) {
		t.Fatalf("the next one: %v", got)
	}
	if got := starts(first.Add(3*time.Hour), "3.0.7", a); !got.Equal(first.Add(3 * time.Hour)) {
		t.Fatalf("back to the one before: %v", got)
	}
	if got := starts(first.Add(4*time.Hour), "3.0.0", noCommit); !got.IsZero() {
		t.Fatalf("a build that cannot be told from others: %v", got)
	}
	if got := starts(first.Add(5*time.Hour), "3.0.7", a); !got.Equal(first.Add(5 * time.Hour)) {
		t.Fatalf("after a build without a commit: %v", got)
	}
}

func TestAlexTellsItsOwnBuildAndThatOfEachDevice(t *testing.T) {
	commit := strings.Repeat("c", 40)
	runsBuild(t, "3.0.9", commit)
	h, mac := ownerDesk(t)
	newStopDevice(t, h, "旧笔记本")
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: "nod_new", Name: "新机器", Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	h.startedAt = time.Now().Add(-2 * time.Hour)
	noteOwnBuild(t.Context(), h)
	up := time.Now().Add(-5 * time.Hour).Truncate(time.Second)
	mac.send(protocol.WireMessage{ID: "again", Method: protocol.MethodNodeRegister}, protocol.NodeRegisterParams{
		ProtocolVersion: version.ProtocolVersion, NodeName: "mac", Version: "3.0.9", Commit: commit, StartedAt: up,
		Harnesses: []domain.NodeHarness{{Harness: domain.HarnessCC, Status: "ready"}}})
	waitForCondition(t, 3*time.Second, func() bool {
		s, err := h.store.GetNodeSince(t.Context(), mac.id)
		return err == nil && s.Program.Equal(up)
	}, "the start of the program")
	chat(t, h, "你现在是什么版本", map[string]string{"node": "mac", "harness": "cc"})
	out, refused := calls(t, h, mac.dispatched(1), "alex_device_list", nil)
	if refused != "" {
		t.Fatal(refused)
	}
	is := func(row any, key, want string) {
		t.Helper()
		if got := fmt.Sprint(row.(map[string]any)[key]); !strings.Contains(got, want) {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}
	is(out["alex"], "version", "3.0.9")
	is(out["alex"], "commit", commit)
	is(out["alex"], "in_use_since", "2 小时前")
	is(out["alex"], "started", "2 小时前")
	by := map[string]any{}
	for _, d := range out["devices"].([]any) {
		by[d.(map[string]any)["name"].(string)] = d
	}
	is(by["mac"], "commit", commit)
	is(by["mac"], "same_build_as_alex", "true")
	is(by["mac"], "program_started", "5 小时前")
	is(by["旧笔记本"], "same_build_as_alex", "没有上报")
	is(by["旧笔记本"], "program_started", "太旧")
	is(by["新机器"], "program_started", "还没连上过")

	var nodes struct {
		Nodes []struct {
			Name      string
			StartedAt *time.Time
		} `json:"nodes"`
	}
	if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/nodes", nil, nil).Body.Bytes(), &nodes); err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes.Nodes {
		if n.Name == "mac" && (n.StartedAt == nil || !n.StartedAt.Equal(up)) || n.Name != "mac" && n.StartedAt != nil {
			t.Errorf("%s: %v", n.Name, n.StartedAt)
		}
	}
	var status struct {
		Started time.Time `json:"started_at"`
		Since   time.Time `json:"version_since"`
	}
	if err := json.Unmarshal(webCall(t, h, "GET", "/api/v1/status", nil, nil).Body.Bytes(), &status); err != nil || !status.Started.Equal(h.startedAt) || !status.Since.Equal(h.startedAt) {
		t.Fatalf("%+v %v", status, err)
	}
}
