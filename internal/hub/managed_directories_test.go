package hub

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

// Exercise an actual managed checkout and a second repository on the same
// daemon. Only the four native programs are stand-ins. Leave a restricted
// turn running while the owner works elsewhere over the private web entry.
func TestManagedCheckoutAndAnotherRepository(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	s := newHostedSite(t)
	s.leave()
	h := s.hub.Load()
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	there := &hostedSite{resumeSite: s.resumeSite, repo: other}
	there.git("init", "-q", "-b", "main")
	there.git("-c", "user.name=qa", "-c", "user.email=qa@local", "commit", "--allow-empty", "-qm", "start")
	nodeDir := filepath.Join(s.dir, "node")
	file := filepath.Join(nodeDir, "workspace-grant.json")
	var grant protocol.WorkspaceGrant
	if err = json.Unmarshal(must(os.ReadFile(file)), &grant); err != nil {
		t.Fatal(err)
	}
	setGrant := func(on bool) {
		t.Helper()
		grant.FullAccess = on
		if err := os.WriteFile(file, must(json.Marshal(grant)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	show := func(dirs ...string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(nodeDir, "project-roots.json"), must(json.Marshal(dirs)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	setGrant(true)
	show(s.repo, other)
	const probe = `dir=$(dirname "$0")
name=$(basename "$0")
case " $* " in *" --no-session-persistence "*) echo '{"type":"result","result":"{}"}'; exit 0;; esac
case "$(pwd -P)" in */node/worktrees/*) printf 'in a copy only\n' > branch.md ;; esac
if [ "$(pwd -P)" = "CHECKOUT" ]; then
	case " $* " in *" --restricted "*) : > "$dir/held" ;; *) exit 9 ;; esac
	n=0; while [ -f "$dir/slow" ] && [ $((n+=1)) -lt 2000 ]; do sleep .05; done
elif [ "$(pwd -P)" = "ELSEWHERE" ]; then
	printf '%s\n' "$*" > "$dir/args-$name"
	if [ "$name" = claude ]; then
		printf 'from this turn\n' > change.md
	fi
fi
`
	for _, name := range []string{"claude", "codex", "agy", "pi"} {
		p := strings.NewReplacer("CHECKOUT", s.repo, "ELSEWHERE", other).Replace(probe)
		script := strings.Replace(standInCLI, "cd 'DIR'", p+"cd '"+s.dir+"'", 1)
		if name == "codex" {
			// The adapter requires the native server to confirm a full-access
			// sandbox before it sends a turn in that tier.
			script = strings.Replace(script, "given=$(field threadId)", `[ "$(field sandbox)" = danger-full-access ] || exit 10
			given=$(field threadId)`, 1)
			script = strings.Replace(script, `"approvalsReviewer":`, `"approvalPolicy":"never","sandbox":{"type":"dangerFullAccess"},"approvalsReviewer":`, 1)
		}
		if err = testprog.WriteFile(filepath.Join(s.dir, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	s.arrive()
	s.flag("slow", true)
	defer s.flag("slow", false)
	start := func(kind, dir, mode string) SendResult {
		t.Helper()
		return speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "核对当前目录", "node": "mac", "cwd": dir, "harness": kind, "permission_mode": mode}, viaDomain)
	}
	held := start("cc", s.repo, "auto")
	waitForCondition(t, 12*time.Second, func() bool { _, e := os.Stat(filepath.Join(s.dir, "held")); return e == nil }, "a restricted turn to run in the checkout")
	var changed SendResult
	for _, tc := range []struct{ kind, bin, arg string }{
		{"cc", "claude", "--permission-mode bypassPermissions"},
		{"agy", "agy", "--dangerously-skip-permissions"},
		{"pi", "pi", "--no-tools"},
		{"codex", "codex", "app-server"},
	} {
		res := start(tc.kind, other, "") // owner default, no per-turn override
		if res.Queued {
			t.Fatalf("%s queued behind work in another directory", tc.kind)
		}
		v := s.ends(res.ThreadID, domain.SessionCompleted, domain.SessionFailed)
		if v.Session.Status != domain.SessionCompleted || v.Session.CWD != other || v.Session.PermissionMode != domain.PermBypass || string(v.Session.Harness) != tc.kind {
			t.Fatalf("%s: %+v %s", tc.kind, v.Session, v.said())
		}
		args := string(must(os.ReadFile(filepath.Join(s.dir, "args-"+tc.bin))))
		if !strings.Contains(args, tc.arg) || strings.Contains(args, "--restricted") {
			t.Fatalf("%s: %s", tc.kind, args)
		}
		if tc.kind == "cc" {
			changed = res
		}
		if tc.kind == "codex" {
			told := string(must(os.ReadFile(filepath.Join(s.dir, "told"))))
			if !strings.Contains(told, `"type":"dangerFullAccess"`) || !strings.Contains(told, `"approvalPolicy":"never"`) {
				t.Fatal("Codex did not receive full access without approvals")
			}
		}
		next := speak(t, h, "/api/v1/chat/send", map[string]string{
			"thread_id": string(res.ThreadID), "node": "mac", "harness": tc.kind, "prompt": "继续核对",
		}, viaDomain)
		v = s.ends(next.ThreadID, domain.SessionCompleted, domain.SessionFailed)
		if next.ThreadID != res.ThreadID || v.Session.Status != domain.SessionCompleted || v.Session.PermissionMode != domain.PermBypass || v.Session.CWD != other {
			t.Fatalf("selected %s conversation lost its tier or directory: %+v", tc.kind, v.Session)
		}
		if h.AtRest(t.Context(), held.ThreadID) {
			t.Fatal("restricted turn did not remain in flight")
		}
	}
	s.flag("slow", false)
	s.ends(held.ThreadID, domain.SessionCompleted)
	if got := s.git("status", "--porcelain"); got != "" {
		t.Fatalf("other work touched the checkout: %s", got)
	}
	wantTier(t, h, held.ThreadID, "auto")
	wantTier(t, h, changed.ThreadID, "bypass")
	diff := func(ok bool) {
		t.Helper()
		w := webCall(t, h, http.MethodGet, "/api/v1/sessions/"+string(changed.SessionID)+"/worktree/diff", nil, viaDomain)
		if (w.Code == http.StatusOK) != ok || strings.Contains(w.Body.String(), "from this turn") != ok {
			t.Fatalf("show %t: %d %s", ok, w.Code, w.Body)
		}
	}
	diff(true)
	// Neither an eligible preview nor a full-access turn on another thread
	// changes the permission to undo or run in ordinary tiers.
	if w := webCall(t, h, http.MethodGet, "/api/v1/sessions/"+string(changed.SessionID)+"/undo", nil, viaDomain); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "超出该设备允许的目录范围") {
		t.Fatalf("undo: %d %s", w.Code, w.Body)
	}
	for _, mode := range []string{"auto", "default", "plan"} {
		res := start("cc", other, mode)
		v := s.ends(res.ThreadID, domain.SessionCompleted, domain.SessionFailed)
		if v.Session.Status != domain.SessionFailed || !strings.Contains(v.said(), "这个目录不在这台设备限定的范围里") {
			t.Errorf("%s crossed the grant: %s", mode, v.said())
		}
	}
	// On a local device a fallback to the Hub's own disk must not make
	// a denied diff visible again after the node withdraws permission.
	local := must(h.store.GetNode(t.Context(), "nod_mac"))
	local.Labels = map[string]string{"local": "true"}
	if err := h.store.UpsertNode(t.Context(), local); err != nil {
		t.Fatal(err)
	}
	res := webCall(t, h, http.MethodPost, "/api/v1/chat/send", map[string]any{"prompt": "在副本里核对", "harness": "cc", "cwd": other, "node": "mac", "permission_mode": "bypass", "write_intent": true}, viaDomain)
	var isolated SendResult
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &isolated) != nil {
		t.Fatalf("copy: %d %s", res.Code, res.Body)
	}
	if v := s.ends(isolated.ThreadID, domain.SessionCompleted, domain.SessionFailed); v.Session.Status != domain.SessionCompleted || v.Session.WorktreePath == "" {
		t.Fatalf("no copy: %+v %s", v.Session, v.said())
	}
	copyDiff := func(ok bool) {
		t.Helper()
		w := webCall(t, h, http.MethodGet, "/api/v1/sessions/"+string(isolated.SessionID)+"/worktree/diff", nil, viaDomain)
		if (w.Code == http.StatusOK) != ok || strings.Contains(w.Body.String(), "in a copy only") != ok {
			t.Fatalf("copy show %t: %d %s", ok, w.Code, w.Body)
		}
	}
	copyDiff(true)
	show(s.repo)
	diff(false)
	copyDiff(false)
	show(s.repo, other)
	s.leave()
	copyDiff(false)
	s.arrive()
	diff(true)
	s.leave()
	setGrant(false)
	s.arrive()
	diff(false)
	copyDiff(false)
	if w := webCall(t, h, http.MethodPost, "/api/v1/chat/send", map[string]any{"thread_id": changed.ThreadID, "prompt": "继续", "harness": "cc", "permission_mode": "bypass"}, viaDomain); w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "限定了目录") {
		t.Fatalf("revoked grant: %d %s", w.Code, w.Body)
	}
	// The inherited tier narrows, but the actual node still refuses the
	// old working directory outside the grant.
	next := speak(t, h, "/api/v1/chat/send", map[string]string{"thread_id": string(changed.ThreadID), "prompt": "继续", "harness": "cc"}, viaDomain)
	v := s.ends(next.ThreadID, domain.SessionFailed, domain.SessionCompleted)
	if v.Session.Status != domain.SessionFailed || v.Session.PermissionMode != domain.PermAuto || !strings.Contains(v.said(), "这个目录不在这台设备限定的范围里") {
		t.Fatalf("revoked directory: %s %s %s", v.Session.Status, v.Session.PermissionMode, v.said())
	}
	wantDirectoryNotice(t, h, changed.ThreadID)
}

// A saved capability can still be from a previous registration while
// the daemon reconnects. No old connection is given unrestricted work.
func TestOldManagedConnectionCannotUseSavedFullAccess(t *testing.T) {
	h := newTestHub(t)
	h.cfg.PrivateWeb = privateTestHub(t).cfg.PrivateWeb
	h.nodes.DisconnectNode("nod_test")
	d := newStopDevice(t, h, "limited", runs(domain.HarnessCC), func(d *stopDevice, _ *domain.Node) { d.grant, d.rights = true, true })
	n := must(h.store.GetNode(t.Context(), d.id))
	n.Harnesses[0].Capabilities["full_access"] = true
	if err := h.store.UpsertNode(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	w := webCall(t, h, http.MethodPost, "/api/v1/chat/send", map[string]any{"node_name": "limited", "harness": "cc", "prompt": "检查同机另一个目录", "permission_mode": "bypass"}, viaDomain)
	if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), "限定了目录") {
		t.Fatalf("cached grant led to %d: %s", w.Code, w.Body)
	}
	d.noMore(0)
	// An older registration can lack the managed marker entirely.
	h.nodes.mu.Lock()
	h.nodes.conns[d.id].managedCodex = false
	h.nodes.mu.Unlock()
	if h.acceptsFull(n, domain.HarnessCC, protocol.ByOwner) {
		t.Fatal("old registration trusted persisted permission")
	}
	if threadCount(t, h) != 0 {
		t.Fatal("a refused send opened a conversation")
	}
}

func TestManagedFullAccessRequiresTurnSupportAndMatchingExecutor(t *testing.T) {
	list := []domain.NodeHarness{{Harness: domain.HarnessCC, Capabilities: map[string]any{"full_access": true}}, {Harness: domain.HarnessCodex, Capabilities: map[string]any{"full_access": false}}}
	for _, tc := range []struct {
		version         int
		rights, allowed bool
	}{{0, false, false}, {1, true, false}, {2, false, false}, {2, true, true}} {
		c := &nodeConn{registered: true, managedCodex: true, managedVersion: tc.version, turnRights: tc.rights}
		c.noteFullAccess(list)
		if c.fullAccess[domain.HarnessCC] != tc.allowed || c.fullAccess[domain.HarnessCodex] || c.fullAccess[domain.HarnessAgy] {
			t.Fatalf("%+v: wrong abilities %v", tc, c.fullAccess)
		}
		c.noteFullAccess(nil)
		if c.fullAccess[domain.HarnessCC] {
			t.Fatal("kept a capability removed from the catalog")
		}
	}
}
