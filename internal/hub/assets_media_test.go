package hub

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

func TestAssetInlineMediaSafetyRangeAndNodeAuth(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	h.cfg.HomeDir = t.TempDir()
	h.assets = feishu.NewAssetStore(h.store, filepath.Join(h.cfg.HomeDir, "hub", "blobs", "assets"), 1024*1024)
	handler := h.Handler()

	tok := "alex_node_media_node_tok"
	if err := h.store.UpsertNode(ctx, domain.Node{
		ID:            "nod_mbp",
		Name:          "mbp",
		AuthTokenHash: store.HashToken(tok),
		Status:        domain.NodeOnline,
	}); err != nil {
		t.Fatal(err)
	}

	put := func(name, ct string, data []byte) domain.Asset {
		meta, err := h.assets.Store(ctx, bytes.NewReader(data), name, ct, "ses_m", "nod_mbp", domain.VisibilityPrivate)
		if err != nil {
			t.Fatal(err)
		}
		return meta
	}

	pngAsset := put("shot.png", "image/png", []byte("PNGDATA12345"))
	mp4Asset := put("clip.mp4", "video/mp4", []byte("0123456789ABCDEF"))
	svgAsset := put("evil.svg", "image/svg+xml", []byte("<svg onload=alert(1)/>"))
	htmlAsset := put("evil.html", "text/html; charset=utf-8", []byte("<script>alert(1)</script>"))

	// PNG inline allowed with sandbox CSP + nosniff.
	reqPNG := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/assets/"+pngAsset.ID+"?inline=1", nil)
	recPNG := httptest.NewRecorder()
	handler.ServeHTTP(recPNG, reqPNG)
	if recPNG.Code != http.StatusOK || !strings.HasPrefix(recPNG.Header().Get("Content-Disposition"), "inline;") {
		t.Fatalf("expected inline PNG, got %d disp=%q", recPNG.Code, recPNG.Header().Get("Content-Disposition"))
	}
	if recPNG.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(recPNG.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("missing security headers on inline PNG: %v", recPNG.Header())
	}

	// MP4 inline supports Range seeking (206).
	reqMP4 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/assets/"+mp4Asset.ID+"?inline=1", nil)
	reqMP4.Header.Set("Range", "bytes=0-3")
	recMP4 := httptest.NewRecorder()
	handler.ServeHTTP(recMP4, reqMP4)
	if recMP4.Code != http.StatusPartialContent || recMP4.Body.String() != "0123" || !strings.HasPrefix(recMP4.Header().Get("Content-Disposition"), "inline;") {
		t.Fatalf("expected 206 inline MP4, got %d body=%q disp=%q", recMP4.Code, recMP4.Body.String(), recMP4.Header().Get("Content-Disposition"))
	}

	// SVG and HTML MUST be forced to attachment even with ?inline=1.
	for _, a := range []domain.Asset{svgAsset, htmlAsset} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/assets/"+a.ID+"?inline=1", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment;") {
			t.Fatalf("dangerous MIME %s MUST be forced attachment, got %q", a.ContentType, rec.Header().Get("Content-Disposition"))
		}
	}

	// Authenticated remote Node fetch bypasses DNS-rebinding Host check cleanly.
	reqNode := httptest.NewRequest(http.MethodGet, "http://100.64.0.10:9740/api/v1/assets/"+pngAsset.ID, nil)
	reqNode.Host = "100.64.0.10:9740"
	reqNode.Header.Set("Authorization", "Bearer "+tok)
	reqNode.Header.Set("X-Alex-Node-Name", "mbp")
	recNode := httptest.NewRecorder()
	handler.ServeHTTP(recNode, reqNode)
	if recNode.Code != http.StatusOK || recNode.Body.String() != "PNGDATA12345" {
		t.Fatalf("expected valid node bearer asset download 200, got %d %q", recNode.Code, recNode.Body.String())
	}

	// Invalid bearer token MUST be rejected with 401.
	reqBad := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/v1/assets/"+pngAsset.ID, nil)
	reqBad.Header.Set("Authorization", "Bearer wrong_token")
	reqBad.Header.Set("X-Alex-Node-Name", "mbp")
	recBad := httptest.NewRecorder()
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad node bearer token, got %d", recBad.Code)
	}
}

func TestAssetTooBigIsSaidInPlainWords(t *testing.T) {
	h := newTestHub(t)
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 1<<20)
	rec := httptest.NewRecorder()
	h.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/v1/assets", bytes.NewReader(make([]byte, 1<<20+1))))
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusRequestEntityTooLarge || got != "文件超过 1 MB" {
		t.Fatalf("a file over the limit: %d %q", rec.Code, got)
	}
}
