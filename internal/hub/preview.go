package hub

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

// PreviewCSP locks published /p/{id} assets into an opaque null origin (sandbox without allow-same-origin)
// with no network/form/frame access back to Hub management endpoints (G33).
const PreviewCSP = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'; sandbox allow-scripts"

// PreviewAsset represents a published HTML/SVG/text artifact served under /p/{id}.
type PreviewAsset struct {
	ID          string    `json:"id"`
	Title       string    `json:"title,omitempty"`
	ContentType string    `json:"content_type"`
	Body        []byte    `json:"-"`
	SizeBytes   int       `json:"size_bytes"`
	CreatedAt   time.Time `json:"created_at"`
}

type previewStore struct {
	mu      sync.RWMutex
	assets  map[string]PreviewAsset
	baseURL string // optional dedicated preview Origin (e.g. http://127.0.0.1:18421)
}

func newPreviewStore() *previewStore {
	return &previewStore{assets: make(map[string]PreviewAsset)}
}

// SetPreviewOrigin configures a dedicated external Origin (scheme://host[:port]) for /p/{id}.
// When set, requests to /p/{id} on the Hub management listener redirect to this distinct Origin.
func (h *Hub) SetPreviewOrigin(rawURL string) error {
	trimmed := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmed != "" {
		u, err := url.Parse(trimmed)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("invalid preview origin %q", rawURL)
		}
		trimmed = u.Scheme + "://" + u.Host
	}
	h.ensurePreviews().mu.Lock()
	h.previews.baseURL = trimmed
	h.previews.mu.Unlock()
	return nil
}

// PreviewOrigin returns the configured dedicated preview Origin, if any.
func (h *Hub) PreviewOrigin() string {
	ps := h.ensurePreviews()
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.baseURL
}

func (h *Hub) ensurePreviews() *previewStore {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.previews == nil {
		h.previews = newPreviewStore()
	}
	return h.previews
}

// RegisterPreview stores an artifact to be rendered safely under /p/{id}.
func (h *Hub) RegisterPreview(title, contentType string, body []byte) PreviewAsset {
	ct := strings.TrimSpace(contentType)
	if ct == "" {
		ct = "text/html; charset=utf-8"
	}
	asset := PreviewAsset{
		ID:          domain.NewID("prv"),
		Title:       strings.TrimSpace(title),
		ContentType: ct,
		Body:        append([]byte(nil), body...),
		SizeBytes:   len(body),
		CreatedAt:   h.now(),
	}
	ps := h.ensurePreviews()
	ps.mu.Lock()
	ps.assets[asset.ID] = asset
	ps.mu.Unlock()
	return asset
}

// GetPreview looks up a published preview asset by ID.
func (h *Hub) GetPreview(id string) (PreviewAsset, bool) {
	ps := h.ensurePreviews()
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	a, ok := ps.assets[id]
	return a, ok
}

// PreviewURL returns the full preview URL using PreviewOrigin when configured, else /p/{id}.
func (h *Hub) PreviewURL(id string) string {
	if base := h.PreviewOrigin(); base != "" {
		return base + "/p/" + id
	}
	return "/p/" + id
}

// PreviewHandler returns an http.Handler suitable for mounting on a dedicated isolated Origin listener.
func (h *Hub) PreviewHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.servePreview(w, r, false)
	})
}

func (h *Hub) servePreview(w http.ResponseWriter, r *http.Request, redirectToDedicated bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/p/")
	id = strings.Trim(id, "/")
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}

	if redirectToDedicated {
		if base := h.PreviewOrigin(); base != "" {
			if pu, err := url.Parse(base); err == nil && !strings.EqualFold(r.Host, pu.Host) {
				http.Redirect(w, r, base+"/p/"+id, http.StatusTemporaryRedirect)
				return
			}
		}
	}

	asset, ok := h.GetPreview(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("Content-Security-Policy", PreviewCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Alex-Preview-Isolated", "true")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(asset.Body)
	}
}
