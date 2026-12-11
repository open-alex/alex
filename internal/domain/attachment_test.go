package domain

import "testing"

func TestAttachmentSniffAndInlineAllowlist(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
	if got := SniffAttachmentMediaType("shot.png", "application/octet-stream", pngBytes); got != "image/png" {
		t.Fatalf("expected image/png, got %q", got)
	}
	if !IsSafeInlineMediaType("image/png") {
		t.Fatal("expected image/png to be safe inline")
	}

	// Disguised SVG claiming to be .png / image/png must NEVER be classified as safe inline image.
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	gotSVG := SniffAttachmentMediaType("evil.png", "image/png", svgBytes)
	if IsSafeInlineMediaType(gotSVG) {
		t.Fatalf("disguised SVG sniffed as %q must not be inline-safe", gotSVG)
	}
	if IsSafeInlineMediaType("image/svg+xml") || IsSafeInlineMediaType("text/html") || IsSafeInlineMediaType("application/javascript") {
		t.Fatal("active content MIME types must be blocked from inline rendering")
	}

	htmlBytes := []byte(`<!doctype html><html><body><script>x()</script></body></html>`)
	if gotHTML := SniffAttachmentMediaType("note.jpg", "image/jpeg", htmlBytes); IsSafeInlineMediaType(gotHTML) {
		t.Fatalf("disguised HTML sniffed as %q must not be inline-safe", gotHTML)
	}
}

func TestSanitizeAttachmentFilename(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd": "passwd",
		"report final.pdf": "report final.pdf",
		"":                 "fallback.bin",
		"...":              "fallback.bin",
	}
	for in, want := range cases {
		if got := SanitizeAttachmentFilename(in, "fallback.bin"); got != want {
			t.Errorf("SanitizeAttachmentFilename(%q) = %q, want %q", in, got, want)
		}
	}
}
