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

		// Resume via HTTP with resume=true resets counter and executes cleanly.
		reqOK := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/missions/"+string(m.ID)+"/instruct", bytes.NewBufferString(`{"instruction":"recover now","harness":"fake","resume":true}`))
		recOK := httptest.NewRecorder()
		h.ServeHTTP(recOK, reqOK)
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

	t.Run("G33_preview_isolated_origin_and_csp", func(t *testing.T) {
		sb := NewSandbox(t, 2, false)
		handler := sb.Hub.Handler()

		// Register HTML preview via Hub API.
		regReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/previews", bytes.NewBufferString(`{"title":"report","content_type":"text/html; charset=utf-8","body":"<html><script>fetch('/api/v1/status')</script><h1>Preview</h1></html>"}`))
		regRec := httptest.NewRecorder()
		handler.ServeHTTP(regRec, regReq)
		if regRec.Code != http.StatusCreated {
			t.Fatalf("register preview failed: %d %s", regRec.Code, regRec.Body.String())
		}
		var regResp struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		}
		if err := json.Unmarshal(regRec.Body.Bytes(), &regResp); err != nil {
			t.Fatal(err)
		}

		// Serving on Hub listener enforces strict CSP sandbox WITHOUT allow-same-origin (opaque null origin).
		prevReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/p/"+regResp.ID, nil)
		prevRec := httptest.NewRecorder()
		handler.ServeHTTP(prevRec, prevReq)
		if prevRec.Code != http.StatusOK {
			t.Fatalf("GET /p/%s failed: %d", regResp.ID, prevRec.Code)
		}
		csp := prevRec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "sandbox allow-scripts") || strings.Contains(csp, "allow-same-origin") {
			t.Fatalf("CSP must force opaque null origin (no allow-same-origin), got %q", csp)
		}
		if !strings.Contains(csp, "connect-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") {
			t.Fatalf("CSP missing connect-src/frame-ancestors locks: %q", csp)
		}
		if prevRec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("missing nosniff header")
		}

		// Requests coming from opaque `Origin: null` (sandboxed preview) to Hub management API MUST be rejected.
		apiReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/status", nil)
		apiReq.Header.Set("Origin", "null")
		apiRec := httptest.NewRecorder()
		handler.ServeHTTP(apiRec, apiReq)
		if apiRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for Origin: null against /api/v1/status, got %d", apiRec.Code)
		}

		// When a dedicated PreviewOrigin is configured, Hub redirects /p/{id} to that separate Origin.
		previewSrv := httptest.NewServer(sb.Hub.PreviewHandler())
		defer previewSrv.Close()
		if err := sb.Hub.SetPreviewOrigin(previewSrv.URL); err != nil {
			t.Fatal(err)
		}
		redirReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/p/"+regResp.ID, nil)
		redirRec := httptest.NewRecorder()
		handler.ServeHTTP(redirRec, redirReq)
		if redirRec.Code != http.StatusTemporaryRedirect || redirRec.Header().Get("Location") != previewSrv.URL+"/p/"+regResp.ID {
			t.Fatalf("expected 307 redirect to %s/p/%s, got %d loc=%q", previewSrv.URL, regResp.ID, redirRec.Code, redirRec.Header().Get("Location"))
		}
	})

	t.Run("G34_node_plugin_isolation_and_multi_principal", func(t *testing.T) {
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

		// Hub Multi-Principal authorization checks.
		sb := NewSandbox(t, 2, false)
		handler := sb.Hub.Handler()

		// Register collaborator principal via Owner.
		prReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/principals", bytes.NewBufferString(`{"id":"collab_alice","role":"collaborator","allowed_plugins":["safe-helper"],"allowed_tools":["summarize"]}`))
		prRec := httptest.NewRecorder()
		handler.ServeHTTP(prRec, prReq)
		if prRec.Code != http.StatusOK {
			t.Fatalf("upsert principal failed: %d %s", prRec.Code, prRec.Body.String())
		}

		// Collaborator CANNOT install plugins (403).
		badInst := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/plugins/install", bytes.NewBufferString(`{"id":"admin-tool","version":"1.0.0","restricted":true}`))
		badInst.Header.Set("X-Alex-Principal", "collab_alice")
		badInstRec := httptest.NewRecorder()
		handler.ServeHTTP(badInstRec, badInst)
		if badInstRec.Code != http.StatusForbidden {
			t.Fatalf("expected collaborator install denied 403, got %d", badInstRec.Code)
		}

		// Owner installs both a restricted and non-restricted plugin.
		for _, body := range []string{
			`{"id":"admin-tool","version":"1.0.0","restricted":true}`,
			`{"id":"safe-helper","version":"1.0.0","restricted":false}`,
		} {
			r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/plugins/install", bytes.NewBufferString(body))
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("owner install failed: %d %s", w.Code, w.Body.String())
			}
		}

		// Collaborator denied restricted tool (403).
		denyReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/plugins/admin-tool/invoke", bytes.NewBufferString(`{"tool_name":"exec"}`))
		denyReq.Header.Set("X-Alex-Principal", "collab_alice")
		denyRec := httptest.NewRecorder()
		handler.ServeHTTP(denyRec, denyReq)
		if denyRec.Code != http.StatusForbidden {
			t.Fatalf("expected collaborator restricted invoke 403, got %d", denyRec.Code)
		}

		// Collaborator allowed explicitly permitted non-restricted tool (200).
		allowReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:9740/api/v1/plugins/safe-helper/invoke", bytes.NewBufferString(`{"tool_name":"summarize"}`))
		allowReq.Header.Set("X-Alex-Principal", "collab_alice")
		allowRec := httptest.NewRecorder()
		handler.ServeHTTP(allowRec, allowReq)
		if allowRec.Code != http.StatusOK {
			t.Fatalf("expected collaborator allowed invoke 200, got %d %s", allowRec.Code, allowRec.Body.String())
		}

		// Unknown principal fails closed (403).
		unkReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:9740/api/v1/plugins", nil)
		unkReq.Header.Set("X-Alex-Principal", "ghost")
		unkRec := httptest.NewRecorder()
		handler.ServeHTTP(unkRec, unkReq)
		if unkRec.Code != http.StatusForbidden {
			t.Fatalf("expected unknown principal 403, got %d", unkRec.Code)
		}
	})
}
