package server

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/vault"
)

const inlineMediaCSP = "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'none'; script-src 'none'"

// handleUploadAttachment ingests a multipart or raw-body inbound attachment (Web composer or channel
// bridge), sniffs MIME magic bytes server-side, assigns a 24h draft expiry until attached to a Turn
// or Inbox item, and returns the canonical InputAttachment descriptor.
func (s *Server) handleUploadAttachment(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	cfg := s.engine.MediaConfig()
	hardCap := max(cfg.EffectiveMaxFileBytes(), cfg.EffectiveMaxVideoBytes()) + (2 << 20)
	r.Body = http.MaxBytesReader(w, r.Body, hardCap)

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var (
		spaceID    string
		name       string
		declared   string
		origin     string
		sourceKey  string
		durationMS int64
		body       = r.Body
	)
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid multipart upload: "+err.Error())
			return
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "multipart field 'file' is required")
			return
		}
		defer func() { _ = file.Close() }() //nolint:errcheck // close multipart upload stream
		spaceID = strings.TrimSpace(r.FormValue("space_id"))
		name = strings.TrimSpace(r.FormValue("name"))
		if name == "" && hdr != nil {
			name = hdr.Filename
		}
		declared = strings.TrimSpace(r.FormValue("media_type"))
		if declared == "" && hdr != nil {
			declared = hdr.Header.Get("Content-Type")
		}
		origin = strings.TrimSpace(r.FormValue("origin"))
		sourceKey = strings.TrimSpace(r.FormValue("source_key"))
		if rawDur := strings.TrimSpace(r.FormValue("duration_ms")); rawDur != "" {
			if parsed, pErr := strconv.ParseInt(rawDur, 10, 64); pErr == nil && parsed > 0 {
				durationMS = parsed
			}
		}
		body = file
	} else {
		q := r.URL.Query()
		spaceID = strings.TrimSpace(q.Get("space_id"))
		name = strings.TrimSpace(q.Get("name"))
		declared = ct
		origin = strings.TrimSpace(q.Get("origin"))
		sourceKey = strings.TrimSpace(q.Get("source_key"))
		if rawDur := strings.TrimSpace(q.Get("duration_ms")); rawDur != "" {
			if parsed, pErr := strconv.ParseInt(rawDur, 10, 64); pErr == nil && parsed > 0 {
				durationMS = parsed
			}
		}
	}
	if spaceID == "" {
		spaceID = s.engine.ResolveDefaultSpaceID(r.Context(), scope)
	}
	att, err := s.engine.UploadInputAttachment(r.Context(), scope, spaceID, name, declared, origin, sourceKey, body, true)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	if durationMS > 0 && att.DurationMS == 0 {
		att.DurationMS = durationMS
	}
	writeJSON(w, http.StatusCreated, att)
}

// handleGetRunArtifact serves strictly the artifacts attached to {run_id}, authenticated using that
// run's ephemeral MCP bearer token so remote Nodes pull blobs without exposing any broader credential.
func (s *Server) handleGetRunArtifact(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "auth unavailable")
		return
	}
	rawTok := extractBearer(r.Header.Get("Authorization"))
	if rawTok == "" {
		writeJSONError(w, http.StatusUnauthorized, "bearer token required")
		return
	}
	rec, err := s.auth.AuthenticateBearerRecord(r.Context(), rawTok)
	if err != nil {
		s.metrics.SecurityDenials.WithLabelValues("run_artifact_auth").Inc()
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	runID := strings.TrimSpace(r.PathValue("run_id"))
	if rec.RunCapability == nil || !vault.IsEphemeralRunToken(rec.Name) || rec.RunCapability.RunID != runID {
		s.metrics.SecurityDenials.WithLabelValues("run_artifact_scope").Inc()
		writeJSONError(w, http.StatusForbidden, "token is not bound to this run")
		return
	}
	scope := domain.AuthScope{TenantID: rec.TenantID, UserID: rec.UserID}
	artID := strings.TrimSpace(r.PathValue("id"))
	art, f, info, err := s.engine.OpenRunArtifactStream(r.Context(), scope, runID, rec.RunCapability.SpaceID, artID)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	defer func() { _ = f.Close() }() //nolint:errcheck // close streamed artifact file
	safeName := strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(art.Name)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Artifact-SHA256", art.SHA256)
	w.Header().Set("Content-Disposition", `attachment; filename="`+safeName+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	http.ServeContent(w, r, safeName, art.CreatedAt, f)
}
