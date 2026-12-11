package engine

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json/v2"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// SecretNameSTTAPIKey is the Hub Vault secret name inside TriageSecretSpace ("system") holding the
// bearer API key for the generic OpenAI-compatible speech-to-text endpoint.
const SecretNameSTTAPIKey = "STT_API_KEY"

const (
	defaultSTTModel          = "whisper-1"
	maxSTTResponseBodyBytes  = 2 * 1024 * 1024
	ffmpegTranscodeTimeout   = 45 * time.Second
	maxSTTErrorSummaryLength = 240
)

// MediaToolCapabilities reports whether optional external media binaries are installed on the Hub host.
type MediaToolCapabilities struct {
	FFmpegAvailable  bool `json:"ffmpeg_available"`
	FFprobeAvailable bool `json:"ffprobe_available"`
}

// STTTestResult captures the connectivity check outcome against the configured /audio/transcriptions endpoint.
type STTTestResult struct {
	Configured bool   `json:"configured"`
	OK         bool   `json:"ok"`
	Detail     string `json:"detail"`
	LatencyMS  int64  `json:"latency_ms"`
}

// DetectMediaTools inspects PATH for optional ffmpeg and ffprobe binaries.
func DetectMediaTools() MediaToolCapabilities {
	_, hasFFmpeg := exec.LookPath("ffmpeg")
	_, hasFFprobe := exec.LookPath("ffprobe")
	return MediaToolCapabilities{
		FFmpegAvailable:  hasFFmpeg == nil,
		FFprobeAvailable: hasFFprobe == nil,
	}
}

// HasSTTAPIKey reports whether SecretNameSTTAPIKey is currently populated in Hub Vault.
func (s *Service) HasSTTAPIKey(ctx context.Context, scope domain.AuthScope) bool {
	s.triageMu.RLock()
	ss := s.secretStore
	s.triageMu.RUnlock()
	if ss == nil {
		return false
	}
	raw, err := ss.ResolveSecret(ctx, scope, TriageSecretSpace, SecretNameSTTAPIKey)
	return err == nil && len(bytes.TrimSpace(raw)) > 0
}

// TranscribeArtifact transcribes a stored audio artifact via the configured OpenAI-compatible
// POST <base_url>/audio/transcriptions endpoint. Transcription failures return a structured
// TranscriptMeta (status "unavailable" or "failed") with nil error so callers retain raw audio.
func (s *Service) TranscribeArtifact(
	ctx context.Context,
	scope domain.AuthScope,
	spaceID, artifactID string,
	durationHintMS int64,
) (domain.TranscriptMeta, error) {
	art, f, _, err := s.OpenArtifactStream(ctx, scope, artifactID, spaceID)
	if err != nil {
		return domain.TranscriptMeta{}, err
	}
	srcPath := f.Name()
	_ = f.Close() //nolint:errcheck // ffmpeg/os.Open reopen read-only path directly
	return s.transcribeAudioFile(ctx, scope, srcPath, art.Name, art.MediaType, durationHintMS), nil
}

// RetryTurnAttachmentTranscribe re-runs speech-to-text for a single attachment persisted on a Turn,
// updates turns.attachments_json atomically, and returns the updated Turn.
func (s *Service) RetryTurnAttachmentTranscribe(
	ctx context.Context,
	scope domain.AuthScope,
	turnID, artifactID string,
) (domain.Turn, error) {
	cleanTurn := strings.TrimSpace(turnID)
	cleanArt := strings.TrimSpace(artifactID)
	if cleanTurn == "" || cleanArt == "" {
		return domain.Turn{}, fmt.Errorf("%w: turn_id and artifact_id are required", domain.ErrInvalidInput)
	}
	turn, err := s.store.Threads().GetTurn(ctx, scope, cleanTurn)
	if err != nil {
		return domain.Turn{}, err
	}
	thread, err := s.store.Threads().GetThread(ctx, scope, turn.ThreadID)
	if err != nil {
		return domain.Turn{}, err
	}
	targetIdx := -1
	for i := range turn.Attachments {
		if turn.Attachments[i].ArtifactID == cleanArt {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return domain.Turn{}, fmt.Errorf("%w: attachment %q not found on turn %q", domain.ErrNotFound, cleanArt, cleanTurn)
	}
	att := turn.Attachments[targetIdx]
	if att.Kind != domain.AttachmentKindAudio && att.Kind != domain.AttachmentKindVideo {
		return domain.Turn{}, fmt.Errorf("%w: only audio or video attachments can be transcribed", domain.ErrInvalidInput)
	}
	meta, err := s.TranscribeArtifact(ctx, scope, thread.SpaceID, att.ArtifactID, att.DurationMS)
	if err != nil {
		return domain.Turn{}, err
	}
	updated := make([]domain.InputAttachment, len(turn.Attachments))
	copy(updated, turn.Attachments)
	updated[targetIdx].Transcript = &meta
	if meta.DurationMS > 0 && updated[targetIdx].DurationMS == 0 {
		updated[targetIdx].DurationMS = meta.DurationMS
	}
	now := s.now()
	if err := s.store.Threads().UpdateTurnAttachments(ctx, scope, turn.ID, updated, now); err != nil {
		return domain.Turn{}, fmt.Errorf("engine.retry_transcribe.update_turn: %w", err)
	}
	turn.Attachments = updated
	turn.UpdatedAt = now
	return turn, nil
}

// TestSTTBackend sends a tiny 0.25s silent 16 kHz mono WAV clip to the configured OpenAI-compatible
// transcription endpoint to verify URL, authentication, and model availability.
func (s *Service) TestSTTBackend(ctx context.Context, scope domain.AuthScope) STTTestResult {
	cfg := s.MediaConfig().STT
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return STTTestResult{Configured: false, OK: false, Detail: "尚未填写语音识别 Base URL"}
	}
	wavBytes := buildSilentWAV(16000, 4000) // 0.25s silence
	start := time.Now()
	meta := s.callOpenAITranscriptions(ctx, scope, cfg, "probe.wav", "audio/wav", wavBytes, false, 250)
	latency := time.Since(start).Milliseconds()
	if meta.Status == "ready" {
		detail := "连接正常（模型 " + meta.Model + " 已响应）"
		return STTTestResult{Configured: true, OK: true, Detail: detail, LatencyMS: latency}
	}
	return STTTestResult{
		Configured: true,
		OK:         false,
		Detail:     fallbackTitleStr(meta.Error, "语音识别接口返回错误"),
		LatencyMS:  latency,
	}
}

func (s *Service) transcribeAudioFile(
	ctx context.Context,
	scope domain.AuthScope,
	srcPath, displayName, mediaType string,
	durationHintMS int64,
) domain.TranscriptMeta {
	cfg := s.MediaConfig().STT
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if !cfg.Enabled || baseURL == "" {
		return domain.TranscriptMeta{
			Status:     "unavailable",
			DurationMS: durationHintMS,
			Error:      "未配置语音识别服务",
		}
	}
	maxDurSec := cfg.EffectiveMaxDurationSec()
	if durationHintMS > int64(maxDurSec)*1000 {
		return domain.TranscriptMeta{
			Status:     "failed",
			DurationMS: durationHintMS,
			Error:      fmt.Sprintf("语音时长超过上限（最多 %d 秒）", maxDurSec),
		}
	}

	uploadPath := srcPath
	uploadName := domain.SanitizeAttachmentFilename(displayName, "audio.bin")
	uploadMIME := mediaType
	missingFFmpegForOpus := false
	if needsWAVTranscode(mediaType, uploadName) {
		if ffmpegPath, lookErr := exec.LookPath("ffmpeg"); lookErr == nil {
			tmpDir, mkErr := os.MkdirTemp("", "alex-stt-*")
			if mkErr == nil {
				defer func() { _ = os.RemoveAll(tmpDir) }() //nolint:errcheck // remove temporary transcoded wav directory
				wavPath := filepath.Join(tmpDir, "audio.wav")
				tCtx, cancel := context.WithTimeout(ctx, ffmpegTranscodeTimeout)
				defer cancel()
				cmd := exec.CommandContext(tCtx, ffmpegPath, "-y", "-v", "error", "-i", srcPath, "-vn", "-ac", "1", "-ar", "16000", "-f", "wav", wavPath)
				if out, runErr := cmd.CombinedOutput(); runErr == nil {
					uploadPath = wavPath
					uploadName = strings.TrimSuffix(uploadName, filepath.Ext(uploadName)) + ".wav"
					uploadMIME = "audio/wav"
				} else {
					obs.Logger(ctx).Warn("ffmpeg stt transcode failed, forwarding original audio", "name", uploadName, "err", runErr, "stderr", strings.TrimSpace(string(out)))
				}
			}
		} else if strings.EqualFold(filepath.Ext(uploadName), ".opus") || strings.Contains(strings.ToLower(mediaType), "opus") {
			missingFFmpegForOpus = true
		}
	}

	audioBytes, err := os.ReadFile(uploadPath)
	if err != nil {
		return domain.TranscriptMeta{
			Status:     "failed",
			DurationMS: durationHintMS,
			Error:      "读取音频文件失败",
		}
	}
	return s.callOpenAITranscriptions(ctx, scope, cfg, uploadName, uploadMIME, audioBytes, missingFFmpegForOpus, durationHintMS)
}

func (s *Service) callOpenAITranscriptions(
	ctx context.Context,
	scope domain.AuthScope,
	cfg domain.MediaSTTConfig,
	filename, mediaType string,
	audioBytes []byte,
	missingFFmpegForOpus bool,
	durationHintMS int64,
) domain.TranscriptMeta {
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = defaultSTTModel
	}
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if !strings.HasSuffix(endpoint, "/audio/transcriptions") {
		endpoint += "/audio/transcriptions"
	}

	var apiKey string
	s.triageMu.RLock()
	ss := s.secretStore
	s.triageMu.RUnlock()
	if ss != nil {
		if raw, err := ss.ResolveSecret(ctx, scope, TriageSecretSpace, SecretNameSTTAPIKey); err == nil {
			apiKey = strings.TrimSpace(string(raw))
		}
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	partHdr := make(textproto.MIMEHeader)
	safeName := strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(filename)
	partHdr.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, safeName))
	ct := strings.TrimSpace(mediaType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	partHdr.Set("Content-Type", ct)
	part, err := mw.CreatePart(partHdr)
	if err != nil {
		return domain.TranscriptMeta{Status: "failed", DurationMS: durationHintMS, Model: model, Error: "构建转写请求失败"}
	}
	if _, err := part.Write(audioBytes); err != nil {
		return domain.TranscriptMeta{Status: "failed", DurationMS: durationHintMS, Model: model, Error: "写入音频负载失败"}
	}
	_ = mw.WriteField("model", model) //nolint:errcheck // bytes.Buffer writes cannot fail
	if lang := strings.TrimSpace(cfg.Language); lang != "" {
		_ = mw.WriteField("language", lang) //nolint:errcheck // bytes.Buffer writes cannot fail
	}
	_ = mw.WriteField("response_format", "json") //nolint:errcheck // bytes.Buffer writes cannot fail
	_ = mw.Close()                               //nolint:errcheck // bytes.Buffer finalize

	reqCtx, cancel := context.WithTimeout(ctx, cfg.EffectiveTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, &body)
	if err != nil {
		return domain.TranscriptMeta{Status: "failed", DurationMS: durationHintMS, Model: model, Error: "无效的语音识别地址"}
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	resp, err := (&http.Client{Timeout: cfg.EffectiveTimeout() + 2*time.Second}).Do(req)
	if err != nil {
		return domain.TranscriptMeta{
			Status:     "failed",
			DurationMS: durationHintMS,
			Model:      model,
			Error:      clampSTTError("请求语音识别失败：" + err.Error()),
		}
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // close STT HTTP response body

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSTTResponseBodyBytes))
	if err != nil {
		return domain.TranscriptMeta{Status: "failed", DurationMS: durationHintMS, Model: model, Error: "读取转写响应失败"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := fmt.Sprintf("语音识别返回 HTTP %d", resp.StatusCode)
		var errPayload struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &errPayload) == nil {
			if msg := strings.TrimSpace(errPayload.Error.Message); msg != "" {
				detail += "：" + msg
			} else if msg := strings.TrimSpace(errPayload.Message); msg != "" {
				detail += "：" + msg
			}
		} else if s := strings.TrimSpace(string(raw)); s != "" {
			detail += "：" + s
		}
		if missingFFmpegForOpus {
			detail += "（建议在 Hub 主机安装 ffmpeg 以自动转码 opus）"
		}
		return domain.TranscriptMeta{
			Status:     "failed",
			DurationMS: durationHintMS,
			Model:      model,
			Error:      clampSTTError(detail),
		}
	}

	var parsed struct {
		Text     string  `json:"text"`
		Language string  `json:"language"`
		Duration float64 `json:"duration"`
	}
	text := ""
	lang := strings.TrimSpace(cfg.Language)
	durMS := durationHintMS
	if json.Unmarshal(raw, &parsed) == nil {
		text = strings.TrimSpace(parsed.Text)
		if l := strings.TrimSpace(parsed.Language); l != "" {
			lang = l
		}
		if parsed.Duration > 0 {
			durMS = int64(math.Round(parsed.Duration * 1000))
		}
	} else {
		text = strings.TrimSpace(string(raw))
	}
	return domain.TranscriptMeta{
		Status:     "ready",
		Text:       text,
		Language:   lang,
		DurationMS: durMS,
		Model:      model,
	}
}

func needsWAVTranscode(mediaType, filename string) bool {
	base := strings.ToLower(strings.TrimSpace(mediaType))
	if idx := strings.IndexByte(base, ';'); idx >= 0 {
		base = strings.TrimSpace(base[:idx])
	}
	switch base {
	case "audio/opus", "audio/ogg", "audio/webm", "video/webm", "audio/amr":
		return true
	}
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(filename))) {
	case ".opus", ".ogg", ".webm", ".amr", ".mkv":
		return true
	}
	return false
}

func clampSTTError(msg string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(msg, "\n", " "))
	runes := []rune(clean)
	if len(runes) <= maxSTTErrorSummaryLength {
		return clean
	}
	return string(runes[:maxSTTErrorSummaryLength]) + "…"
}

func buildSilentWAV(sampleRate, numSamples uint32) []byte {
	const (
		channels      uint16 = 1
		bitsPerSample uint16 = 16
	)
	dataSize := numSamples * uint32(channels) * uint32(bitsPerSample/8)
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 36+dataSize)
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:24], channels)
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	byteRate := sampleRate * uint32(channels) * uint32(bitsPerSample/8)
	binary.LittleEndian.PutUint32(buf[28:32], byteRate)
	blockAlign := channels * (bitsPerSample / 8)
	binary.LittleEndian.PutUint16(buf[32:34], blockAlign)
	binary.LittleEndian.PutUint16(buf[34:36], bitsPerSample)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], dataSize)
	return buf
}
