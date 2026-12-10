package mcp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

type stubArtifactPort struct {
	items map[string]struct {
		meta domain.Artifact
		data []byte
	}
}

func (s *stubArtifactPort) PutArtifact(_ context.Context, scope domain.AuthScope, in ArtifactPutRequest) (domain.Artifact, error) {
	data, err := io.ReadAll(in.Body)
	if err != nil {
		return domain.Artifact{}, err
	}
	art := domain.Artifact{
		ID:         "art-1",
		TenantID:   scope.TenantID,
		SpaceID:    in.SpaceID,
		Visibility: in.Visibility,
		Name:       in.Name,
		MediaType:  in.MediaType,
		SHA256:     "deadbeef",
		SizeBytes:  int64(len(data)),
	}
	s.items[art.ID] = struct {
		meta domain.Artifact
		data []byte
	}{meta: art, data: data}
	return art, nil
}

func (s *stubArtifactPort) GetArtifact(_ context.Context, _ domain.AuthScope, id, callerSpaceID string, maxVis domain.Visibility) (domain.Artifact, []byte, error) {
	it, ok := s.items[id]
	if !ok {
		return domain.Artifact{}, nil, domain.ErrNotFound
	}
	if callerSpaceID != "" && it.meta.SpaceID != callerSpaceID {
		return domain.Artifact{}, nil, domain.ErrForbidden
	}
	if !domain.VisibilityAllows(maxVis, it.meta.Visibility) {
		return domain.Artifact{}, nil, domain.ErrForbidden
	}
	return it.meta, bytes.Clone(it.data), nil
}

type stubMatterOpener struct {
	last OpenMatterInput
}

func (s *stubMatterOpener) OpenAgentMatter(_ context.Context, _ domain.AuthScope, in OpenMatterInput) (domain.Matter, domain.Thread, error) {
	s.last = in
	return domain.Matter{ID: "m-child", Title: in.Title, State: domain.MatterStateIntake}, domain.Thread{ID: "t-child"}, nil
}

func TestMCPArtifactToolsAndOpenMatterSpacePinning(t *testing.T) {
	arts := &stubArtifactPort{items: map[string]struct {
		meta domain.Artifact
		data []byte
	}{}}
	opener := &stubMatterOpener{}
	gw := NewGateway(Deps{
		Artifacts:    arts,
		MatterOpener: opener,
		Metrics:      obs.NewMetrics(),
	})
	baseCtx := context.WithValue(context.Background(), reqAuthKey{}, reqAuth{
		scope: domain.AuthScope{TenantID: "default", UserID: "owner"},
		vis:   domain.VisibilitySpace,
	})
	ctxA := WithRunContext(baseCtx, RunContext{SpaceID: "space-a", MatterID: "m-parent", RunID: "r-1"})
	ctxB := WithRunContext(baseCtx, RunContext{SpaceID: "space-b", MatterID: "m-other", RunID: "r-2"})

	// Put artifact bound to space-a succeeds; cross-space override rejected.
	if _, _, err := gw.toolArtifactPut(ctxA, nil, artifactPutInput{Name: "x.txt", Content: "hi", SpaceID: "space-b"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected cross-space artifact put forbidden, got %v", err)
	}
	if _, _, err := gw.toolArtifactPut(ctxA, nil, artifactPutInput{Name: "x.txt", Content: "hi", Visibility: "private"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected visibility escalation forbidden, got %v", err)
	}
	putOut, err := func() (artifactPutOutput, error) {
		_, out, e := gw.toolArtifactPut(ctxA, nil, artifactPutInput{Name: "note.txt", Content: "payload"})
		return out, e
	}()
	if err != nil || putOut.ArtifactID != "art-1" || putOut.SpaceID != "space-a" {
		t.Fatalf("unexpected putOut: %+v err=%v", putOut, err)
	}
	_, getOut, err := gw.toolArtifactGet(ctxA, nil, artifactGetInput{ArtifactID: "art-1"})
	if err != nil || getOut.Content != "payload" {
		t.Fatalf("unexpected getOut: %+v err=%v", getOut, err)
	}
	if _, _, err := gw.toolArtifactGet(ctxB, nil, artifactGetInput{ArtifactID: "art-1"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected cross-space artifact get forbidden, got %v", err)
	}

	// toolOpenMatter blocks cross-space creation and forwards parent_matter_id.
	if _, _, err := gw.toolOpenMatter(ctxA, nil, openMatterInput{Title: "bad", SpaceID: "space-b"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected cross-space open_matter forbidden, got %v", err)
	}
	if _, _, err := gw.toolOpenMatter(ctxA, nil, openMatterInput{Title: "subtask", ProjectID: "p-1", RepoIDs: []string{"r-1"}, PreferredNodeID: "node-b"}); err != nil {
		t.Fatalf("toolOpenMatter failed: %v", err)
	}
	if opener.last.ParentMatterID != "m-parent" || opener.last.SpaceID != "space-a" || opener.last.PreferredNodeID != "node-b" {
		t.Fatalf("unexpected forwarded OpenMatterInput: %+v", opener.last)
	}
}
