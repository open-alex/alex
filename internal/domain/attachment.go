package domain

import (
	"bytes"
	"encoding/json/v2"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// AttachmentKind classifies a normalized inbound human attachment across Web and IM channels.
type AttachmentKind string

// AttachmentKind values align with OpenAPI, storage snapshots, and Node staging metadata.
const (
	AttachmentKindImage   AttachmentKind = "image"
	AttachmentKindAudio   AttachmentKind = "audio"
	AttachmentKindVideo   AttachmentKind = "video"
	AttachmentKindFile    AttachmentKind = "file"
	AttachmentKindForward AttachmentKind = "forward"
)

const (
	// MaxAttachmentsPerMessage caps attachments attached to a single inbound turn.
	MaxAttachmentsPerMessage = 10
	// MaxTotalAttachmentBytes caps aggregate raw attachment bytes per single inbound turn (64 MiB).
	MaxTotalAttachmentBytes int64 = 64 * 1024 * 1024
	// DefaultMaxVideoArtifactBytes caps streaming video uploads when video ingestion is used (50 MiB).
	DefaultMaxVideoArtifactBytes int64 = 50 * 1024 * 1024
	// DraftArtifactTTL bounds retention of uploaded draft attachments never attached to a Turn/Inbox.
	DraftArtifactTTL = 24 * time.Hour
	// DefaultSTTTimeoutMS caps a single OpenAI-compatible audio transcription HTTP call.
	DefaultSTTTimeoutMS = 30000
	// DefaultSTTMaxDurationSec caps transcribed audio/video track length (10 minutes).
	DefaultSTTMaxDurationSec = 600
	// DefaultMaxVideoKeyframes limits derived JPEG storyboard frames extracted per video.
	DefaultMaxVideoKeyframes = 8
	// DefaultVideoAudioTranscribeMaxSec caps video audio-track extraction duration (5 minutes).
	DefaultVideoAudioTranscribeMaxSec = 300
)

// TranscriptMeta records asynchronous or ingest-time speech-to-text state attached to audio/video inputs.
type TranscriptMeta struct {
	Status     string `json:"status"` // "none" | "pending" | "ready" | "failed" | "unavailable"
	Text       string `json:"text,omitempty"`
	Language   string `json:"language,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	Model      string `json:"model,omitempty"`
	Error      string `json:"error,omitempty"`
}

// InputAttachment is the canonical metadata reference for one stored inbound attachment blob.
// Raw bytes always stay inside Hub Artifact blob storage and are never embedded into SQLite/protobuf.
type InputAttachment struct {
	ArtifactID       string          `json:"artifact_id"`
	Kind             AttachmentKind  `json:"kind"`
	Name             string          `json:"name"`
	MediaType        string          `json:"media_type"`
	SizeBytes        int64           `json:"size_bytes"`
	SHA256           string          `json:"sha256"`
	Width            int             `json:"width,omitempty"`
	Height           int             `json:"height,omitempty"`
	DurationMS       int64           `json:"duration_ms,omitempty"`
	PosterArtifactID string          `json:"poster_artifact_id,omitempty"`
	FrameArtifactIDs []string        `json:"frame_artifact_ids,omitempty"`
	Transcript       *TranscriptMeta `json:"transcript,omitempty"`
	SourceKey        string          `json:"source_key,omitempty"`
	Origin           string          `json:"origin,omitempty"` // "web" | "web_mic" | "channel"
	ForwardCount     int             `json:"forward_count,omitempty"`
	ForwardPreview   []string        `json:"forward_preview,omitempty"`
}

// AllArtifactIDs returns the attachment's primary artifact ID plus any poster and derived video frames.
func (a InputAttachment) AllArtifactIDs() []string {
	out := make([]string, 0, 2+len(a.FrameArtifactIDs))
	if id := strings.TrimSpace(a.ArtifactID); id != "" {
		out = append(out, id)
	}
	if id := strings.TrimSpace(a.PosterArtifactID); id != "" {
		out = append(out, id)
	}
	for _, fid := range a.FrameArtifactIDs {
		if id := strings.TrimSpace(fid); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// MediaSTTConfig configures a generic OpenAI-compatible audio transcription endpoint (POST /audio/transcriptions).
// The bearer API key is persisted exclusively in Hub Vault (system / STT_API_KEY).
type MediaSTTConfig struct {
	Enabled        bool   `json:"enabled" toml:"enabled"`
	BaseURL        string `json:"base_url,omitempty" toml:"base_url,omitempty"`
	Model          string `json:"model,omitempty" toml:"model,omitempty"`
	Language       string `json:"language,omitempty" toml:"language,omitempty"`
	TimeoutMS      int    `json:"timeout_ms,omitempty" toml:"timeout_ms,omitempty"`
	MaxDurationSec int    `json:"max_duration_sec,omitempty" toml:"max_duration_sec,omitempty"`
}

// MediaConfig groups non-secret inbound multimedia limits and speech-to-text settings.
type MediaConfig struct {
	MaxFileBytes      int64          `json:"max_file_bytes,omitempty" toml:"max_file_bytes,omitempty"`
	MaxVideoBytes     int64          `json:"max_video_bytes,omitempty" toml:"max_video_bytes,omitempty"`
	MaxAttachments    int            `json:"max_attachments,omitempty" toml:"max_attachments,omitempty"`
	MaxVideoKeyframes int            `json:"max_video_keyframes,omitempty" toml:"max_video_keyframes,omitempty"`
	STT               MediaSTTConfig `json:"stt" toml:"stt"`
}

// EffectiveMaxFileBytes returns the configured byte cap for image/audio/file uploads (default 16 MiB).
func (c MediaConfig) EffectiveMaxFileBytes() int64 {
	if c.MaxFileBytes > 0 && c.MaxFileBytes <= 256*1024*1024 {
		return c.MaxFileBytes
	}
	return MaxArtifactBytes
}

// EffectiveMaxVideoBytes returns the configured byte cap for streaming video uploads (default 50 MiB).
func (c MediaConfig) EffectiveMaxVideoBytes() int64 {
	if c.MaxVideoBytes > 0 && c.MaxVideoBytes <= 512*1024*1024 {
		return c.MaxVideoBytes
	}
	return DefaultMaxVideoArtifactBytes
}

// EffectiveMaxAttachments returns the configured attachment count cap per turn (default 10).
func (c MediaConfig) EffectiveMaxAttachments() int {
	if c.MaxAttachments > 0 && c.MaxAttachments <= 30 {
		return c.MaxAttachments
	}
	return MaxAttachmentsPerMessage
}

// EffectiveMaxVideoKeyframes returns the configured storyboard frame limit per video (default 8).
func (c MediaConfig) EffectiveMaxVideoKeyframes() int {
	if c.MaxVideoKeyframes > 0 && c.MaxVideoKeyframes <= 16 {
		return c.MaxVideoKeyframes
	}
	return DefaultMaxVideoKeyframes
}

// EffectiveTimeout returns the bounded HTTP timeout for STT requests.
func (c MediaSTTConfig) EffectiveTimeout() time.Duration {
	if c.TimeoutMS >= 2000 && c.TimeoutMS <= 180000 {
		return time.Duration(c.TimeoutMS) * time.Millisecond
	}
	return DefaultSTTTimeoutMS * time.Millisecond
}

// EffectiveMaxDurationSec returns the bounded maximum audio length accepted for transcription.
func (c MediaSTTConfig) EffectiveMaxDurationSec() int {
	if c.MaxDurationSec >= 10 && c.MaxDurationSec <= 3600 {
		return c.MaxDurationSec
	}
	return DefaultSTTMaxDurationSec
}

// IsSafeInlineMediaType strictly allowlists non-scripting raster image and audio/video container
// media types permitted to render with Content-Disposition: inline on the Hub origin.
func IsSafeInlineMediaType(mediaType string) bool {
	base := normalizeMediaTypeBase(mediaType)
	switch base {
	case "image/png", "image/jpeg", "image/webp", "image/gif",
		"audio/ogg", "audio/webm", "audio/mpeg", "audio/wav", "audio/mp4",
		"video/mp4", "video/webm":
		return true
	default:
		return false
	}
}

func normalizeMediaTypeBase(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if idx := strings.IndexByte(s, ';'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}

// SniffAttachmentMediaType identifies a canonical MIME type from leading magic bytes, preventing
// untrusted client headers from disguising HTML/SVG payloads as safe raster images.
func SniffAttachmentMediaType(name, declared string, head []byte) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	decl := normalizeMediaTypeBase(declared)

	switch {
	case len(head) >= 8 && bytes.Equal(head[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(head) >= 3 && head[0] == 0xff && head[1] == 0xd8 && head[2] == 0xff:
		return "image/jpeg"
	case len(head) >= 6 && (bytes.HasPrefix(head, []byte("GIF87a")) || bytes.HasPrefix(head, []byte("GIF89a"))):
		return "image/gif"
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")):
		return "image/webp"
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WAVE")):
		return "audio/wav"
	case len(head) >= 5 && bytes.HasPrefix(head, []byte("%PDF-")):
		return "application/pdf"
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("OggS")):
		return "audio/ogg"
	case len(head) >= 4 && bytes.Equal(head[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		if ext == ".weba" || strings.HasPrefix(decl, "audio/") {
			return "audio/webm"
		}
		return "video/webm"
	case len(head) >= 3 && bytes.Equal(head[:3], []byte("ID3")),
		len(head) >= 2 && head[0] == 0xff && (head[1]&0xe0) == 0xe0:
		return "audio/mpeg"
	case len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")):
		brand := string(head[8:12])
		if ext == ".m4a" || brand == "M4A " || brand == "M4B " || strings.HasPrefix(decl, "audio/") {
			return "audio/mp4"
		}
		return "video/mp4"
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("fLaC")):
		return "audio/flac"
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("PK\x03\x04")):
		switch ext {
		case ".docx":
			return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		case ".xlsx":
			return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		case ".pptx":
			return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
		default:
			return "application/zip"
		}
	}

	if len(head) > 0 {
		trimmed := bytes.TrimSpace(head)
		lowerTrim := bytes.ToLower(trimmed)
		if bytes.HasPrefix(lowerTrim, []byte("<svg")) ||
			(bytes.HasPrefix(lowerTrim, []byte("<?xml")) && bytes.Contains(lowerTrim, []byte("<svg"))) {
			return "image/svg+xml"
		}
		if looksLikeHTMLPrefix(lowerTrim) {
			return "text/html"
		}
		if looksLikeUTF8Text(head) {
			switch ext {
			case ".md", ".markdown":
				return "text/markdown; charset=utf-8"
			case ".json", ".jsonl", ".ndjson":
				return "application/json"
			case ".csv":
				return "text/csv; charset=utf-8"
			case ".yaml", ".yml":
				return "application/yaml"
			default:
				return "text/plain; charset=utf-8"
			}
		}
	}

	// Never promote an unrecognized byte payload to a safe inline image/media type via extension alone,
	// except raw/headerless opus audio streams delivered by IM channels.
	if ext == ".opus" {
		return "audio/opus"
	}
	if decl != "" && !IsSafeInlineMediaType(decl) {
		return decl
	}
	return "application/octet-stream"
}

// ClassifyAttachmentKind maps a sniffed media type and filename into a canonical AttachmentKind.
func ClassifyAttachmentKind(mediaType, name string) AttachmentKind {
	base := normalizeMediaTypeBase(mediaType)
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	switch {
	case base == "image/svg+xml":
		// Treat SVG as a downloadable file rather than an inline raster image.
		return AttachmentKindFile
	case strings.HasPrefix(base, "image/"):
		return AttachmentKindImage
	case strings.HasPrefix(base, "audio/") || ext == ".opus" || ext == ".amr":
		return AttachmentKindAudio
	case strings.HasPrefix(base, "video/"):
		return AttachmentKindVideo
	default:
		return AttachmentKindFile
	}
}

// SanitizeAttachmentFilename produces a safe single-segment filename (1..120 runes) with no path separators.
func SanitizeAttachmentFilename(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\\", "/")
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	var b strings.Builder
	for _, r := range s {
		if r == 0 || r == '/' || r == '\\' || unicode.IsControl(r) {
			continue
		}
		if r == '"' || r == '\'' || r == '`' || r == ';' {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.Trim(strings.TrimSpace(b.String()), ".")
	if clean == "" || clean == "." || clean == ".." {
		clean = strings.TrimSpace(fallback)
		if clean == "" {
			clean = "attachment.bin"
		}
	}
	runes := []rune(clean)
	if len(runes) > 120 {
		ext := []rune(filepath.Ext(clean))
		if len(ext) > 0 && len(ext) <= 16 {
			clean = string(runes[:120-len(ext)]) + string(ext)
		} else {
			clean = string(runes[:120])
		}
	}
	return clean
}

// DefaultPromptForAttachments formats a compact human-readable label for attachment-only messages.
func DefaultPromptForAttachments(atts []InputAttachment) string {
	if len(atts) == 0 {
		return ""
	}
	var imgs, audios, videos, fwds, files int
	for _, a := range atts {
		switch a.Kind {
		case AttachmentKindImage:
			imgs++
		case AttachmentKindAudio:
			audios++
		case AttachmentKindVideo:
			videos++
		case AttachmentKindForward:
			fwds++
		case AttachmentKindFile:
			files++
		default:
			files++
		}
	}
	parts := make([]string, 0, 4)
	if imgs > 0 {
		parts = append(parts, formatCountLabel(imgs, "张图片"))
	}
	if audios > 0 {
		parts = append(parts, formatCountLabel(audios, "条语音"))
	}
	if videos > 0 {
		parts = append(parts, formatCountLabel(videos, "个视频"))
	}
	if fwds > 0 {
		parts = append(parts, formatCountLabel(fwds, "条合并转发"))
	}
	if files > 0 {
		parts = append(parts, formatCountLabel(files, "个文件"))
	}
	return "[" + strings.Join(parts, " · ") + "]"
}

func formatCountLabel(n int, unit string) string {
	if n <= 0 {
		return ""
	}
	buf := make([]byte, 0, 12)
	val := n
	var digits [12]byte
	i := len(digits)
	for val > 0 {
		i--
		digits[i] = byte('0' + val%10)
		val /= 10
	}
	buf = append(buf, digits[i:]...)
	return string(buf) + " " + unit
}

// RunAttachmentSpec is the compact immutable descriptor dispatched inside StartRunCommand so a Node
// fetches each bound blob from Hub, verifies SHA-256, and stages it read-only under RunDir/attachments/.
type RunAttachmentSpec struct {
	ArtifactID       string `json:"artifact_id"`
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	MediaType        string `json:"media_type"`
	SizeBytes        int64  `json:"size_bytes"`
	SHA256           string `json:"sha256"`
	RelName          string `json:"rel_name"`
	DurationMS       int64  `json:"duration_ms,omitempty"`
	TranscriptStatus string `json:"transcript_status,omitempty"`
	TranscriptText   string `json:"transcript_text,omitempty"`
	IsDerivedFrame   bool   `json:"is_derived_frame,omitempty"`
	ParentArtifactID string `json:"parent_artifact_id,omitempty"`
}

// KindBytesExceed reports whether adding a artifact violates the non-video aggregate budget.
func (a Artifact) KindBytesExceed(cfg MediaConfig) bool {
	if ClassifyAttachmentKind(a.MediaType, a.Name) == AttachmentKindVideo {
		return a.SizeBytes > cfg.EffectiveMaxVideoBytes()
	}
	return true
}

// MarshalAttachmentsJSON encodes attachments into a compact JSON array string (never empty).
func MarshalAttachmentsJSON(atts []InputAttachment) string {
	if len(atts) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(atts)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

// UnmarshalAttachmentsJSON decodes a persisted JSON array string into InputAttachments (empty on blank/invalid input).
func UnmarshalAttachmentsJSON(raw string) []InputAttachment {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return nil
	}
	var out []InputAttachment
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil
	}
	return out
}

func looksLikeHTMLPrefix(lowerTrim []byte) bool {
	for _, prefix := range [][]byte{
		[]byte("<!doctype html"),
		[]byte("<html"),
		[]byte("<head"),
		[]byte("<script"),
		[]byte("<iframe"),
		[]byte("<body"),
	} {
		if bytes.HasPrefix(lowerTrim, prefix) {
			return true
		}
	}
	return false
}

func looksLikeUTF8Text(head []byte) bool {
	trimmed := head
	for i := 0; i < 3 && len(trimmed) > 0 && !utf8.Valid(trimmed); i++ {
		trimmed = trimmed[:len(trimmed)-1]
	}
	if len(trimmed) == 0 || !utf8.Valid(trimmed) {
		return false
	}
	for _, b := range trimmed {
		if b == 0 || (b < 0x20 && b != '\t' && b != '\n' && b != '\r' && b != '\f') {
			return false
		}
	}
	return true
}
