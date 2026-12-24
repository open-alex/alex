package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/adapter"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hub"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/testprog"
)

func TestScenariosV03Eco(t *testing.T) {
	t.Run("G06_mission_three_failure_auto_pause", func(t *testing.T) {
		sb := NewSandbox(t, 2, false)
		ag, _, err := sb.Hub.EnsureDefaults(sb.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		m, _, err := sb.Store.CreateMission(sb.Ctx, domain.Mission{
			AgentID: ag.ID,
			Title:   "G06 Auto-Pause",
		}, "Verify 3-failure auto-pause", nil, nil, "owner")
		if err != nil {
			t.Fatal(err)
		}

		// A manual / non-mailbox turn on a mission thread must NOT affect G06 consecutive failures.
		manualRes, err := sb.Hub.Send(sb.Ctx, hub.SendRequest{
			Channel:        "cli",
			ExternalChatID: "manual-g06",
			MissionID:      m.ID,
			Harness:        domain.HarnessFake,
			Prompt:         "manual failure [FAKE:429]",
		})
		if err != nil {
			t.Fatalf("manual mission Send: %v", err)
		}
		sb.WaitThreadStatus(manualRes.ThreadID, "paused_quota")
		if fails, _ := sb.Store.GetMissionFailureCount(sb.Ctx, m.ID); fails != 0 {
			t.Fatalf("expected manual non-mailbox turn to leave failure count at 0, got %d", fails)
		}

		// Three consecutive mailbox-dispatched failures MUST auto-pause the mission.
		for i := 1; i <= 3; i++ {
			res, err := sb.Hub.InstructMission(sb.Ctx, m.ID, hub.MissionInstructRequest{
				Instruction: "fail attempt [FAKE:429]",
				Harness:     domain.HarnessFake,
				AuthorID:    "owner",
			})
			if err != nil {
				t.Fatalf("InstructMission %d: %v", i, err)
			}
			if res.SendResult == nil {
				t.Fatalf("expected dispatched SendResult on attempt %d, got %+v", i, res)
			}
			sb.WaitThreadStatus(res.SendResult.ThreadID, "paused_quota")
			// Wait for handleNodeEvent's post-UpdateThreadState onMissionTurnFinished callback to commit.
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				items, _ := sb.Store.ListMissionMailbox(sb.Ctx, m.ID)
				if len(items) == i && items[i-1].Status == "failed" {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		after, _, err := sb.Store.GetMission(sb.Ctx, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		if after.Status != hub.MissionPausedStatus {
			t.Fatalf("expected mission status=paused after 3 consecutive failures, got %s", after.Status)
		}

		// HTTP /instruct without resume=true must return 409 Conflict.
		h := sb.Hub.Handler()
		req409 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/missions/"+string(m.ID)+"/instruct", bytes.NewBufferString(`{"instruction":"still paused"}`))
		rec409 := httptest.NewRecorder()
		h.ServeHTTP(rec409, req409)
		if rec409.Code != http.StatusConflict {
			t.Fatalf("expected 409 Conflict while paused, got %d %s", rec409.Code, rec409.Body.String())
		}

		// The owner resumes it, which resets the counter and executes cleanly.
		reqOK := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/missions/"+string(m.ID)+"/instruct", bytes.NewBufferString(`{"instruction":"recover now","harness":"fake","resume":true}`))
		recOK := httptest.NewRecorder()
		h.ServeHTTP(recOK, AsOwner(reqOK))
		if recOK.Code != http.StatusOK {
			t.Fatalf("expected 200 OK on resume, got %d %s", recOK.Code, recOK.Body.String())
		}
		var out hub.MissionInstructResult
		if err := json.Unmarshal(recOK.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if !out.Dispatched || out.SendResult == nil {
			t.Fatalf("expected resumed instruction dispatched, got %+v", out)
		}
		sb.WaitThreadStatus(out.SendResult.ThreadID, "completed")
		if fails, _ := sb.Store.GetMissionFailureCount(sb.Ctx, m.ID); fails != 0 {
			t.Fatalf("expected failures reset to 0 after success, got %d", fails)
		}
	})

	t.Run("G22_pi_fallback_harness", func(t *testing.T) {
		const secret = "vault-only-pi-key-999"
		rRoot := repoRootDir(t)
		fixture := filepath.Join(rRoot, "tests", "fixtures", "replay", "pi", "turn_success.ndjson")
		envOut := filepath.Join(t.TempDir(), "env.txt")
		script := filepath.Join(t.TempDir(), "pi-driver.sh")
		body := "#!/bin/sh\nenv > '" + envOut + "'\ncat '" + fixture + "'\n"
		if err := testprog.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}

		pa := adapter.NewPiAdapter(script, "", adapter.PiProviderConfig{
			Provider:       "openai-compatible",
			BaseURL:        "https://provider.example/v1",
			Model:          "pi-model-replay",
			APIKeyVaultRef: "pi_provider_key",
		}, func(_ context.Context, ref string) (string, error) {
			if ref == "pi_provider_key" {
				return secret, nil
			}
			return "", os.ErrNotExist
		})
		if err := pa.StartOrResume(t.Context(), protocol.AdapterStartRequest{
			SessionID:  "ses_g22_pi",
			Harness:    adapter.HarnessPi,
			CWD:        t.TempDir(),
			CleanEnv:   []string{"PATH=/usr/bin:/bin", "OPENAI_API_KEY=" + secret},
			UserPrompt: "run tool check",
		}); err != nil {
			t.Fatal(err)
		}
		var sawTool, sawUsage, sawDone bool
		for !sawDone {
			select {
			case ev := <-pa.Events():
				if ev.Kind == "tool_started" && ev.ToolName == "read_file" {
					sawTool = true
				}
				if ev.Kind == "usage" && ev.InputTokens == 110 {
					sawUsage = true
				}
				if ev.Kind == "completed" {
					sawDone = true
				}
				if ev.Kind == "error" {
					t.Fatalf("unexpected pi error: %s %s", ev.ErrorClass, ev.ErrorMessage)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timeout waiting for pi events")
			}
		}
		if !sawTool || !sawUsage {
			t.Fatalf("expected tool_call and usage events from pi: tool=%v usage=%v", sawTool, sawUsage)
		}
		rawEnv, _ := os.ReadFile(envOut)
		if strings.Contains(string(rawEnv), secret) || strings.Contains(string(rawEnv), "OPENAI_API_KEY=") {
			t.Fatalf("Vault secret leaked into pi subprocess env: %s", string(rawEnv))
		}
	})

	t.Run("G34_node_plugin_isolation_and_sign_in", func(t *testing.T) {
		nodeHome := t.TempDir()
		pm, err := node.NewPluginManager(nodeHome)
		if err != nil {
			t.Fatal(err)
		}
		// Valid plugin installs strictly under <nodeHome>/plugins/<id>@<version>.
		m, err := pm.Install(node.PluginManifest{
			ID:      "safe-helper",
			Name:    "Safe Helper",
			Version: "1.0.0",
		}, map[string][]byte{"index.js": []byte("export default 1;")})
		if err != nil {
			t.Fatalf("Install safe plugin: %v", err)
		}
		if !strings.HasPrefix(m.InstallDir, pm.Root()+string(filepath.Separator)) {
			t.Fatalf("plugin escaped isolated root: dir=%q root=%q", m.InstallDir, pm.Root())
		}
		// Traversal / escape attempts MUST fail.
		if _, err := pm.Install(node.PluginManifest{ID: "../evil", Version: "1.0.0"}, map[string][]byte{"a": []byte("x")}); err == nil {
			t.Fatal("expected traversal plugin id rejected")
		}
		if _, err := pm.Install(node.PluginManifest{ID: "bad-path", Version: "1.0.0"}, map[string][]byte{"../../escape.txt": []byte("x")}); err == nil {
			t.Fatal("expected traversal bundle file rejected")
		}
		outsideFile := filepath.Join(nodeHome, "secret.txt")
		_ = os.WriteFile(outsideFile, []byte("top-secret"), 0o600)
		_ = os.Symlink(outsideFile, filepath.Join(m.InstallDir, "leak.txt"))
		if _, err := pm.ReadFile("safe-helper", "1.0.0", "leak.txt"); err == nil {
			t.Fatal("expected symlink escape read rejected")
		}

		// Only the owner says who may sign in. An identity nobody registered gets nothing.
		handler := NewSandbox(t, 2, false).Hub.Handler()
		for _, c := range []struct {
			as, body string
			code     int
		}{
			{"", `{"id":"collab_alice","role":"collaborator"}`, http.StatusOK},
			{"collab_alice", `{"id":"collab_alice","role":"owner"}`, http.StatusForbidden},
			{"ghost", `{"id":"ghost","role":"owner"}`, http.StatusForbidden},
		} {
			r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/principals", bytes.NewBufferString(c.body))
			if c.as != "" {
				r.Header.Set("X-Alex-Principal", c.as)
			}
			w := httptest.NewRecorder()
			if c.as == "" {
				r = AsOwner(r)
			}
			handler.ServeHTTP(w, r)
			if w.Code != c.code {
				t.Fatalf("%q registering %s got %d, want %d: %s", c.as, c.body, w.Code, c.code, w.Body)
			}
		}
	})
}
