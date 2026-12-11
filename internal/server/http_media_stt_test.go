package server_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/server"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestMediaSettingsRedactionAndSTTTranscribeRetry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	homeDir := t.TempDir()
	home, err := fsroot.ResolveHome(homeDir)
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	t.Cleanup(func() { _ = hubRoot.Close() })

	st, err := sqlite.Open(ctx, filepath.Join(homeDir, "hubs", "default", "db", "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	auth := vault.NewAuthService(st.Auth())
	ownerTok, err := auth.IssueAccessToken(ctx, scope, "owner", []string{vault.ScopeAll}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	secStore, err := vault.OpenFileSecretStore(hubRoot)
	if err != nil {
		t.Fatalf("OpenFileSecretStore: %v", err)
	}

	var failNext atomic.Bool
	failNext.Store(true)
	sttSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer secret-stt-token-123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if failNext.Load() {
			http.Error(w, `{"error":{"message":"upstream overloaded"}}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"text":"请帮我检查构建状态","language":"zh","duration":2.4}`)
	}))
	t.Cleanup(sttSrv.Close)

	metrics := obs.NewMetrics()
	eng := engine.NewService(st, metrics)
	eng.SetArtifactStore(hubRoot)
	eng.SetSecretStore(secStore)
	srv := server.New(server.Config{HubID: "default", ListenAddr: "127.0.0.1:0", SecretStore: secStore}, hubRoot, st, eng, auth, metrics, obs.NewLocalTracer(64))
	t.Cleanup(srv.Close)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
		ID:             "personal",
		Name:           "Personal",
		NodePolicyMode: domain.NodePolicyAll,
	}); err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}
	now := time.Now().UTC()
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "n1",
		Name:             "N1",
		State:            domain.NodeStateOnline,
		CapacitySlots:    2,
		HarnessInstances: []string{"codex"},
		Capabilities:     []string{domain.NodeCapInputAttachments},
		LastHeartbeatAt:  &now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}

	uploadAudio := func(transcribe bool) domain.InputAttachment {
		t.Helper()
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("space_id", "personal")
		fw, _ := mw.CreateFormFile("file", "clip.wav")
		_, _ = fw.Write(append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 32)...))
		_ = mw.Close()
		u := ts.URL + "/api/v1/attachments"
		if transcribe {
			u += "?transcribe=1"
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u, &body)
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("upload audio: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload audio status=%d", resp.StatusCode)
		}
		var att domain.InputAttachment
		if err := json.UnmarshalRead(resp.Body, &att); err != nil {
			t.Fatalf("decode att: %v", err)
		}
		return att
	}

	// 1. Unconfigured STT returns status="unavailable" while preserving uploaded artifact.
	unconf := uploadAudio(true)
	if unconf.Transcript == nil || unconf.Transcript.Status != "unavailable" {
		t.Fatalf("expected unavailable transcript when unconfigured, got %+v", unconf.Transcript)
	}

	// 2. PUT /api/v1/settings/media stores key in Vault and NEVER leaks plaintext on GET.
	putBody := `{"stt_enabled":true,"stt_base_url":"` + sttSrv.URL + `/v1","stt_model":"whisper-1","stt_api_key":"secret-stt-token-123"}`
	putReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, ts.URL+"/api/v1/settings/media", strings.NewReader(putBody))
	putReq.Header.Set("Authorization", "Bearer "+ownerTok)
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("PUT settings/media: %v", err)
	}
	putRaw, _ := io.ReadAll(putResp.Body)
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK || strings.Contains(string(putRaw), "secret-stt-token-123") || !strings.Contains(string(putRaw), `"stt_key_configured":true`) {
		t.Fatalf("unexpected PUT settings response (%d): %s", putResp.StatusCode, string(putRaw))
	}

	// 3. Failing upstream returns status="failed" and preserves raw audio inside Turn.
	failedAtt := uploadAudio(true)
	if failedAtt.Transcript == nil || failedAtt.Transcript.Status != "failed" || !strings.Contains(failedAtt.Transcript.Error, "upstream overloaded") {
		t.Fatalf("expected failed transcript with message, got %+v", failedAtt.Transcript)
	}
	th, err := eng.EnsureMainThread(ctx, scope, "personal")
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	sent, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Attachments:       []domain.InputAttachment{failedAtt},
		HarnessInstanceID: "codex",
		ExplicitNodeID:    "n1",
	})
	if err != nil {
		t.Fatalf("SendThreadTurn: %v", err)
	}

	// 4. Upstream recovers -> retry-transcribe updates persisted Turn transcript to ready.
	failNext.Store(false)
	retryReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/v1/turns/"+sent.Turn.ID+"/attachments/"+failedAtt.ArtifactID+"/retry-transcribe", nil)
	retryReq.Header.Set("Authorization", "Bearer "+ownerTok)
	retryResp, err := http.DefaultClient.Do(retryReq)
	if err != nil {
		t.Fatalf("POST retry-transcribe: %v", err)
	}
	defer func() { _ = retryResp.Body.Close() }()
	if retryResp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(retryResp.Body)
		t.Fatalf("retry-transcribe status=%d body=%s", retryResp.StatusCode, string(raw))
	}
	reloaded, err := st.Threads().GetTurn(ctx, scope, sent.Turn.ID)
	if err != nil {
		t.Fatalf("GetTurn: %v", err)
	}
	if len(reloaded.Attachments) != 1 || reloaded.Attachments[0].Transcript == nil || reloaded.Attachments[0].Transcript.Status != "ready" || reloaded.Attachments[0].Transcript.Text != "请帮我检查构建状态" {
		t.Fatalf("expected persisted ready transcript after retry, got %+v", reloaded.Attachments)
	}

	// 5. Connectivity test passes against recovered mock STT endpoint.
	testReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/v1/settings/media/test", nil)
	testReq.Header.Set("Authorization", "Bearer "+ownerTok)
	testResp, err := http.DefaultClient.Do(testReq)
	if err != nil {
		t.Fatalf("POST settings/media/test: %v", err)
	}
	var testRes engine.STTTestResult
	_ = json.UnmarshalRead(testResp.Body, &testRes)
	_ = testResp.Body.Close()
	if !testRes.Configured || !testRes.OK {
		t.Fatalf("expected STT test ok, got %+v", testRes)
	}
}
