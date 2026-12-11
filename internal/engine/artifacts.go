package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
)

// ArtifactBlobStore is the narrow storage port satisfied by *fsroot.HubRoot for Hub-mediated transfer blobs.
type ArtifactBlobStore interface {
	WriteArtifact(id string, createdAt time.Time, src io.Reader, maxBytes int64) (relPath, shaHex string, size int64, err error)
	ReadArtifact(relPath string, maxBytes int64) ([]byte, error)
}

// SetArtifactStore configures the Hub filesystem root used to persist cross-node transfer artifacts.
func (s *Service) SetArtifactStore(store ArtifactBlobStore) {
	s.artifactStore = store
}

// PutArtifactInput carries metadata and a bounded reader for a Hub-mediated cross-node transfer artifact.
type PutArtifactInput struct {
	SpaceID    string
	ProjectID  string
	MatterID   string
	RunID      string
	Visibility domain.Visibility
	Name       string
	MediaType  string
	Body       io.Reader
	ExpiresAt  *time.Time
}

// PutArtifact streams up to domain.MaxArtifactBytes (16 MiB) into Hub blob storage with SHA-256 verification
// and persists its Space-scoped metadata row. Per M2.9 decision #5, same-space cross-node artifact transfer
// stays direct pass-through with audit logging even when space.lock_node_boundary = true.
func (s *Service) PutArtifact(ctx context.Context, scope domain.AuthScope, in PutArtifactInput) (domain.Artifact, error) {
	return s.putArtifactBounded(ctx, scope, in, domain.MaxArtifactBytes)
}

func (s *Service) putArtifactBounded(ctx context.Context, scope domain.AuthScope, in PutArtifactInput, maxBytes int64) (domain.Artifact, error) {
	if maxBytes <= 0 {
		maxBytes = domain.MaxArtifactBytes
	}
	if s.artifactStore == nil {
		return domain.Artifact{}, fmt.Errorf("artifact store is not configured")
	}
	spaceID := strings.TrimSpace(in.SpaceID)
	if spaceID == "" {
		return domain.Artifact{}, fmt.Errorf("%w: space_id is required", domain.ErrInvalidInput)
	}
	if _, err := s.store.Spaces().GetSpace(ctx, scope, spaceID); err != nil {
		return domain.Artifact{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > 200 || strings.ContainsAny(name, "/\\\x00") {
		return domain.Artifact{}, fmt.Errorf("%w: artifact name must be 1..200 chars without path separators", domain.ErrInvalidInput)
	}
	if in.Body == nil {
		return domain.Artifact{}, fmt.Errorf("%w: artifact body is required", domain.ErrInvalidInput)
	}
	if pid := strings.TrimSpace(in.ProjectID); pid != "" {
		p, err := s.store.Projects().GetProject(ctx, scope, pid)
		if err != nil {
			return domain.Artifact{}, err
		}
		if p.SpaceID != spaceID {
			return domain.Artifact{}, fmt.Errorf("%w: project %q belongs to a different space", domain.ErrForbidden, pid)
		}
	}
	if mid := strings.TrimSpace(in.MatterID); mid != "" {
		m, err := s.store.Matters().GetMatter(ctx, scope, mid)
		if err != nil {
			return domain.Artifact{}, err
		}
		if m.SpaceID != spaceID {
			return domain.Artifact{}, fmt.Errorf("%w: matter %q belongs to a different space", domain.ErrForbidden, mid)
		}
	}
	vis := in.Visibility
	if vis == "" {
		vis = domain.VisibilityPrivate
	}
	if len(domain.AllowedVisibilities(vis)) == 0 {
		return domain.Artifact{}, fmt.Errorf("%w: invalid visibility %q", domain.ErrInvalidInput, vis)
	}
	mt := strings.TrimSpace(in.MediaType)
	if mt == "" {
		mt = "application/octet-stream"
	}
	if len(mt) > 128 {
		return domain.Artifact{}, fmt.Errorf("%w: media_type exceeds 128 chars", domain.ErrInvalidInput)
	}

	now := s.now()
	id := domain.NewID()
	relPath, shaHex, size, err := s.artifactStore.WriteArtifact(id, now, in.Body, maxBytes)
	if err != nil {
		if errors.Is(err, fsroot.ErrPayloadTooLarge) {
			return domain.Artifact{}, fmt.Errorf("%w: artifact exceeds maximum size of %d bytes", domain.ErrInvalidInput, maxBytes)
		}
		return domain.Artifact{}, fmt.Errorf("artifact.write: %w", err)
	}
	art := domain.Artifact{
		ID:          id,
		TenantID:    scope.TenantID,
		SpaceID:     spaceID,
		ProjectID:   strings.TrimSpace(in.ProjectID),
		MatterID:    strings.TrimSpace(in.MatterID),
		RunID:       strings.TrimSpace(in.RunID),
		Visibility:  vis,
		Name:        name,
		MediaType:   mt,
		BlobRelPath: relPath,
		SHA256:      shaHex,
		SizeBytes:   size,
		CreatedAt:   now,
		ExpiresAt:   in.ExpiresAt,
	}
	if err := s.store.WithTx(ctx, func(txCtx context.Context, tx domain.Repos) error {
		if cErr := tx.Artifacts().CreateArtifact(txCtx, scope, art); cErr != nil {
			return cErr
		}
		return appendSpaceAuditEvent(txCtx, tx, scope, spaceID, "decision.artifact.stored",
			fmt.Sprintf("artifact %q stored (%d bytes, sha256=%s)", name, size, shaHex[:12]),
			map[string]any{
				"artifact_id": id,
				"matter_id":   art.MatterID,
				"run_id":      art.RunID,
				"visibility":  string(vis),
				"media_type":  mt,
				"size_bytes":  size,
				"sha256":      shaHex,
			}, now)
	}); err != nil {
		return domain.Artifact{}, err
	}
	return art, nil
}

// GetArtifact verifies tenant, optional callerSpaceID pinning, and visibility ceiling, reads the blob,
// validates its SHA-256 digest against the metadata row, and emits a `decision.artifact.read` audit record.
func (s *Service) GetArtifact(ctx context.Context, scope domain.AuthScope, id, callerSpaceID string, maxVis domain.Visibility) (domain.Artifact, []byte, error) {
	if s.artifactStore == nil {
		return domain.Artifact{}, nil, fmt.Errorf("artifact store is not configured")
	}
	art, err := s.store.Artifacts().GetArtifact(ctx, scope, strings.TrimSpace(id))
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	if cs := strings.TrimSpace(callerSpaceID); cs != "" && art.SpaceID != cs {
		return domain.Artifact{}, nil, fmt.Errorf("%w: cross-space artifact read denied", domain.ErrForbidden)
	}
	if maxVis != "" && !domain.VisibilityAllows(maxVis, art.Visibility) {
		return domain.Artifact{}, nil, fmt.Errorf("%w: artifact visibility %q exceeds caller ceiling %q", domain.ErrForbidden, art.Visibility, maxVis)
	}
	if art.ExpiresAt != nil && s.now().After(*art.ExpiresAt) {
		return domain.Artifact{}, nil, fmt.Errorf("%w: artifact expired", domain.ErrNotFound)
	}
	data, err := s.artifactStore.ReadArtifact(art.BlobRelPath, domain.MaxArtifactBytes)
	if err != nil {
		return domain.Artifact{}, nil, fmt.Errorf("artifact.read: %w", err)
	}
	sum := sha256.Sum256(data)
	actualHex := hex.EncodeToString(sum[:])
	if actualHex != art.SHA256 {
		return domain.Artifact{}, nil, fmt.Errorf("artifact integrity mismatch for %s (expected %s, got %s)", art.ID, art.SHA256, actualHex)
	}
	if aErr := appendSpaceAuditEvent(ctx, s.store, scope, art.SpaceID, "decision.artifact.read",
		fmt.Sprintf("artifact %q read (%d bytes)", art.Name, art.SizeBytes),
		map[string]any{"artifact_id": art.ID, "matter_id": art.MatterID, "size_bytes": art.SizeBytes}, s.now()); aErr != nil {
		obs.Logger(ctx).Warn("append artifact read audit failed", "artifact_id", art.ID, "err", aErr)
	}
	return art, data, nil
}

// ListArtifactsByMatter lists transfer artifacts attached to matterID.
func (s *Service) ListArtifactsByMatter(ctx context.Context, scope domain.AuthScope, matterID string, maxVis domain.Visibility, limit int) ([]domain.Artifact, error) {
	items, err := s.store.Artifacts().ListArtifactsByMatter(ctx, scope, strings.TrimSpace(matterID), limit)
	if err != nil {
		return nil, err
	}
	if maxVis == "" {
		return items, nil
	}
	out := make([]domain.Artifact, 0, len(items))
	for _, it := range items {
		if domain.VisibilityAllows(maxVis, it.Visibility) {
			out = append(out, it)
		}
	}
	return out, nil
}
