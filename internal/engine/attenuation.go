package engine

import (
	"context"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

type matterAttenuation struct {
	RootMatterID           string
	VisibilityCeiling      domain.Visibility
	ReadOnlyLocked         bool
	AllowedToolsRestricted bool
	AllowedTools           []string
}

type attenuationInput struct {
	ParentMatterID   string
	CallerVisibility domain.Visibility
	CallerReadOnly   bool
	CallerRestricted bool
	CallerTools      []string
	OriginVisibility domain.Visibility
	OriginReadOnly   bool
	OriginRestricted bool
	OriginTools      []string
}

// resolveMatterAttenuation computes the monotonically attenuated security ceiling inherited by a
// newly created or forked child Matter from its parent Matter chain, invoking Run, and origin mask.
func (s *Service) resolveMatterAttenuation(ctx context.Context, scope domain.AuthScope, in attenuationInput) matterAttenuation {
	out := matterAttenuation{
		VisibilityCeiling: domain.StricterVisibility(in.CallerVisibility, in.OriginVisibility),
		ReadOnlyLocked:    in.CallerReadOnly || in.OriginReadOnly,
	}
	out.AllowedToolsRestricted, out.AllowedTools = domain.AttenuateAllowedTools(
		in.CallerRestricted, in.CallerTools,
		in.OriginRestricted, in.OriginTools,
	)
	parentID := strings.TrimSpace(in.ParentMatterID)
	if parentID == "" || s.store == nil {
		return out
	}
	parent, err := s.store.Matters().GetMatter(ctx, scope, parentID)
	if err != nil {
		return out
	}
	if strings.TrimSpace(parent.RootMatterID) != "" {
		out.RootMatterID = parent.RootMatterID
	} else {
		out.RootMatterID = parent.ID
	}
	out.VisibilityCeiling = domain.StricterVisibility(out.VisibilityCeiling, parent.VisibilityCeiling)
	out.ReadOnlyLocked = out.ReadOnlyLocked || parent.ReadOnlyLocked
	out.AllowedToolsRestricted, out.AllowedTools = domain.AttenuateAllowedTools(
		out.AllowedToolsRestricted, out.AllowedTools,
		parent.AllowedToolsRestricted, parent.AllowedTools,
	)
	return out
}

func hasVisualAttachment(atts []domain.InputAttachment) bool {
	for _, a := range atts {
		if a.Kind == domain.AttachmentKindImage {
			return true
		}
		if a.Kind == domain.AttachmentKindVideo && len(a.FrameArtifactIDs) > 0 {
			return true
		}
	}
	return false
}
