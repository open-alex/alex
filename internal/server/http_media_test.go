package server_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	img.Set(0, 0, color.RGBA{R: 20, G: 120, B: 220, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestAttachmentUploadInlineSecurityRunScopeAndGC(t *testing.T) {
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
	userTok, err := auth.IssueAccessToken(ctx, scope, "test-owner", []string{vault.ScopeAll}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	metrics := obs.NewMetrics()
	now := time.Now().UTC()
	eng := engine.NewService(st, metrics)
	eng.SetArtifactStore(hubRoot)
	eng.SetClock(func() time.Time { return now })
	srv := server.New(server.Config{HubID: "default", ListenAddr: "127.0.0.1:0"}, hubRoot, st, eng, auth, metrics, obs.NewLocalTracer(64))
	t.Cleanup(srv.Close)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	for _, sp := range []string{"space-a", "space-b"} {
		if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
			ID:             sp,
			Name:           sp,
			NodePolicyMode: domain.NodePolicyAll,
		}); err != nil {
			t.Fatalf("CreateSpace(%s): %v", sp, err)
		}
	}

	upload := func(spaceID, filename string, data []byte) domain.InputAttachment {
		t.Helper()
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("space_id", spaceID)
		_ = mw.WriteField("origin", "web")
		fw, err := mw.CreateFormFile("file", filename)
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		_, _ = fw.Write(data)
		_ = mw.Close()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/v1/attachments", &body)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+userTok)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do upload: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload %s status=%d", filename, resp.StatusCode)
		}
		var att domain.InputAttachment
		if err := json.UnmarshalRead(resp.Body, &att); err != nil {
			t.Fatalf("decode attachment: %v", err)
		}
		return att
	}

	// 1. PNG serves inline with nosniff + strict CSP + decoded dimensions.
	pngAtt := upload("space-a", "demo.png", makeTestPNG(t))
	if pngAtt.Kind != domain.AttachmentKindImage || pngAtt.Width != 4 || pngAtt.Height != 3 {
		t.Fatalf("unexpected png metadata: %+v", pngAtt)
	}
	reqPNG, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/artifacts/"+pngAtt.ArtifactID+"?inline=1", nil)
	reqPNG.Header.Set("Authorization", "Bearer "+userTok)
	respPNG, err := http.DefaultClient.Do(reqPNG)
	if err != nil {
		t.Fatalf("GET png: %v", err)
	}
	_ = respPNG.Body.Close()
	if respPNG.StatusCode != http.StatusOK {
		t.Fatalf("GET png status=%d", respPNG.StatusCode)
	}
	if !strings.HasPrefix(respPNG.Header.Get("Content-Disposition"), "inline;") {
		t.Fatalf("expected inline disposition for png, got %q", respPNG.Header.Get("Content-Disposition"))
	}
	if respPNG.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(respPNG.Header.Get("Content-Security-Policy"), "script-src 'none'") {
		t.Fatalf("missing security headers: nosniff=%q csp=%q", respPNG.Header.Get("X-Content-Type-Options"), respPNG.Header.Get("Content-Security-Policy"))
	}

	// 2. Disguised SVG MUST be forced to attachment disposition even with ?inline=1.
	svgAtt := upload("space-a", "fake.png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	reqSVG, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/artifacts/"+svgAtt.ArtifactID+"?inline=1", nil)
	reqSVG.Header.Set("Authorization", "Bearer "+userTok)
	respSVG, err := http.DefaultClient.Do(reqSVG)
	if err != nil {
		t.Fatalf("GET svg: %v", err)
	}
	_ = respSVG.Body.Close()
	if !strings.HasPrefix(respSVG.Header.Get("Content-Disposition"), "attachment;") {
		t.Fatalf("expected attachment disposition for disguised svg, got %q", respSVG.Header.Get("Content-Disposition"))
	}

	// 3. Register a legacy online node without NodeCapInputAttachments -> rejected explicitly.
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "node-legacy",
		Name:             "Legacy",
		State:            domain.NodeStateOnline,
		CapacitySlots:    2,
		HarnessInstances: []string{"codex"},
		NodeCommit:       "4a22916",
		LastHeartbeatAt:  &now,
	}); err != nil {
		t.Fatalf("UpsertNode legacy: %v", err)
	}
	th, err := eng.EnsureMainThread(ctx, scope, "space-a")
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	if _, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Attachments:       []domain.InputAttachment{pngAtt},
		HarnessInstanceID: "codex",
		ExplicitNodeID:    "node-legacy",
	}); !errors.Is(err, domain.ErrNodeCapabilityUnsupported) {
		t.Fatalf("expected ErrNodeCapabilityUnsupported for legacy node, got %v", err)
	}

	// 4. Cross-space attachment is rejected even on a capable node.
	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "node-new",
		Name:             "Capable",
		State:            domain.NodeStateOnline,
		CapacitySlots:    2,
		HarnessInstances: []string{"codex"},
		Capabilities:     []string{domain.NodeCapInputAttachments},
		LastHeartbeatAt:  &now,
	}); err != nil {
		t.Fatalf("UpsertNode capable: %v", err)
	}
	otherAtt := upload("space-b", "other.png", makeTestPNG(t))
	if _, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Attachments:       []domain.InputAttachment{otherAtt},
		HarnessInstanceID: "codex",
		ExplicitNodeID:    "node-new",
	}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for cross-space attachment, got %v", err)
	}

	// 5. Capable node accepts empty-prompt attachment turn; ephemeral run token can read ONLY bound artifact.
	sent, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Attachments:       []domain.InputAttachment{pngAtt},
		HarnessInstanceID: "codex",
		ExplicitNodeID:    "node-new",
	})
	if err != nil {
		t.Fatalf("SendThreadTurn capable: %v", err)
	}
	if sent.Run == nil || len(sent.Turn.Attachments) != 1 {
		t.Fatalf("expected run + 1 turn attachment, got %+v", sent)
	}

	// Queuing a second attachment while run is active persists inbox attachments.
	queued, err := eng.SendThreadTurn(ctx, scope, th.ID, engine.SendThreadTurnInput{
		Prompt:      "补充文件",
		Attachments: []domain.InputAttachment{svgAtt},
	})
	if err != nil || !queued.Queued || queued.InboxItem == nil || len(queued.InboxItem.Attachments) != 1 {
		t.Fatalf("expected queued inbox item with attachment, got res=%+v err=%v", queued, err)
	}

	runTok, err := auth.CreateRunAccessToken(ctx, scope, domain.RunMCPCapability{
		RunID:      sent.Run.ID,
		SpaceID:    "space-a",
		Visibility: domain.VisibilityPrivate,
	}, time.Hour)
	if err != nil {
		t.Fatalf("CreateRunAccessToken: %v", err)
	}
	getRunArt := func(runID, artID string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/runs/"+runID+"/artifacts/"+artID, nil)
		req.Header.Set("Authorization", "Bearer "+runTok.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET run artifact: %v", err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := getRunArt(sent.Run.ID, pngAtt.ArtifactID); code != http.StatusOK {
		t.Fatalf("expected 200 for bound run artifact, got %d", code)
	}
	if code := getRunArt(sent.Run.ID, svgAtt.ArtifactID); code != http.StatusForbidden {
		t.Fatalf("expected 403 for unbound artifact on same space, got %d", code)
	}
	if code := getRunArt("run-other", pngAtt.ArtifactID); code != http.StatusForbidden {
		t.Fatalf("expected 403 for mismatched run_id, got %d", code)
	}

	// 6. Advance clock past draft TTL -> only unreferenced expired draft (otherAtt) is pruned.
	orphanAtt := upload("space-a", "orphan.txt", []byte("temporary draft"))
	now = now.Add(domain.DraftArtifactTTL + time.Minute)
	if removed := eng.PruneExpiredDraftArtifacts(ctx, 50); removed != 2 {
		t.Fatalf("expected 2 expired unreferenced drafts pruned (otherAtt + orphanAtt), got %d", removed)
	}
	if _, err := st.Artifacts().GetArtifact(ctx, scope, pngAtt.ArtifactID); err != nil {
		t.Fatalf("referenced turn artifact must remain after GC: %v", err)
	}
	if _, err := st.Artifacts().GetArtifact(ctx, scope, orphanAtt.ArtifactID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected orphan draft deleted, got %v", err)
	}
}
