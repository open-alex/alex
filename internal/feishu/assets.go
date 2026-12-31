package feishu

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const defaultMaxAssetBytes = 32 << 20 // 32 MiB

var safeSegmentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// AssetStore manages cross-Node immutable binary assets with streaming writes,
// SHA-256 verification, hard byte limits, atomic rename, and HTTP Range serving.
type AssetStore struct {
	store    *store.Store
	baseDir  string
	MaxBytes int64
}

func NewAssetStore(st *store.Store, baseDir string, maxBytes int64) *AssetStore {
	if maxBytes <= 0 {
		maxBytes = defaultMaxAssetBytes
	}
	return &AssetStore{
		store:    st,
		baseDir:  filepath.Clean(baseDir),
		MaxBytes: maxBytes,
	}
}

func validateAssetID(id string) bool {
	return safeSegmentRe.MatchString(id) && !strings.Contains(id, "..")
}

func sanitizeAssetName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	base = strings.ReplaceAll(base, `"`, "")
	base = strings.ReplaceAll(base, "\n", "")
	base = strings.ReplaceAll(base, "\r", "")
	if base == "" || base == "." || base == "/" {
		return "asset.bin"
	}
	return base
}

// Store streams src to disk under baseDir/YYYY/MM/<asset_id> using atomic rename,
// enforcing maxBytes and recording metadata in SQLite `assets`.
func (a *AssetStore) Store(
	ctx context.Context,
	src io.Reader,
	name, contentType string,
	sessionID domain.SessionID,
	nodeID domain.NodeID,
	visibilityRank int,
) (domain.Asset, error) {
	if a.baseDir == "" {
		return domain.Asset{}, fmt.Errorf("asset baseDir required")
	}
	isCSV, err := csvAttachment(name, contentType)
	if err != nil {
		return domain.Asset{}, err
	}
	now := time.Now().UTC()
	id := domain.NewID("ast")
	relDir := filepath.Join(now.Format("2006"), now.Format("01"))
	fullDir := filepath.Join(a.baseDir, relDir)
	if err := os.MkdirAll(fullDir, 0o700); err != nil {
		return domain.Asset{}, fmt.Errorf("mkdir asset dir: %w", err)
	}
	tmp, err := os.CreateTemp(fullDir, ".alex-asset-*")
	if err != nil {
		return domain.Asset{}, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(src, a.MaxBytes+1)
	written, err := io.Copy(io.MultiWriter(tmp, hasher), limited)
	if err != nil {
		_ = tmp.Close()
		return domain.Asset{}, fmt.Errorf("stream asset: %w", err)
	}
	if written > a.MaxBytes {
		_ = tmp.Close()
		return domain.Asset{}, say.Errorf("文件超过 %d MB", a.MaxBytes>>20)
	}
	if isCSV {
		if err := checkCSV(io.NewSectionReader(tmp, 0, written)); err != nil {
			_ = tmp.Close()
			return domain.Asset{}, err
		}
		contentType = csvMediaType
		if strings.TrimSpace(name) == "" {
			name = "attachment.csv"
		}
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return domain.Asset{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return domain.Asset{}, err
	}
	if err := tmp.Close(); err != nil {
		return domain.Asset{}, err
	}

	relPath := filepath.Join(relDir, id)
	destPath := filepath.Join(a.baseDir, relPath)
	if err := os.Rename(tmpPath, destPath); err != nil {
		return domain.Asset{}, err
	}
	cleanup = false

	meta := domain.Asset{
		ID:             id,
		SessionID:      sessionID,
		NodeID:         nodeID,
		Name:           sanitizeAssetName(name),
		ContentType:    strings.TrimSpace(contentType),
		SizeBytes:      written,
		SHA256:         hex.EncodeToString(hasher.Sum(nil)),
		VisibilityRank: domain.NormalizeVisibilityRank(visibilityRank),
		StoragePath:    relPath,
		CreatedAt:      now,
	}
	if a.store != nil {
		meta, err = a.store.CreateAsset(ctx, meta)
		if err != nil {
			_ = os.Remove(destPath)
			return domain.Asset{}, err
		}
	}
	return meta, nil
}

// Open resolves and opens an asset file safely via os.Root, enforcing maxVisibilityRank.
func (a *AssetStore) Open(ctx context.Context, id string, maxVisibilityRank int) (domain.Asset, *os.File, error) {
	if !validateAssetID(id) {
		return domain.Asset{}, nil, fmt.Errorf("invalid asset id")
	}
	meta, err := a.store.GetAsset(ctx, id)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	if maxVisibilityRank < domain.VisibilityExternalSafe || maxVisibilityRank > domain.VisibilityPrivate {
		maxVisibilityRank = domain.VisibilityExternalSafe
	}
	if meta.VisibilityRank > maxVisibilityRank {
		return domain.Asset{}, nil, fmt.Errorf("asset %q exceeds visibility rank ceiling", id)
	}
	root, err := os.OpenRoot(a.baseDir)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.Clean(meta.StoragePath))
	if err != nil {
		return domain.Asset{}, nil, err
	}
	return meta, f, nil
}

// HandleUpload handles POST /api/v1/assets (raw body or multipart "file").
func (a *AssetStore) HandleUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var (
		src         io.Reader = r.Body
		name                  = r.Header.Get("X-Alex-Asset-Name")
		contentType           = r.Header.Get("Content-Type")
	)
	if strings.HasPrefix(contentType, "multipart/form-data") {
		if err := r.ParseMultipartForm(a.MaxBytes); err != nil {
			http.Error(w, "invalid multipart upload: "+err.Error(), http.StatusBadRequest)
			return
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "missing multipart field 'file'", http.StatusBadRequest)
			return
		}
		defer func() { _ = f.Close() }()
		src = f
		if name == "" {
			name = hdr.Filename
		}
		contentType = hdr.Header.Get("Content-Type")
	}
	vis := domain.VisibilityPrivate
	if rawVis := strings.TrimSpace(r.Header.Get("X-Alex-Visibility-Rank")); rawVis != "" {
		if v, err := strconv.Atoi(rawVis); err == nil {
			vis = domain.NormalizeVisibilityRank(v)
		}
	}
	meta, err := a.Store(
		r.Context(),
		src,
		name,
		contentType,
		domain.SessionID(strings.TrimSpace(r.Header.Get("X-Alex-Session-ID"))),
		domain.NodeID(strings.TrimSpace(r.Header.Get("X-Alex-Node-ID"))),
		vis,
	)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errCSVFormat) {
			status = http.StatusBadRequest
		} else if say.Ours(err) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(meta)
}

// HandleDownload handles GET /api/v1/assets/{id} and GET /api/v1/assets/{id}/meta.
func (a *AssetStore) HandleDownload(w http.ResponseWriter, r *http.Request, maxVisibilityRank int) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/assets/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || !validateAssetID(parts[0]) {
		http.Error(w, "invalid asset id", http.StatusBadRequest)
		return
	}
	assetID := parts[0]
	if len(parts) == 2 && parts[1] == "meta" {
		meta, err := a.store.GetAsset(r.Context(), assetID)
		if err != nil {
			http.Error(w, "asset not found", http.StatusNotFound)
			return
		}
		if meta.VisibilityRank > maxVisibilityRank {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(meta)
		return
	}
	if len(parts) != 1 {
		http.NotFound(w, r)
		return
	}
	meta, f, err := a.Open(r.Context(), assetID, maxVisibilityRank)
	if err != nil {
		if strings.Contains(err.Error(), "visibility rank") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		http.Error(w, "asset not found", http.StatusNotFound)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", meta.ContentType)
	safeName := sanitizeAssetName(meta.Name)
	if r.URL.Query().Get("inline") == "1" && isSafeInlineMediaType(meta.ContentType) {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s"`, safeName))
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	} else {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%s"`, meta.SHA256))
	http.ServeContent(w, r, safeName, meta.CreatedAt, f)
}

// isSafeInlineMediaType returns true ONLY for raster images, audio, video, and PDF.
// SVG, HTML, XHTML, XML, and scripts are explicitly NEVER allowed inline.
func isSafeInlineMediaType(raw string) bool {
	mime := strings.ToLower(strings.TrimSpace(strings.Split(raw, ";")[0]))
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "application/pdf":
		return true
	case "image/svg+xml":
		return false
	}
	if strings.HasPrefix(mime, "audio/") || strings.HasPrefix(mime, "video/") {
		return true
	}
	return false
}
