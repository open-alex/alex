package engine_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestEnrichVideoAttachmentWithHostFFmpeg(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed on host")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed on host")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	clipPath := filepath.Join(tmp, "sample.mp4")
	cmd := exec.CommandContext(ctx, ffmpegPath,
		"-y", "-v", "error",
		"-f", "lavfi", "-i", "color=c=blue:s=320x240:d=2.2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		clipPath,
	)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		t.Skipf("ffmpeg unable to synthesize h264 test clip: %v (%s)", runErr, string(out))
	}

	home, err := fsroot.ResolveHome(filepath.Join(tmp, "home"))
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	t.Cleanup(func() { _ = hubRoot.Close() })

	st, err := sqlite.Open(ctx, filepath.Join(tmp, "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	eng := engine.NewService(st, obs.NewMetrics())
	eng.SetArtifactStore(hubRoot)
	scope := domain.DefaultAuthScope()
	if _, err := eng.CreateSpace(ctx, scope, engine.CreateSpaceInput{
		ID:             "personal",
		Name:           "Personal",
		NodePolicyMode: domain.NodePolicyAll,
	}); err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}

	f, err := os.Open(clipPath)
	if err != nil {
		t.Fatalf("Open clip: %v", err)
	}
	defer func() { _ = f.Close() }()

	uploaded, err := eng.UploadInputAttachment(ctx, scope, "personal", "sample.mp4", "video/mp4", "web", "", f, true)
	if err != nil {
		t.Fatalf("UploadInputAttachment: %v", err)
	}
	enriched := eng.EnrichVideoAttachment(ctx, scope, "personal", uploaded)
	if enriched.Width != 320 || enriched.Height != 240 || enriched.DurationMS < 1800 {
		t.Fatalf("expected probed video dimensions/duration, got %+v", enriched)
	}
	if enriched.PosterArtifactID == "" || len(enriched.FrameArtifactIDs) == 0 || len(enriched.FrameArtifactIDs) > domain.DefaultMaxVideoKeyframes {
		t.Fatalf("expected extracted poster + bounded keyframes, got poster=%q frames=%v", enriched.PosterArtifactID, enriched.FrameArtifactIDs)
	}
}
