package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/gif"  // decode GIF dimensions on image upload
	_ "image/jpeg" // decode JPEG dimensions on image upload
	_ "image/png"  // decode PNG dimensions on image upload
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// ArtifactStreamStore optionally extends ArtifactBlobStore with streaming file open and blob removal
// (implemented by *fsroot.HubRoot).
type ArtifactStreamStore interface {
	OpenArtifact(relPath string) (*os.File, os.FileInfo, error)
	RemoveArtifact(relPath string) error
}

// MediaConfig returns a snapshot of the Hub's non-secret inbound multimedia limits and STT settings.
func (s *Service) MediaConfig() domain.MediaConfig {
	s.triageMu.RLock()
	defer s.triageMu.RUnlock()
	return s.mediaCfg
}

// SetMediaConfig replaces the live non-secret inbound multimedia configuration without restarting Hub.
func (s *Service) SetMediaConfig(cfg domain.MediaConfig) {
	s.triageMu.Lock()
	s.mediaCfg = cfg
	s.triageMu.Unlock()
}

// UploadInputAttachment streams an uploaded file or channel media payload into Hub private Artifact storage,
// sniffs canonical MIME magic bytes (ignoring unsafe client claims), detects raster image dimensions when
// possible, marks draft uploads with DraftArtifactTTL when isDraft is true, and returns the normalized
// InputAttachment metadata reference.
func (s *Service) UploadInputAttachment(
	ctx context.Context,
	scope domain.AuthScope,
	spaceID, filename, declaredMediaType, origin, sourceKey string,
	body io.Reader,
	isDraft bool,
) (domain.InputAttachment, error) {
	if s.artifactStore == nil {
		return domain.InputAttachment{}, fmt.Errorf("artifact store is not configured")
	}
	if body == nil {
		return domain.InputAttachment{}, fmt.Errorf("%w: body is required", domain.ErrInvalidInput)
	}
	cleanName := domain.SanitizeAttachmentFilename(filename, "attachment.bin")
	headBuf := make([]byte, 8192)
	nHead, readErr := io.ReadFull(body, headBuf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return domain.InputAttachment{}, fmt.Errorf("attachment.sniff: %w", readErr)
	}
	head := headBuf[:nHead]
	if nHead == 0 {
		return domain.InputAttachment{}, fmt.Errorf("%w: empty attachment", domain.ErrInvalidInput)
	}

	sniffed := domain.SniffAttachmentMediaType(cleanName, declaredMediaType, head)
	kind := domain.ClassifyAttachmentKind(sniffed, cleanName)
	cfg := s.MediaConfig()
	maxBytes := cfg.EffectiveMaxFileBytes()
	if kind == domain.AttachmentKindVideo {
		maxBytes = cfg.EffectiveMaxVideoBytes()
	}

	var width, height int
	if kind == domain.AttachmentKindImage {
		if ic, _, err := image.DecodeConfig(bytes.NewReader(head)); err == nil && ic.Width > 0 && ic.Height > 0 {
			width, height = ic.Width, ic.Height
		}
	}

	var expiresAt *time.Time
	if isDraft {
		exp := s.now().Add(domain.DraftArtifactTTL)
		expiresAt = &exp
	}

	art, err := s.putArtifactBounded(ctx, scope, PutArtifactInput{
		SpaceID:    spaceID,
		Visibility: domain.VisibilityPrivate,
		Name:       cleanName,
		MediaType:  sniffed,
		Body:       io.MultiReader(bytes.NewReader(head), body),
		ExpiresAt:  expiresAt,
	}, maxBytes)
	if err != nil {
		return domain.InputAttachment{}, err
	}

	att := domain.InputAttachment{
		ArtifactID: art.ID,
		Kind:       kind,
		Name:       art.Name,
		MediaType:  art.MediaType,
		SizeBytes:  art.SizeBytes,
		SHA256:     art.SHA256,
		Width:      width,
		Height:     height,
		SourceKey:  strings.TrimSpace(sourceKey),
		Origin:     strings.TrimSpace(origin),
	}
	if att.Origin == "" {
		att.Origin = "web"
	}
	return att, nil
}

// OpenArtifactStream verifies tenant, optional callerSpaceID pinning, and expiration, then opens
// the underlying blob read-only for streaming HTTP delivery (with Range support).
func (s *Service) OpenArtifactStream(ctx context.Context, scope domain.AuthScope, id, callerSpaceID string) (domain.Artifact, *os.File, os.FileInfo, error) {
	ss, ok := s.artifactStore.(ArtifactStreamStore)
	if !ok || ss == nil {
		return domain.Artifact{}, nil, nil, fmt.Errorf("artifact streaming store is not configured")
	}
	art, err := s.store.Artifacts().GetArtifact(ctx, scope, strings.TrimSpace(id))
	if err != nil {
		return domain.Artifact{}, nil, nil, err
	}
	if cs := strings.TrimSpace(callerSpaceID); cs != "" && art.SpaceID != cs {
		return domain.Artifact{}, nil, nil, fmt.Errorf("%w: cross-space artifact read denied", domain.ErrForbidden)
	}
	if art.ExpiresAt != nil && s.now().After(*art.ExpiresAt) {
		return domain.Artifact{}, nil, nil, fmt.Errorf("%w: artifact expired", domain.ErrNotFound)
	}
	f, info, err := ss.OpenArtifact(art.BlobRelPath)
	if err != nil {
		return domain.Artifact{}, nil, nil, fmt.Errorf("artifact.open: %w", err)
	}
	return art, f, info, nil
}

// OpenRunArtifactStream authorizes a Node using a run-scoped ephemeral token to pull strictly the
// artifact IDs bound to runID inside the same tenant and space.
func (s *Service) OpenRunArtifactStream(ctx context.Context, scope domain.AuthScope, runID, callerSpaceID, artifactID string) (domain.Artifact, *os.File, os.FileInfo, error) {
	ok, err := s.store.Artifacts().HasArtifactRef(ctx, scope, "run", strings.TrimSpace(runID), strings.TrimSpace(artifactID))
	if err != nil {
		return domain.Artifact{}, nil, nil, err
	}
	if !ok {
		return domain.Artifact{}, nil, nil, fmt.Errorf("%w: artifact %q is not attached to run %q", domain.ErrForbidden, artifactID, runID)
	}
	return s.OpenArtifactStream(ctx, scope, artifactID, callerSpaceID)
}

// resolveInputAttachments validates caller-supplied attachment metadata against persisted same-space
// Artifact records so clients can never spoof size, sha256, media_type, or steal cross-space blobs.
func (s *Service) resolveInputAttachments(ctx context.Context, tx domain.Repos, scope domain.AuthScope, spaceID string, raw []domain.InputAttachment) ([]domain.InputAttachment, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	cfg := s.MediaConfig()
	if len(raw) > cfg.EffectiveMaxAttachments() {
		return nil, fmt.Errorf("%w: at most %d attachments allowed per message", domain.ErrInvalidInput, cfg.EffectiveMaxAttachments())
	}
	now := s.now()
	var totalBytes int64
	out := make([]domain.InputAttachment, 0, len(raw))
	for _, in := range raw {
		aid := strings.TrimSpace(in.ArtifactID)
		if aid == "" {
			return nil, fmt.Errorf("%w: attachment artifact_id is required", domain.ErrInvalidInput)
		}
		art, err := tx.Artifacts().GetArtifact(ctx, scope, aid)
		if err != nil {
			return nil, fmt.Errorf("attachment %s: %w", aid, err)
		}
		if art.SpaceID != spaceID {
			return nil, fmt.Errorf("%w: cross-space attachment %q denied", domain.ErrForbidden, aid)
		}
		if art.ExpiresAt != nil && now.After(*art.ExpiresAt) {
			return nil, fmt.Errorf("%w: draft attachment %q expired; please upload again", domain.ErrInvalidInput, aid)
		}
		totalBytes += art.SizeBytes
		maxTotal := max(domain.MaxTotalAttachmentBytes, cfg.EffectiveMaxVideoBytes())
		if totalBytes > maxTotal {
			return nil, fmt.Errorf("%w: total attachment size exceeds limit", domain.ErrInvalidInput)
		}
		kind := in.Kind
		if kind != domain.AttachmentKindForward {
			kind = domain.ClassifyAttachmentKind(art.MediaType, art.Name)
		}
		var posterID string
		if pid := strings.TrimSpace(in.PosterArtifactID); pid != "" {
			if pArt, pErr := tx.Artifacts().GetArtifact(ctx, scope, pid); pErr == nil && pArt.SpaceID == spaceID {
				posterID = pArt.ID
			}
		}
		var frameIDs []string
		for _, fid := range in.FrameArtifactIDs {
			cleanF := strings.TrimSpace(fid)
			if cleanF == "" {
				continue
			}
			if fArt, fErr := tx.Artifacts().GetArtifact(ctx, scope, cleanF); fErr == nil && fArt.SpaceID == spaceID {
				frameIDs = append(frameIDs, fArt.ID)
			}
		}
		var tr *domain.TranscriptMeta
		if in.Transcript != nil {
			cp := *in.Transcript
			tr = &cp
		}
		out = append(out, domain.InputAttachment{
			ArtifactID:       art.ID,
			Kind:             kind,
			Name:             art.Name,
			MediaType:        art.MediaType,
			SizeBytes:        art.SizeBytes,
			SHA256:           art.SHA256,
			Width:            in.Width,
			Height:           in.Height,
			DurationMS:       in.DurationMS,
			PosterArtifactID: posterID,
			FrameArtifactIDs: frameIDs,
			Transcript:       tr,
			SourceKey:        strings.TrimSpace(in.SourceKey),
			Origin:           strings.TrimSpace(in.Origin),
			ForwardCount:     in.ForwardCount,
			ForwardPreview:   slices.Clone(in.ForwardPreview),
		})
	}
	return out, nil
}

func bindAttachmentsTx(ctx context.Context, tx domain.Repos, scope domain.AuthScope, ownerKind, ownerID string, atts []domain.InputAttachment, now time.Time) error {
	if len(atts) == 0 {
		return nil
	}
	ids := collectAttachmentArtifactIDs(atts)
	if len(ids) == 0 {
		return nil
	}
	if err := tx.Artifacts().AddArtifactRefs(ctx, scope, ownerKind, ownerID, ids, now); err != nil {
		return err
	}
	return tx.Artifacts().ClearArtifactExpiry(ctx, scope, ids)
}

func collectAttachmentArtifactIDs(atts []domain.InputAttachment) []string {
	var ids []string
	for _, a := range atts {
		ids = append(ids, a.AllArtifactIDs()...)
	}
	return ids
}

// buildRunAttachmentSpecs flattens primary attachments plus derived video keyframes into deterministic
// relative paths staged read-only under $ALEX_HOME/nodes/<id>/runtime/runs/<run_id>/attachments/.
func buildRunAttachmentSpecs(ctx context.Context, store domain.Store, scope domain.AuthScope, atts []domain.InputAttachment) []domain.RunAttachmentSpec {
	if len(atts) == 0 {
		return nil
	}
	out := make([]domain.RunAttachmentSpec, 0, len(atts))
	for i, a := range atts {
		safe := domain.SanitizeAttachmentFilename(a.Name, fmt.Sprintf("item-%02d.bin", i+1))
		spec := domain.RunAttachmentSpec{
			ArtifactID: a.ArtifactID,
			Kind:       string(a.Kind),
			Name:       a.Name,
			MediaType:  a.MediaType,
			SizeBytes:  a.SizeBytes,
			SHA256:     a.SHA256,
			RelName:    fmt.Sprintf("%02d-%s", i+1, safe),
			DurationMS: a.DurationMS,
		}
		if a.Transcript != nil {
			spec.TranscriptStatus = a.Transcript.Status
			spec.TranscriptText = a.Transcript.Text
		}
		out = append(out, spec)
		for fi, fid := range a.FrameArtifactIDs {
			fArt, err := store.Artifacts().GetArtifact(ctx, scope, fid)
			if err != nil {
				continue
			}
			out = append(out, domain.RunAttachmentSpec{
				ArtifactID:       fArt.ID,
				Kind:             string(domain.AttachmentKindImage),
				Name:             fArt.Name,
				MediaType:        fArt.MediaType,
				SizeBytes:        fArt.SizeBytes,
				SHA256:           fArt.SHA256,
				RelName:          fmt.Sprintf("frames/%02d-f%02d.jpg", i+1, fi+1),
				IsDerivedFrame:   true,
				ParentArtifactID: a.ArtifactID,
			})
		}
	}
	return out
}

// PruneExpiredDraftArtifacts deletes unreferenced expired draft attachment rows and their blob files.
func (s *Service) PruneExpiredDraftArtifacts(ctx context.Context, limit int) int {
	items, err := s.store.Artifacts().ListExpiredUnreferencedArtifacts(ctx, s.now(), limit)
	if err != nil || len(items) == 0 {
		return 0
	}
	ss, hasStreamStore := s.artifactStore.(ArtifactStreamStore)
	if !hasStreamStore {
		ss = nil
	}
	removed := 0
	for _, art := range items {
		scope := domain.AuthScope{TenantID: art.TenantID, UserID: domain.DefaultOwnerUserID}
		if dErr := s.store.Artifacts().DeleteArtifact(ctx, scope, art.ID); dErr != nil {
			obs.Logger(ctx).Warn("delete expired draft artifact row failed", "artifact_id", art.ID, "err", dErr)
			continue
		}
		if ss != nil {
			if rErr := ss.RemoveArtifact(art.BlobRelPath); rErr != nil {
				obs.Logger(ctx).Warn("remove expired draft artifact blob failed", "artifact_id", art.ID, "err", rErr)
			}
		}
		removed++
	}
	return removed
}

func nodeSupportsInputAttachments(n domain.Node) bool {
	return slices.Contains(n.Capabilities, domain.NodeCapInputAttachments)
}
