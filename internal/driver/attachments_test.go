package driver

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendAttachmentManifestAndClaudeStreamJSON(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "01-shot.png")
	pngData := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}
	if err := os.WriteFile(imgPath, pngData, 0o400); err != nil {
		t.Fatalf("WriteFile png: %v", err)
	}
	pdfPath := filepath.Join(dir, "02-spec.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.7"), 0o400); err != nil {
		t.Fatalf("WriteFile pdf: %v", err)
	}
	framePath := filepath.Join(dir, "frame-1.jpg")
	if err := os.WriteFile(framePath, []byte{0xff, 0xd8, 0xff, 0xd9}, 0o400); err != nil {
		t.Fatalf("WriteFile frame: %v", err)
	}

	atts := []StagedAttachment{
		{
			ArtifactID: "art-1",
			Kind:       "image",
			Name:       "shot.png",
			MediaType:  "image/png",
			SizeBytes:  int64(len(pngData)),
			Path:       imgPath,
		},
		{
			ArtifactID: "art-2",
			Kind:       "file",
			Name:       "spec.pdf",
			MediaType:  "application/pdf",
			SizeBytes:  8,
			Path:       pdfPath,
		},
		{
			ArtifactID:       "art-f1",
			Kind:             "image",
			Name:             "frame-01.jpg",
			MediaType:        "image/jpeg",
			SizeBytes:        4,
			Path:             framePath,
			IsDerivedFrame:   true,
			ParentArtifactID: "art-video",
		},
	}

	manifest := AppendAttachmentManifest("请检查这张截图", atts, true)
	for _, want := range []string{
		"<attached_inputs read_only=\"true\">",
		"[attachment:0] kind=\"image\" name=\"shot.png\"",
		"[attachment:1] kind=\"file\" name=\"spec.pdf\"",
		"[frame of art-video] name=\"frame-01.jpg\"",
		"Note: Read any relevant image",
	} {
		if !strings.Contains(manifest, want) {
			t.Errorf("manifest missing %q:\n%s", want, manifest)
		}
	}

	imgs := stagedImagePaths(atts)
	if len(imgs) != 2 {
		t.Fatalf("expected 2 inlineable raster images (shot + derived frame), got %d: %v", len(imgs), imgs)
	}

	line, ok := buildClaudeStreamJSONUserLine(manifest, atts)
	if !ok {
		t.Fatal("expected buildClaudeStreamJSONUserLine to succeed")
	}
	var payload struct {
		Type    string `json:"type"`
		Message struct {
			Role    string           `json:"role"`
			Content []map[string]any `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(line, &payload); err != nil {
		t.Fatalf("unmarshal claude stream-json line: %v", err)
	}
	if payload.Type != "user" || payload.Message.Role != "user" || len(payload.Message.Content) < 2 {
		t.Fatalf("unexpected claude payload: %+v", payload)
	}
}
