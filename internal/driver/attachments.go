package driver

import (
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"os"
	"strings"
)

const maxClaudeInlineImageBytes int64 = 12 * 1024 * 1024

// StagedAttachment represents one verified Hub artifact written read-only beneath RunSpec.AttachmentsDir.
type StagedAttachment struct {
	ArtifactID       string
	Kind             string // image | audio | video | file | forward
	Name             string
	MediaType        string
	SizeBytes        int64
	Path             string
	DurationMS       int64
	TranscriptStatus string
	TranscriptText   string
	IsDerivedFrame   bool
	ParentArtifactID string
}

// AppendAttachmentManifest appends a compact, structured read-only file index to prompt so every
// harness driver maps inline `attachment:<idx>` markers and transcripts to exact local paths.
func AppendAttachmentManifest(prompt string, atts []StagedAttachment, includeReadHint bool) string {
	if len(atts) == 0 {
		return prompt
	}
	var b strings.Builder
	trimmed := strings.TrimRight(prompt, "\n")
	if trimmed != "" {
		b.WriteString(trimmed)
		b.WriteString("\n\n")
	} else {
		b.WriteString("The user sent attachment(s) without accompanying text. Inspect the attached inputs below and respond directly.\n\n")
	}
	b.WriteString("<attached_inputs read_only=\"true\">\n")
	primaryIdx := 0
	for _, a := range atts {
		if a.IsDerivedFrame {
			fmt.Fprintf(&b, "- [frame of %s] name=%q media_type=%q size=%d path=%q\n",
				a.ParentArtifactID, a.Name, a.MediaType, a.SizeBytes, a.Path)
			continue
		}
		fmt.Fprintf(&b, "- [attachment:%d] kind=%q name=%q media_type=%q size=%d path=%q",
			primaryIdx, a.Kind, a.Name, a.MediaType, a.SizeBytes, a.Path)
		if a.DurationMS > 0 {
			fmt.Fprintf(&b, " duration_ms=%d", a.DurationMS)
		}
		if a.TranscriptStatus != "" && a.TranscriptStatus != "none" {
			fmt.Fprintf(&b, " transcript_status=%q", a.TranscriptStatus)
		}
		b.WriteByte('\n')
		if strings.TrimSpace(a.TranscriptText) != "" {
			b.WriteString("  transcript: ")
			b.WriteString(strings.ReplaceAll(strings.TrimSpace(a.TranscriptText), "\n", " "))
			b.WriteByte('\n')
		}
		primaryIdx++
	}
	b.WriteString("</attached_inputs>")
	if includeReadHint {
		b.WriteString("\nNote: Read any relevant image, PDF, transcript, log, audio, or video files directly from the read-only absolute paths listed above before answering.")
	}
	return b.String()
}

func stagedImagePaths(atts []StagedAttachment) []string {
	var paths []string
	for _, a := range atts {
		if a.Kind != "image" || strings.TrimSpace(a.Path) == "" {
			continue
		}
		if isInlineableRasterMIME(a.MediaType) {
			paths = append(paths, a.Path)
		}
	}
	return paths
}

func isInlineableRasterMIME(mediaType string) bool {
	base := strings.ToLower(strings.TrimSpace(mediaType))
	if idx := strings.IndexByte(base, ';'); idx >= 0 {
		base = strings.TrimSpace(base[:idx])
	}
	switch base {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

// buildClaudeStreamJSONUserLine encodes prompt plus staged raster images (when aggregate raw size fits
// within maxClaudeInlineImageBytes) as one NDJSON line accepted by `claude -p --input-format stream-json`.
// Returns ok=false when no inline images qualify so the caller stays on standard `-p <prompt>`.
func buildClaudeStreamJSONUserLine(prompt string, atts []StagedAttachment) ([]byte, bool) {
	var imgs []StagedAttachment
	var total int64
	for _, a := range atts {
		if a.Kind != "image" || !isInlineableRasterMIME(a.MediaType) || strings.TrimSpace(a.Path) == "" {
			continue
		}
		info, err := os.Stat(a.Path)
		if err != nil || info.IsDir() || info.Size() <= 0 {
			continue
		}
		if total+info.Size() > maxClaudeInlineImageBytes {
			continue
		}
		total += info.Size()
		imgs = append(imgs, a)
	}
	if len(imgs) == 0 {
		return nil, false
	}
	blocks := make([]map[string]any, 0, len(imgs)+1)
	for _, img := range imgs {
		raw, err := os.ReadFile(img.Path)
		if err != nil || len(raw) == 0 {
			continue
		}
		mt := img.MediaType
		if idx := strings.IndexByte(mt, ';'); idx >= 0 {
			mt = strings.TrimSpace(mt[:idx])
		}
		blocks = append(blocks, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mt,
				"data":       base64.StdEncoding.EncodeToString(raw),
			},
		})
	}
	if len(blocks) == 0 {
		return nil, false
	}
	blocks = append(blocks, map[string]any{
		"type": "text",
		"text": prompt,
	})
	envelope := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": blocks,
		},
	}
	line, err := json.Marshal(envelope)
	if err != nil {
		return nil, false
	}
	return append(line, '\n'), true
}
