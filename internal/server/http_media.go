package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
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
	if isTruthyParam(r.URL.Query().Get("transcribe")) && att.Kind == domain.AttachmentKindAudio {
		if meta, tErr := s.engine.TranscribeArtifact(r.Context(), scope, spaceID, att.ArtifactID, att.DurationMS); tErr == nil {
			att.Transcript = &meta
			if meta.DurationMS > 0 && att.DurationMS == 0 {
				att.DurationMS = meta.DurationMS
			}
		}
	}
	if isTruthyParam(r.URL.Query().Get("process")) && att.Kind == domain.AttachmentKindVideo {
		att = s.engine.EnrichVideoAttachment(r.Context(), scope, spaceID, att)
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

type transcribeArtifactRequestDTO struct {
	SpaceID    string `json:"space_id,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

func (s *Server) handleTranscribeArtifact(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	artID := strings.TrimSpace(r.PathValue("id"))
	var req transcribeArtifactRequestDTO
	if r.Body != nil && r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	spaceID := strings.TrimSpace(req.SpaceID)
	if spaceID == "" {
		spaceID = strings.TrimSpace(r.URL.Query().Get("space_id"))
	}
	meta, err := s.engine.TranscribeArtifact(r.Context(), scope, spaceID, artID, req.DurationMS)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleRetryTurnAttachmentTranscribe(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	turnID := strings.TrimSpace(r.PathValue("id"))
	artID := strings.TrimSpace(r.PathValue("artifact_id"))
	updated, err := s.engine.RetryTurnAttachmentTranscribe(r.Context(), scope, turnID, artID)
	if err != nil {
		writeTopologyErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toTurnDTO(updated))
}

type mediaSettingsDTO struct {
	MaxFileBytes      int64  `json:"max_file_bytes"`
	MaxVideoBytes     int64  `json:"max_video_bytes"`
	MaxAttachments    int    `json:"max_attachments"`
	MaxVideoKeyframes int    `json:"max_video_keyframes"`
	STTEnabled        bool   `json:"stt_enabled"`
	STTBaseURL        string `json:"stt_base_url"`
	STTModel          string `json:"stt_model"`
	STTLanguage       string `json:"stt_language"`
	STTTimeoutMS      int    `json:"stt_timeout_ms"`
	STTMaxDurationSec int    `json:"stt_max_duration_sec"`
	STTKeyConfigured  bool   `json:"stt_key_configured"`
	FFmpegAvailable   bool   `json:"ffmpeg_available"`
	FFprobeAvailable  bool   `json:"ffprobe_available"`
}

type updateMediaSettingsRequestDTO struct {
	MaxFileBytes      *int64  `json:"max_file_bytes,omitempty"`
	MaxVideoBytes     *int64  `json:"max_video_bytes,omitempty"`
	MaxAttachments    *int    `json:"max_attachments,omitempty"`
	MaxVideoKeyframes *int    `json:"max_video_keyframes,omitempty"`
	STTEnabled        *bool   `json:"stt_enabled,omitempty"`
	STTBaseURL        *string `json:"stt_base_url,omitempty"`
	STTModel          *string `json:"stt_model,omitempty"`
	STTLanguage       *string `json:"stt_language,omitempty"`
	STTTimeoutMS      *int    `json:"stt_timeout_ms,omitempty"`
	STTMaxDurationSec *int    `json:"stt_max_duration_sec,omitempty"`
	STTAPIKey         *string `json:"stt_api_key,omitempty"`
	ClearSTTAPIKey    bool    `json:"clear_stt_api_key,omitempty"`
}

func (s *Server) buildMediaSettingsDTO(r *http.Request, scope domain.AuthScope) mediaSettingsDTO {
	cfg := s.engine.MediaConfig()
	tools := engine.DetectMediaTools()
	return mediaSettingsDTO{
		MaxFileBytes:      cfg.EffectiveMaxFileBytes(),
		MaxVideoBytes:     cfg.EffectiveMaxVideoBytes(),
		MaxAttachments:    cfg.EffectiveMaxAttachments(),
		MaxVideoKeyframes: cfg.EffectiveMaxVideoKeyframes(),
		STTEnabled:        cfg.STT.Enabled,
		STTBaseURL:        cfg.STT.BaseURL,
		STTModel:          cfg.STT.Model,
		STTLanguage:       cfg.STT.Language,
		STTTimeoutMS:      int(cfg.STT.EffectiveTimeout().Milliseconds()),
		STTMaxDurationSec: cfg.STT.EffectiveMaxDurationSec(),
		STTKeyConfigured:  s.engine.HasSTTAPIKey(r.Context(), scope),
		FFmpegAvailable:   tools.FFmpegAvailable,
		FFprobeAvailable:  tools.FFprobeAvailable,
	}
}

func (s *Server) handleGetMediaSettings(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	writeJSON(w, http.StatusOK, s.buildMediaSettingsDTO(r, scope))
}

func (s *Server) handleUpdateMediaSettings(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	var req updateMediaSettingsRequestDTO
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	cfg := s.engine.MediaConfig()
	if req.MaxFileBytes != nil {
		if *req.MaxFileBytes < 1<<20 || *req.MaxFileBytes > 256<<20 {
			writeJSONError(w, http.StatusBadRequest, "max_file_bytes must be between 1 MiB and 256 MiB")
			return
		}
		cfg.MaxFileBytes = *req.MaxFileBytes
	}
	if req.MaxVideoBytes != nil {
		if *req.MaxVideoBytes < 1<<20 || *req.MaxVideoBytes > 512<<20 {
			writeJSONError(w, http.StatusBadRequest, "max_video_bytes must be between 1 MiB and 512 MiB")
			return
		}
		cfg.MaxVideoBytes = *req.MaxVideoBytes
	}
	if req.MaxAttachments != nil {
		if *req.MaxAttachments < 1 || *req.MaxAttachments > 30 {
			writeJSONError(w, http.StatusBadRequest, "max_attachments must be between 1 and 30")
			return
		}
		cfg.MaxAttachments = *req.MaxAttachments
	}
	if req.MaxVideoKeyframes != nil {
		if *req.MaxVideoKeyframes < 1 || *req.MaxVideoKeyframes > 16 {
			writeJSONError(w, http.StatusBadRequest, "max_video_keyframes must be between 1 and 16")
			return
		}
		cfg.MaxVideoKeyframes = *req.MaxVideoKeyframes
	}
	if req.STTEnabled != nil {
		cfg.STT.Enabled = *req.STTEnabled
	}
	if req.STTBaseURL != nil {
		clean := strings.TrimRight(strings.TrimSpace(*req.STTBaseURL), "/")
		if clean != "" {
			if err := validateHTTPURL(clean); err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid stt_base_url: "+err.Error())
				return
			}
		}
		cfg.STT.BaseURL = clean
	}
	if req.STTModel != nil {
		cfg.STT.Model = strings.TrimSpace(*req.STTModel)
	}
	if req.STTLanguage != nil {
		cfg.STT.Language = strings.TrimSpace(*req.STTLanguage)
	}
	if req.STTTimeoutMS != nil {
		if *req.STTTimeoutMS < 2000 || *req.STTTimeoutMS > 180000 {
			writeJSONError(w, http.StatusBadRequest, "stt_timeout_ms must be between 2000 and 180000")
			return
		}
		cfg.STT.TimeoutMS = *req.STTTimeoutMS
	}
	if req.STTMaxDurationSec != nil {
		if *req.STTMaxDurationSec < 10 || *req.STTMaxDurationSec > 3600 {
			writeJSONError(w, http.StatusBadRequest, "stt_max_duration_sec must be between 10 and 3600")
			return
		}
		cfg.STT.MaxDurationSec = *req.STTMaxDurationSec
	}
	if s.secrets != nil {
		if req.ClearSTTAPIKey {
			if dErr := s.secrets.DeleteSecret(r.Context(), scope, engine.TriageSecretSpace, engine.SecretNameSTTAPIKey); dErr != nil && !errors.Is(dErr, domain.ErrNotFound) {
				writeJSONError(w, http.StatusInternalServerError, "clear stt api key failed")
				return
			}
		} else if req.STTAPIKey != nil && strings.TrimSpace(*req.STTAPIKey) != "" {
			if err := s.secrets.PutSecret(r.Context(), scope, engine.TriageSecretSpace, engine.SecretNameSTTAPIKey, "OpenAI-compatible STT API Key", []byte(strings.TrimSpace(*req.STTAPIKey))); err != nil {
				writeJSONError(w, http.StatusInternalServerError, "store stt api key failed")
				return
			}
		}
	}
	if s.settingsPersister != nil {
		if err := s.settingsPersister.SaveMediaConfig(cfg); err != nil {
			writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("persist media config: %v", err))
			return
		}
	}
	s.engine.SetMediaConfig(cfg)
	writeJSON(w, http.StatusOK, s.buildMediaSettingsDTO(r, scope))
}

func (s *Server) handleTestMediaSettings(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	writeJSON(w, http.StatusOK, s.engine.TestSTTBackend(r.Context(), scope))
}

func isTruthyParam(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}
