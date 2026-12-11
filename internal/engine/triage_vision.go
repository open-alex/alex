package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	maxVisionQuickImages      = 4
	maxVisionQuickImageBytes  = 4 * 1024 * 1024
	maxTextTriagePreviewBytes = 1536
)

// buildFrontDeskTriagePrompt constructs the text view fed to Layer-0 rules and System-1 classifiers
// without altering the verbatim UserText stored on the Turn. Transcribed speech is included inline
// so voice messages route with full semantic fidelity.
func (s *Service) buildFrontDeskTriagePrompt(ctx context.Context, scope domain.AuthScope, prompt string, atts []domain.InputAttachment) string {
	if len(atts) == 0 {
		return prompt
	}
	var b strings.Builder
	if trimmed := strings.TrimSpace(prompt); trimmed != "" {
		b.WriteString(trimmed)
	}
	for _, a := range atts {
		if a.Transcript != nil && a.Transcript.Status == "ready" && strings.TrimSpace(a.Transcript.Text) != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(strings.TrimSpace(a.Transcript.Text))
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "[附件: %s (%s, %d bytes)]", a.Name, a.Kind, a.SizeBytes)
		if a.Kind == domain.AttachmentKindFile && a.SizeBytes > 0 && a.SizeBytes <= 256*1024 && isTextLikeMediaType(a.MediaType) {
			if _, raw, err := s.GetArtifact(ctx, scope, a.ArtifactID, "", ""); err == nil && len(raw) > 0 {
				snippet := strings.TrimSpace(string(raw[:min(len(raw), maxTextTriagePreviewBytes)]))
				if snippet != "" {
					b.WriteByte('\n')
					b.WriteString(snippet)
				}
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func isTextLikeMediaType(mt string) bool {
	lower := strings.ToLower(strings.TrimSpace(mt))
	return strings.HasPrefix(lower, "text/") ||
		strings.Contains(lower, "json") ||
		strings.Contains(lower, "yaml") ||
		strings.Contains(lower, "xml")
}

func allAttachmentsTranscribedAudio(atts []domain.InputAttachment) bool {
	if len(atts) == 0 {
		return false
	}
	for _, a := range atts {
		if a.Kind != domain.AttachmentKindAudio || a.Transcript == nil || a.Transcript.Status != "ready" || strings.TrimSpace(a.Transcript.Text) == "" {
			return false
		}
	}
	return true
}

func allAttachmentsUntranscribedAudio(atts []domain.InputAttachment) bool {
	if len(atts) == 0 {
		return false
	}
	for _, a := range atts {
		if a.Kind != domain.AttachmentKindAudio {
			return false
		}
		if a.Transcript != nil && a.Transcript.Status == "ready" && strings.TrimSpace(a.Transcript.Text) != "" {
			return false
		}
	}
	return true
}

func allAttachmentsInlineableImages(atts []domain.InputAttachment) bool {
	if len(atts) == 0 || len(atts) > maxVisionQuickImages {
		return false
	}
	for _, a := range atts {
		if a.Kind != domain.AttachmentKindImage || a.SizeBytes <= 0 || a.SizeBytes > maxVisionQuickImageBytes {
			return false
		}
		if !domain.IsSafeInlineMediaType(a.MediaType) {
			return false
		}
	}
	return true
}

// tryAnswerQuickWithVision attempts an OpenAI-compatible multimodal chat completion when the user
// sends 1..4 bounded raster images to the Front-Desk fast lane. Returns ("", false) whenever vision
// is unavailable or rejected so the caller falls through to an execution node instead of guessing blind.
func (s *Service) tryAnswerQuickWithVision(ctx context.Context, scope domain.AuthScope, spaceID string, cfg domain.TriageConfig, prompt string, atts []domain.InputAttachment) (string, bool) {
	if !allAttachmentsInlineableImages(atts) {
		return "", false
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.LocalURL), "/")
	model := strings.TrimSpace(cfg.LocalModel)
	if baseURL == "" || model == "" {
		return "", false
	}
	endpoint := baseURL
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}
	var apiKey string
	s.triageMu.RLock()
	ss := s.secretStore
	s.triageMu.RUnlock()
	if ss != nil {
		if raw, err := ss.ResolveSecret(ctx, scope, TriageSecretSpace, SecretNameLocalLLMAPIKey); err == nil {
			apiKey = strings.TrimSpace(string(raw))
		}
	}
	textPart := strings.TrimSpace(prompt)
	if textPart == "" {
		textPart = "请结合附带的图片给出简洁、直接的解答或分析。"
	}
	parts := make([]map[string]any, 0, len(atts)+1)
	parts = append(parts, map[string]any{"type": "text", "text": textPart})
	for _, a := range atts {
		art, data, err := s.GetArtifact(ctx, scope, a.ArtifactID, spaceID, "")
		if err != nil || len(data) == 0 || int64(len(data)) > maxVisionQuickImageBytes {
			return "", false
		}
		mt := art.MediaType
		if idx := strings.IndexByte(mt, ';'); idx >= 0 {
			mt = strings.TrimSpace(mt[:idx])
		}
		dataURI := "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(data)
		parts = append(parts, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": dataURI},
		})
	}
	bodyBytes, err := json.Marshal(map[string]any{
		"model": model,
		"messages": []map[string]any{
			{
				"role":    "system",
				"content": "You are Alex's Front-Desk assistant. Answer concisely in the user's language strictly based on what is actually visible in the attached image(s). If deeper repo/command inspection is required, reply concisely saying what you see.",
			},
			{
				"role":    "user",
				"content": parts,
			},
		},
		"max_tokens": 600,
	})
	if err != nil {
		return "", false
	}
	timeout := max(time.Duration(cfg.TimeoutMS)*time.Millisecond, 12*time.Second)
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", false
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		obs.Logger(ctx).Debug("frontdesk vision quick answer failed; escalating to node", "err", err)
		return "", false
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // close response body
	if resp.StatusCode != http.StatusOK {
		obs.Logger(ctx).Debug("frontdesk vision quick answer non-200; escalating to node", "status", resp.StatusCode)
		return "", false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTriageResponseBytes))
	if err != nil {
		return "", false
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
		return "", false
	}
	reply := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if reply == "" {
		return "", false
	}
	return reply, true
}

func (s *Service) attachReceiptTurnAttachments(ctx context.Context, scope domain.AuthScope, turn *domain.Turn, atts []domain.InputAttachment, now time.Time) {
	if turn == nil || len(atts) == 0 {
		return
	}
	if err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		if uErr := tx.Threads().UpdateTurnAttachments(txCtx, scope, turn.ID, atts, now); uErr != nil {
			return uErr
		}
		return bindAttachmentsTx(txCtx, tx, scope, "turn", turn.ID, atts, now)
	}); err != nil {
		obs.Logger(ctx).Warn("attach frontdesk receipt turn attachments failed", "turn_id", turn.ID, "err", err)
		return
	}
	turn.Attachments = atts
}
