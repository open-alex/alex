package mcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/mcp"
	"github.com/open-alex/alex/internal/obs"
)

type spyBrainStore struct {
	readCalls  int
	writeCalls int
}

func (s *spyBrainStore) ListDocs(context.Context, domain.AuthScope, string, domain.Visibility) ([]domain.BrainDoc, error) {
	return nil, nil
}
func (s *spyBrainStore) ReadDoc(context.Context, domain.AuthScope, string, domain.Visibility) (domain.BrainDoc, error) {
	s.readCalls++
	return domain.BrainDoc{Path: "spaces/secret/doc.md", SpaceID: "secret", Body: "top secret needle"}, nil
}
func (s *spyBrainStore) WriteDoc(context.Context, domain.AuthScope, domain.BrainDoc) (domain.BrainDoc, error) {
	s.writeCalls++
	return domain.BrainDoc{Path: "ok.md", UpdatedAt: time.Now().UTC()}, nil
}
func (s *spyBrainStore) DeleteDoc(context.Context, domain.AuthScope, string) error { return nil }
func (s *spyBrainStore) SearchDocs(context.Context, domain.AuthScope, string, string, domain.Visibility, int) ([]domain.BrainSearchHit, error) {
	return nil, nil
}

type stubMatterReader struct {
	matters map[string]domain.Matter
}

func (s *stubMatterReader) GetMatter(_ context.Context, _ domain.AuthScope, id string) (domain.Matter, error) {
	m, ok := s.matters[id]
	if !ok {
		return domain.Matter{}, domain.ErrNotFound
	}
	return m, nil
}

type stubUpdatePoster struct {
	calls int
}

func (s *stubUpdatePoster) PostThreadUpdate(_ context.Context, _ domain.AuthScope, in mcp.ThreadUpdateInput) (mcp.ThreadUpdateResult, error) {
	s.calls++
	return mcp.ThreadUpdateResult{EventID: "ev-1", ThreadID: in.ThreadID, Seq: 1}, nil
}

type stubAdminPort struct {
	writeCalls int
}

func (s *stubAdminPort) ListProjects(context.Context, domain.AuthScope, string, bool) ([]mcp.AdminProjectSummary, error) {
	return nil, nil
}
func (s *stubAdminPort) ListRepositories(context.Context, domain.AuthScope, string) ([]mcp.AdminRepositorySummary, error) {
	return nil, nil
}
func (s *stubAdminPort) InspectNodePath(context.Context, domain.AuthScope, string, string, domain.RepoAccessMode) (mcp.AdminInspectPathResult, error) {
	return mcp.AdminInspectPathResult{}, nil
}
func (s *stubAdminPort) ProbeRepoRemote(context.Context, domain.AuthScope, string, string, domain.RepoAccessMode) (mcp.AdminProbeRepoRemoteResult, error) {
	return mcp.AdminProbeRepoRemoteResult{}, nil
}
func (s *stubAdminPort) ListChannels(context.Context, domain.AuthScope, string) ([]mcp.AdminChannelSummary, error) {
	return nil, nil
}
func (s *stubAdminPort) CreateProject(context.Context, domain.AuthScope, mcp.AdminCreateProjectRequest) (mcp.AdminProjectSummary, error) {
	s.writeCalls++
	return mcp.AdminProjectSummary{}, nil
}
func (s *stubAdminPort) RegisterRepository(context.Context, domain.AuthScope, mcp.AdminRegisterRepoRequest) (mcp.AdminRegisterRepoResult, error) {
	s.writeCalls++
	return mcp.AdminRegisterRepoResult{}, nil
}
func (s *stubAdminPort) LinkProjectRepository(context.Context, domain.AuthScope, string, string, string, string, bool) (mcp.AdminProjectSummary, error) {
	s.writeCalls++
	return mcp.AdminProjectSummary{}, nil
}
func (s *stubAdminPort) UnlinkProjectRepository(context.Context, domain.AuthScope, string, string, string) (mcp.AdminProjectSummary, error) {
	s.writeCalls++
	return mcp.AdminProjectSummary{}, nil
}
func (s *stubAdminPort) VerifyRepoBinding(context.Context, domain.AuthScope, string, string, string) (mcp.AdminBindingSummary, error) {
	s.writeCalls++
	return mcp.AdminBindingSummary{}, nil
}
func (s *stubAdminPort) UpdateChannelRouting(context.Context, domain.AuthScope, string, string, mcp.AdminUpdateChannelRoutingRequest) (mcp.AdminChannelSummary, error) {
	s.writeCalls++
	return mcp.AdminChannelSummary{}, nil
}

type stubPinner struct {
	calls int
}

func (s *stubPinner) PinDirective(context.Context, domain.AuthScope, string, string, string) (domain.ContextPack, error) {
	s.calls++
	return domain.ContextPack{Version: 1}, nil
}

func TestMCPSecurityBoundariesW33(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()

	brainSpy := &spyBrainStore{}
	pinner := &stubPinner{}
	stubs := &stubMCPServices{}
	updates := &stubUpdatePoster{}
	admin := &stubAdminPort{}
	matters := &stubMatterReader{
		matters: map[string]domain.Matter{
			"m-own":   {ID: "m-own", SpaceID: "work"},
			"m-other": {ID: "m-other", SpaceID: "personal"},
		},
	}

	gw := mcp.NewGateway(mcp.Deps{
		Brain:          brainSpy,
		Matters:        matters,
		Pinner:         pinner,
		Pitfalls:       stubs,
		Planner:        stubs,
		TimerScheduler: stubs,
		Updates:        updates,
		Admin:          admin,
		Metrics:        obs.NewMetrics(),
	})
	defer func() { _ = gw.Close() }()

	connectWithRC := func(t *testing.T, rc mcp.RunContext) *sdkmcp.ClientSession {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gw.ServeMCP(w, r.WithContext(mcp.WithRunContext(r.Context(), rc)), scope, domain.VisibilityPrivate)
		}))
		t.Cleanup(srv.Close)
		client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "sec-test", Version: "0.1.0"}, nil)
		sess, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{Endpoint: srv.URL, DisableStandaloneSSE: true}, nil)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close() })
		return sess
	}

	// 1. toolBrainWrite replace_text on cross-space path MUST reject BEFORE calling ReadDoc (zero oracle).
	rwWork := connectWithRC(t, mcp.RunContext{
		RunID: "r-rw", SpaceID: "work", MatterID: "m-own", ToolProfile: domain.ToolProfileAdmin,
	})
	res, err := rwWork.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "alex_brain_write",
		Arguments: map[string]any{
			"path":     "spaces/personal/secret.md",
			"mode":     "replace_text",
			"old_text": "top secret needle",
			"body":     "pwned",
		},
	})
	if err == nil && (res == nil || !res.IsError) {
		t.Fatalf("expected cross-space replace_text denied, got res=%+v", res)
	}
	if brainSpy.readCalls != 0 {
		t.Fatalf("cross-space replace_text leaked oracle via ReadDoc (%d calls)", brainSpy.readCalls)
	}

	// 2. Cross-space Matter mutations via alex_context_pin, alex_context_pitfall, alex_plan_steps MUST be denied.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"alex_context_pin", map[string]any{"matter_id": "m-other", "text": "hijack"}},
		{"alex_context_pitfall", map[string]any{"matter_id": "m-other", "tried": "x", "failed_because": "y"}},
		{"alex_plan_steps", map[string]any{"matter_id": "m-other", "steps": []map[string]any{{"name": "s1", "prompt": "p"}}}},
	} {
		r, cErr := rwWork.CallTool(ctx, &sdkmcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if cErr == nil && (r == nil || !r.IsError) {
			t.Fatalf("expected cross-space %s denied, got %+v", tc.name, r)
		}
	}
	if pinner.calls != 0 || stubs.pitfallCalls != 0 || stubs.planCalls != 0 {
		t.Fatalf("cross-space matter writes executed: pin=%d pitfall=%d plan=%d", pinner.calls, stubs.pitfallCalls, stubs.planCalls)
	}

	// 3. ReadOnly run MUST be denied on ALL write tools + admin write tools.
	roWork := connectWithRC(t, mcp.RunContext{
		RunID: "r-ro", SpaceID: "work", MatterID: "m-own", ThreadID: "th-1", ReadOnly: true, ToolProfile: domain.ToolProfileAdmin,
	})
	roWriteCalls := []struct {
		name string
		args map[string]any
	}{
		{"alex_brain_write", map[string]any{"path": "spaces/work/notes.md", "body": "x"}},
		{"alex_context_pin", map[string]any{"matter_id": "m-own", "text": "x"}},
		{"alex_context_pitfall", map[string]any{"matter_id": "m-own", "tried": "x", "failed_because": "y"}},
		{"alex_plan_steps", map[string]any{"matter_id": "m-own", "steps": []map[string]any{{"name": "s1", "prompt": "p"}}}},
		{"alex_post_update", map[string]any{"thread_id": "th-1", "markdown": "hi"}},
		{"alex_cancel_timer", map[string]any{"timer_id": "tm-1"}},
		{"alex_create_project", map[string]any{"slug": "p1", "title": "P1"}},
		{"alex_register_repository", map[string]any{"slug": "r1", "bindings": []map[string]any{{"node_id": "n1", "mount_mode": "attached", "local_path": "/tmp/a"}}}},
		{"alex_link_project_repository", map[string]any{"project_id": "p1", "repository_id": "r1"}},
		{"alex_unlink_project_repository", map[string]any{"project_id": "p1", "repository_id": "r1"}},
		{"alex_verify_repo_binding", map[string]any{"repository_id": "r1", "node_id": "n1"}},
		{"alex_update_channel_routing", map[string]any{"instance_id": "c1"}},
	}
	for _, tc := range roWriteCalls {
		r, cErr := roWork.CallTool(ctx, &sdkmcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if cErr == nil && (r == nil || !r.IsError) {
			t.Fatalf("expected ReadOnly %s denied, got %+v", tc.name, r)
		}
	}
	if brainSpy.writeCalls != 0 || pinner.calls != 0 || updates.calls != 0 || admin.writeCalls != 0 {
		t.Fatalf("ReadOnly write escaped: brain=%d pin=%d updates=%d admin=%d", brainSpy.writeCalls, pinner.calls, updates.calls, admin.writeCalls)
	}
}
