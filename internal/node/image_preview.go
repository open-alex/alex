package node

import (
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/open-alex/alex/internal/protocol"
)

// A later turn may put this image beside another, even when it arrives alone.
// Keep the original file and give the executor a bounded copy for viewing.
func modelImage(a *protocol.StagedAttachment) bool {
	if !strings.HasPrefix(strings.ToLower(a.ContentType), "image/") {
		return true
	}
	f, err := os.Open(a.LocalPath)
	if err != nil {
		return true
	}
	defer func() { _ = f.Close() }()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil { // not a recognized raster image
		return true
	}
	const side = 2000
	longest := max(cfg.Width, cfg.Height)
	if longest <= side && a.SizeBytes <= 5<<20 {
		return true
	}
	// Don't decode an arbitrarily large bitmap from a small compressed file.
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 40_000_000/cfg.Height {
		return false
	}
	if _, err = f.Seek(0, 0); err != nil {
		return false
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return false
	}
	size := func(n int) int { return max(1, n*side/max(longest, side)) }
	dst := image.NewRGBA(image.Rect(0, 0, size(cfg.Width), size(cfg.Height)))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	out, err := os.CreateTemp(filepath.Dir(a.LocalPath), ".preview-*.jpg")
	if err != nil {
		return false
	}
	err = jpeg.Encode(out, dst, &jpeg.Options{Quality: 88})
	info, statErr := out.Stat()
	if closeErr := out.Close(); err != nil || closeErr != nil || statErr != nil || info.Size() > 5<<20 {
		_ = os.Remove(out.Name())
		return false
	}
	// Re-staging an earlier attachment must not accumulate copies.
	preview := a.LocalPath + ".preview.jpg"
	if err := os.Rename(out.Name(), preview); err != nil {
		_ = os.Remove(out.Name())
		return false
	}
	a.LocalPath, a.ContentType, a.SizeBytes = preview, "image/jpeg", info.Size()
	return true
}
