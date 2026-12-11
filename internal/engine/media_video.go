package engine

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	ffprobeTimeout         = 15 * time.Second
	ffmpegVideoWorkTimeout = 60 * time.Second
)

type videoProbeResult struct {
	DurationSec float64
	Width       int
	Height      int
	HasAudio    bool
}

// EnrichVideoAttachment runs best-effort host ffprobe/ffmpeg inspection on an uploaded draft video:
// records duration/dimensions, extracts up to MaxVideoKeyframes evenly spaced JPEG frames (storing
// the first frame as poster_artifact_id when unset), and optionally transcribes the audio track when
// STT is enabled and the clip duration does not exceed DefaultVideoAudioTranscribeMaxSec.
// Missing ffmpeg/ffprobe binaries degrade cleanly without failing the upload.
func (s *Service) EnrichVideoAttachment(
	ctx context.Context,
	scope domain.AuthScope,
	spaceID string,
	att domain.InputAttachment,
) domain.InputAttachment {
	if att.Kind != domain.AttachmentKindVideo || strings.TrimSpace(att.ArtifactID) == "" {
		return att
	}
	ffprobePath, hasProbe := exec.LookPath("ffprobe")
	ffmpegPath, hasFFmpeg := exec.LookPath("ffmpeg")
	if hasProbe != nil && hasFFmpeg != nil {
		return att
	}

	_, f, _, err := s.OpenArtifactStream(ctx, scope, att.ArtifactID, spaceID)
	if err != nil {
		obs.Logger(ctx).Warn("open uploaded video for enrichment failed", "artifact_id", att.ArtifactID, "err", err)
		return att
	}
	srcPath := f.Name()
	_ = f.Close() //nolint:errcheck // ffprobe/ffmpeg open path read-only directly

	var probe videoProbeResult
	if hasProbe == nil {
		if p, pErr := probeVideoFile(ctx, ffprobePath, srcPath); pErr == nil {
			probe = p
			if p.DurationSec > 0 {
				att.DurationMS = int64(math.Round(p.DurationSec * 1000))
			}
			if p.Width > 0 && p.Height > 0 {
				att.Width = p.Width
				att.Height = p.Height
			}
		} else {
			obs.Logger(ctx).Warn("ffprobe video inspection failed", "artifact_id", att.ArtifactID, "err", pErr)
		}
	}
	if hasFFmpeg != nil {
		return att
	}

	tmpDir, mkErr := os.MkdirTemp("", "alex-video-*")
	if mkErr != nil {
		return att
	}
	defer func() { _ = os.RemoveAll(tmpDir) }() //nolint:errcheck // remove temporary extracted video frames/audio

	workCtx, cancel := context.WithTimeout(ctx, ffmpegVideoWorkTimeout)
	defer cancel()

	cfg := s.MediaConfig()
	timestamps := sampleVideoTimestamps(probe.DurationSec, cfg.EffectiveMaxVideoKeyframes())
	frameIDs := make([]string, 0, len(timestamps))
	for i, ts := range timestamps {
		if workCtx.Err() != nil {
			break
		}
		framePath := filepath.Join(tmpDir, fmt.Sprintf("frame-%02d.jpg", i+1))
		secArg := strconv.FormatFloat(ts, 'f', 3, 64)
		cmd := exec.CommandContext(
			workCtx,
			ffmpegPath,
			"-y", "-v", "error",
			"-ss", secArg,
			"-i", srcPath,
			"-frames:v", "1",
			"-vf", "scale='min(1024,iw)':-2",
			"-q:v", "4",
			framePath,
		)
		if _, runErr := cmd.CombinedOutput(); runErr != nil {
			continue
		}
		ff, oErr := os.Open(framePath)
		if oErr != nil {
			continue
		}
		frameName := fmt.Sprintf("frame-%02d.jpg", i+1)
		frameAtt, uErr := s.UploadInputAttachment(workCtx, scope, spaceID, frameName, "image/jpeg", "derived", att.ArtifactID, ff, true)
		_ = ff.Close() //nolint:errcheck // close temp frame file
		if uErr != nil {
			continue
		}
		frameIDs = append(frameIDs, frameAtt.ArtifactID)
	}
	if len(frameIDs) > 0 {
		if att.PosterArtifactID == "" {
			att.PosterArtifactID = frameIDs[0]
		}
		att.FrameArtifactIDs = frameIDs
	}

	if probe.HasAudio &&
		cfg.STT.Enabled &&
		strings.TrimSpace(cfg.STT.BaseURL) != "" &&
		(probe.DurationSec <= 0 || probe.DurationSec <= domain.DefaultVideoAudioTranscribeMaxSec) &&
		workCtx.Err() == nil {
		wavPath := filepath.Join(tmpDir, "track.wav")
		cmd := exec.CommandContext(
			workCtx,
			ffmpegPath,
			"-y", "-v", "error",
			"-i", srcPath,
			"-vn", "-ac", "1", "-ar", "16000",
			"-t", strconv.Itoa(domain.DefaultVideoAudioTranscribeMaxSec),
			"-f", "wav",
			wavPath,
		)
		if _, runErr := cmd.CombinedOutput(); runErr == nil {
			meta := s.transcribeAudioFile(workCtx, scope, wavPath, att.Name+".wav", "audio/wav", att.DurationMS)
			att.Transcript = &meta
		}
	}
	return att
}

func probeVideoFile(ctx context.Context, ffprobePath, srcPath string) (videoProbeResult, error) {
	pCtx, cancel := context.WithTimeout(ctx, ffprobeTimeout)
	defer cancel()
	cmd := exec.CommandContext(
		pCtx,
		ffprobePath,
		"-v", "error",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		srcPath,
	)
	out, err := cmd.Output()
	if err != nil {
		return videoProbeResult{}, err
	}
	var payload struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
			Duration  string `json:"duration"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return videoProbeResult{}, err
	}
	var res videoProbeResult
	if d, err := strconv.ParseFloat(strings.TrimSpace(payload.Format.Duration), 64); err == nil && d > 0 && !math.IsNaN(d) && !math.IsInf(d, 0) {
		res.DurationSec = d
	}
	for _, st := range payload.Streams {
		switch st.CodecType {
		case "video":
			if res.Width == 0 && st.Width > 0 && st.Height > 0 {
				res.Width = st.Width
				res.Height = st.Height
			}
			if res.DurationSec == 0 {
				if d, err := strconv.ParseFloat(strings.TrimSpace(st.Duration), 64); err == nil && d > 0 {
					res.DurationSec = d
				}
			}
		case "audio":
			res.HasAudio = true
		}
	}
	return res, nil
}

func sampleVideoTimestamps(durationSec float64, maxFrames int) []float64 {
	if maxFrames <= 0 {
		return nil
	}
	if durationSec <= 1.0 || maxFrames == 1 {
		return []float64{0}
	}
	count := min(maxFrames, max(1, int(math.Ceil(durationSec/2.0))))
	if count == 1 {
		return []float64{0}
	}
	end := math.Max(0, durationSec-0.25)
	step := end / float64(count-1)
	out := make([]float64, 0, count)
	for i := range count {
		out = append(out, math.Min(end, float64(i)*step))
	}
	return out
}
