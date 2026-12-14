package mcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/mcp"
	"github.com/open-alex/alex/internal/obs"
)

type spyPermRequester struct {
	calls int
	last  mcp.CapabilityPermissionInput
}

func (s *spyPermRequester) RequestCapabilityPermission(_ context.Context, _ domain.AuthScope, in mcp.CapabilityPermissionInput) (domain.Gate, error) {
	s.calls++
	s.last = in
	return domain.Gate{ID: "gate-perm-1", Kind: domain.GateKindPermissionRequest, State: domain.GateStateOpen}, nil
}

func TestW52ReadOnlyPostUpdateOriginScopeAndPermissionGate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	matters := &stubMatterReader{
		matters: map[string]domain.Matter{
			"m-derived": {
				ID:             "m-derived",
				SpaceID:        "work",
				ThreadID:       "th-child",
				OriginThreadID: "th-origin",
			},
		},
	}
	updates := &stubUpdatePoster{}
	perms := &spyPermRequester{}
	gw := mcp.NewGateway(mcp.Deps{
		Matters:            matters,
		Updates:            updates,
		PermissionRequests: perms,
		Metrics:            obs.NewMetrics(),
	})
	defer func() { _ = gw.Close() }()

	connect := func(vis domain.Visibility, rc mcp.RunContext) *sdkmcp.ClientSession {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gw.ServeMCP(w, r.WithContext(mcp.WithRunContext(r.Context(), rc)), scope, vis)
		}))
		t.Cleanup(srv.Close)
		cli := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test", Version: "1.0"}, nil)
		sess, err := cli.Connect(ctx, &sdkmcp.StreamableClientTransport{Endpoint: srv.URL}, nil)
		if err != nil {
			t.Fatalf("client connect: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close() })
		return sess
	}

	// 1. ReadOnly derived Matter CAN post back to its own OriginThreadID.
	roDerived := connect(domain.VisibilityPrivate, mcp.RunContext{
		RunID: "r-ro-derived", SpaceID: "work", MatterID: "m-derived", ThreadID: "th-child", ReadOnly: true,
	})
	res, err := roDerived.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_post_update",
		Arguments: map[string]any{"thread_id": "th-origin", "markdown": "Review 结论：发现 1 项阻塞"},
	})
	if err != nil || res.IsError || updates.calls != 1 {
		t.Fatalf("expected readonly derived matter origin update to succeed, res=%+v err=%v calls=%d", res, err, updates.calls)
	}

	// 2. ReadOnly derived Matter CANNOT post to its own child thread or an arbitrary thread.
	for _, forbiddenTID := range []string{"th-child", "th-random"} {
		r, cErr := roDerived.CallTool(ctx, &sdkmcp.CallToolParams{
			Name:      "alex_post_update",
			Arguments: map[string]any{"thread_id": forbiddenTID, "markdown": "escape"},
		})
		if cErr == nil && (r == nil || !r.IsError) {
			t.Fatalf("expected readonly alex_post_update to %s denied, got %+v", forbiddenTID, r)
		}
	}
	if updates.calls != 1 {
		t.Fatalf("forbidden readonly post_update escaped: calls=%d", updates.calls)
	}

	// 3. Private run can call alex_request_permission; external_safe cannot.
	privSess := connect(domain.VisibilityPrivate, mcp.RunContext{
		RunID: "r-priv", SpaceID: "work", ThreadID: "th-origin",
	})
	pRes, pErr := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "alex_request_permission",
		Arguments: map[string]any{
			"capability": "feishu_doc_write",
			"title":      "需要授权飞书文档写入权限",
			"reason":     "lark-cli 尚未授权 docx:document",
		},
	})
	if pErr != nil || pRes.IsError || perms.calls != 1 || perms.last.Capability != "feishu_doc_write" {
		t.Fatalf("expected alex_request_permission ok, res=%+v err=%v calls=%d", pRes, pErr, perms.calls)
	}

	extSess := connect(domain.VisibilityExternalSafe, mcp.RunContext{
		RunID: "r-ext", SpaceID: "work", ThreadID: "th-ext",
	})
	eRes, eErr := extSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_request_permission",
		Arguments: map[string]any{"capability": "feishu_doc_write", "reason": "attempt"},
	})
	if eErr == nil && (eRes == nil || !eRes.IsError) {
		t.Fatalf("expected external_safe alex_request_permission denied, got %+v", eRes)
	}
	if perms.calls != 1 {
		t.Fatalf("external_safe call escaped to PermissionRequests: calls=%d", perms.calls)
	}
}
