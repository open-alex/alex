package mcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/mcp"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/fsroot"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

type stubMCPServices struct {
	pitfallCalls int
	planCalls    int
	openCalls    int
	lastOpen     mcp.OpenMatterInput
	secretCalls  int
	timerCalls   int
	lastWakeup   mcp.ScheduleWakeupInput
}

func (s *stubMCPServices) ScheduleWakeup(_ context.Context, _ domain.AuthScope, in mcp.ScheduleWakeupInput) (domain.Timer, error) {
	s.timerCalls++
	s.lastWakeup = in
	return domain.Timer{
		ID:          "tm-wakeup-1",
		Kind:        "thread.wakeup",
		CancelOnKey: "thread:" + in.ThreadID,
		FireAt:      time.Now().UTC().Add(time.Minute),
	}, nil
}

func (s *stubMCPServices) CancelTimers(_ context.Context, _ domain.AuthScope, _, _, _ string) (int64, error) {
	return 1, nil
}

func (s *stubMCPServices) ListTimers(_ context.Context, _ domain.AuthScope, threadID string) ([]mcp.ScheduledTimerSummary, error) {
	return []mcp.ScheduledTimerSummary{{
		TimerID:  "tm-wakeup-1",
		ThreadID: threadID,
		Prompt:   "recheck CI",
	}}, nil
}

func (s *stubMCPServices) OpenAgentMatter(_ context.Context, _ domain.AuthScope, in mcp.OpenMatterInput) (domain.Matter, domain.Thread, error) {
	s.openCalls++
	s.lastOpen = in
	return domain.Matter{
		ID:             "m-opened-1",
		ThreadID:       "th-opened-1",
		OriginThreadID: in.ThreadID,
		OriginTurnID:   in.OriginTurnID,
		Title:          in.Title,
		State:          domain.MatterStateIntake,
	}, domain.Thread{ID: "th-opened-1", Kind: domain.ThreadKindMatter, Title: in.Title}, nil
}

func (s *stubMCPServices) RecordPitfall(_ context.Context, _ domain.AuthScope, _ string, p domain.Pitfall) (domain.ContextPack, error) {
	s.pitfallCalls++
	return domain.ContextPack{Version: 2, Pitfalls: []domain.Pitfall{p}}, nil
}

func (s *stubMCPServices) PlanAgentSteps(_ context.Context, _ domain.AuthScope, _ string, specs []mcp.StepPlanInput) (int, int, error) {
	s.planCalls++
	return len(specs), 1, nil
}

func (s *stubMCPServices) RequestSecretGrant(_ context.Context, scope domain.AuthScope, matterID, spaceID, secretName, _ string) (domain.Gate, error) {
	s.secretCalls++
	return domain.Gate{
		ID:       "gate-secret-1",
		TenantID: scope.TenantID,
		SpaceID:  spaceID,
		MatterID: matterID,
		Kind:     domain.GateKindSecretGrant,
		Title:    "Grant " + secretName,
	}, nil
}

func TestMCPOfficialSDKVisibilityBrainAndExternalProxy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() { _ = hubRoot.Close() }()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	brain := fsroot.NewBrainStore(hubRoot)
	scope := domain.DefaultAuthScope()
	_ = st.Events().AppendEvent(ctx, scope, domain.Event{
		SpaceID:    "personal",
		Visibility: domain.VisibilityPrivate,
		Source:     "incident",
		Kind:       "secret",
		Summary:    "SecretProductionPassword leak check",
	})
	_ = st.Events().AppendEvent(ctx, scope, domain.Event{
		SpaceID:    "personal",
		Visibility: domain.VisibilityExternalSafe,
		Source:     "docs",
		Kind:       "faq",
		Summary:    "PublicServiceGuide leak check",
	})
	if _, err := brain.WriteDoc(ctx, scope, domain.BrainDoc{
		SpaceID:    "personal",
		Category:   "adrs",
		Slug:       "001-coding-rule",
		Title:      "Strict Coding Rule",
		Visibility: domain.VisibilityPrivate,
		Body:       "Always put magic marker ALEX_BRAIN_MARKER_42 in generated files.",
	}); err != nil {
		t.Fatalf("WriteDoc private: %v", err)
	}
	if _, err := brain.WriteDoc(ctx, scope, domain.BrainDoc{
		SpaceID:    "personal",
		Category:   "knowledge",
		Slug:       "public-faq",
		Title:      "Public FAQ",
		Visibility: domain.VisibilityExternalSafe,
		Body:       "PublicServiceGuide brain checklist.",
	}); err != nil {
		t.Fatalf("WriteDoc public: %v", err)
	}

	// Start a mock upstream external MCP server using the official SDK!
	upstream := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "upstream-ops", Version: "1.0.0"}, nil)
	type pingIn struct {
		Host string `json:"host"`
	}
	type pingOut struct {
		Reply string `json:"reply"`
	}
	sdkmcp.AddTool(upstream, &sdkmcp.Tool{
		Name:        "ping_host",
		Description: "Ping an infrastructure host",
	}, func(_ context.Context, _ *sdkmcp.CallToolRequest, in pingIn) (*sdkmcp.CallToolResult, pingOut, error) {
		return nil, pingOut{Reply: "pong:" + in.Host}, nil
	})
	upSrv := httptest.NewServer(sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server {
		return upstream
	}, &sdkmcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	defer upSrv.Close()

	secretStore, err := vault.OpenFileSecretStore(hubRoot)
	if err != nil {
		t.Fatalf("OpenFileSecretStore: %v", err)
	}
	if err := secretStore.PutSecret(ctx, scope, "personal", "GITHUB_TOKEN", "CI token", []byte("ghp_SUPER_SECRET_NEVER_LEAK")); err != nil {
		t.Fatalf("PutSecret: %v", err)
	}
	stubs := &stubMCPServices{}

	gw := mcp.NewGateway(mcp.Deps{
		Events:         st.Events(),
		Matters:        &stubMatterReader{matters: map[string]domain.Matter{"m-1": {ID: "m-1", SpaceID: "personal"}}},
		Brain:          brain,
		Secrets:        secretStore,
		Pitfalls:       stubs,
		Planner:        stubs,
		MatterOpener:   stubs,
		TimerScheduler: stubs,
		SecretGrants:   stubs,
		Metrics:        obs.NewMetrics(),
		WriteHTML: func(relPath string, data []byte) error {
			return hubRoot.WriteAtomic(relPath, data, 0o600)
		},
	})
	defer func() { _ = gw.Close() }()

	info, err := gw.RegisterExternalServer(ctx, scope, mcp.ExternalServerConfig{
		Name:         "ops",
		URL:          upSrv.URL,
		ExternalSafe: false,
	})
	if err != nil || len(info.Tools) != 1 || info.Tools[0] != "ops__ping_host" {
		t.Fatalf("RegisterExternalServer got %+v err=%v", info, err)
	}

	// Mount Hub MCP gateway under an httptest server that reads visibility from X-Alex-Visibility.
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vis := domain.Visibility(r.Header.Get("X-Alex-Visibility"))
		req := r.WithContext(mcp.WithRunContext(r.Context(), mcp.RunContext{
			ThreadID: "th-main-ctx",
			TurnID:   "turn-42",
			SpaceID:  "personal",
		}))
		gw.ServeMCP(w, req, scope, vis)
	}))
	defer hubSrv.Close()

	connectWithVis := func(vis domain.Visibility) *sdkmcp.ClientSession {
		t.Helper()
		client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
		tr := &sdkmcp.StreamableClientTransport{
			Endpoint:             hubSrv.URL,
			DisableStandaloneSSE: true,
			HTTPClient: &http.Client{
				Transport: headerRT{base: http.DefaultTransport, key: "X-Alex-Visibility", val: string(vis)},
			},
		}
		sess, err := client.Connect(ctx, tr, nil)
		if err != nil {
			t.Fatalf("connect MCP (%s): %v", vis, err)
		}
		t.Cleanup(func() { _ = sess.Close() })
		return sess
	}

	// 1. external_safe session must NOT see private tools or private upstream proxy tools.
	extSess := connectWithVis(domain.VisibilityExternalSafe)
	extTools, err := extSess.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ext ListTools: %v", err)
	}
	for _, tool := range extTools.Tools {
		switch tool.Name {
		case "alex_open_matter", "alex_schedule_wakeup", "alex_cancel_timer", "alex_list_timers", "alex_publish_html", "alex_brain_write", "alex_context_pitfall", "alex_plan_steps", "alex_secret_use", "ops__ping_host":
			t.Fatalf("external_safe tools/list leaked private tool %q", tool.Name)
		}
	}

	// Calling alex_context_search as external_safe must physically filter BOTH events and brain/.
	extSearch, err := extSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_context_search",
		Arguments: map[string]any{"query": "PublicServiceGuide"},
	})
	if err != nil || extSearch.IsError {
		t.Fatalf("ext search failed: %+v err=%v", extSearch, err)
	}
	extText := extractFirstText(extSearch)
	if !strings.Contains(extText, "PublicServiceGuide") || strings.Contains(extText, "SecretProductionPassword") || strings.Contains(extText, "ALEX_BRAIN_MARKER_42") {
		t.Fatalf("unexpected external_safe search result: %s", extText)
	}

	// 2. Private session can search brain/, call proxied ops__ping_host, and publish rendered HTML!
	privSess := connectWithVis(domain.VisibilityPrivate)
	privSearch, err := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_context_search",
		Arguments: map[string]any{"query": "ALEX_BRAIN_MARKER_42"},
	})
	if err != nil || privSearch.IsError || !strings.Contains(extractFirstText(privSearch), "001-coding-rule") {
		t.Fatalf("private brain search failed: %+v err=%v", privSearch, err)
	}

	proxyRes, err := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "ops__ping_host",
		Arguments: map[string]any{"host": "db-01"},
	})
	if err != nil || proxyRes.IsError || !strings.Contains(extractFirstText(proxyRes), "pong:db-01") {
		t.Fatalf("external MCP proxy call failed: %+v err=%v", proxyRes, err)
	}

	pubRes, err := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_publish_html",
		Arguments: map[string]any{"title": "ADR Design", "body": "## Heading\n\n- item 1\n- **bold**"},
	})
	if err != nil || pubRes.IsError || !strings.Contains(extractFirstText(pubRes), "/p/") {
		t.Fatalf("publish html failed: %+v err=%v", pubRes, err)
	}

	// 3. Agent-emergent tools: alex_context_pitfall, alex_plan_steps, and alex_secret_use (never leaks plaintext).
	pitRes, err := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "alex_context_pitfall",
		Arguments: map[string]any{
			"matter_id":      "m-1",
			"tried":          "AutoMigrate",
			"failed_because": "mutates DDL implicitly",
		},
	})
	if err != nil || pitRes.IsError || stubs.pitfallCalls != 1 {
		t.Fatalf("alex_context_pitfall failed: %+v err=%v calls=%d", pitRes, err, stubs.pitfallCalls)
	}

	openRes, err := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "alex_open_matter",
		Arguments: map[string]any{
			"title":  "Investigate cache memory spike",
			"intent": "Find top prefixes missing TTL",
		},
	})
	if err != nil || openRes.IsError || stubs.openCalls != 1 {
		t.Fatalf("alex_open_matter failed: %+v err=%v calls=%d", openRes, err, stubs.openCalls)
	}
	if stubs.lastOpen.ThreadID != "th-main-ctx" || stubs.lastOpen.OriginTurnID != "turn-42" || stubs.lastOpen.SpaceID != "personal" {
		t.Fatalf("expected run context propagated to alex_open_matter, got %+v", stubs.lastOpen)
	}
	if !strings.Contains(extractFirstText(openRes), "/?t=th-opened-1") {
		t.Fatalf("expected web_path in alex_open_matter output, got %s", extractFirstText(openRes))
	}

	planRes, err := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "alex_plan_steps",
		Arguments: map[string]any{
			"matter_id": "m-1",
			"steps": []map[string]any{
				{"name": "investigate", "harness_instance_id": "claude-code", "prompt": "read code", "readonly": true},
				{"name": "implement", "harness_instance_id": "codex", "prompt": "write fix", "depends_on": []string{"investigate"}},
			},
		},
	})
	if err != nil || planRes.IsError || stubs.planCalls != 1 {
		t.Fatalf("alex_plan_steps failed: %+v err=%v calls=%d", planRes, err, stubs.planCalls)
	}

	secRes, err := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "alex_secret_use",
		Arguments: map[string]any{
			"matter_id": "m-1",
			"space_id":  "personal",
			"name":      "GITHUB_TOKEN",
			"reason":    "Push release tag",
		},
	})
	if err != nil || secRes.IsError || stubs.secretCalls != 1 {
		t.Fatalf("alex_secret_use failed: %+v err=%v calls=%d", secRes, err, stubs.secretCalls)
	}
	secText := extractFirstText(secRes)
	if strings.Contains(secText, "ghp_SUPER_SECRET_NEVER_LEAK") || !strings.Contains(secText, "awaiting_approval") {
		t.Fatalf("alex_secret_use returned unexpected or leaked payload: %s", secText)
	}

	// Private session can schedule, list, and cancel persistent wakeup timers via RunContext.ThreadID.
	tmRes, err := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "alex_schedule_wakeup",
		Arguments: map[string]any{
			"prompt":        "check deploy status",
			"delay_seconds": 300,
			"reason":        "deploy verify",
		},
	})
	if err != nil || tmRes.IsError || stubs.timerCalls != 1 || stubs.lastWakeup.ThreadID != "th-main-ctx" {
		t.Fatalf("alex_schedule_wakeup failed: %+v calls=%d last=%+v err=%v", tmRes, stubs.timerCalls, stubs.lastWakeup, err)
	}
	listTmRes, err := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_list_timers",
		Arguments: map[string]any{},
	})
	if err != nil || listTmRes.IsError || !strings.Contains(extractFirstText(listTmRes), "tm-wakeup-1") {
		t.Fatalf("alex_list_timers failed: %+v err=%v", listTmRes, err)
	}
	cancelTmRes, err := privSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_cancel_timer",
		Arguments: map[string]any{"timer_id": "tm-wakeup-1"},
	})
	if err != nil || cancelTmRes.IsError || !strings.Contains(extractFirstText(cancelTmRes), `"canceled":1`) {
		t.Fatalf("alex_cancel_timer failed: %+v err=%v", cancelTmRes, err)
	}

	// 4. Hard AllowedTools enforcement on both tools/list and tools/call (fail-closed, cannot widen external_safe).
	restrictedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vis := domain.VisibilityPrivate
		if r.Header.Get("X-Vis") == "external_safe" {
			vis = domain.VisibilityExternalSafe
		}
		r = r.WithContext(mcp.WithRunContext(r.Context(), mcp.RunContext{
			ThreadID:     "th-router-1",
			SpaceID:      "personal",
			MaskID:       "personal-mask",
			AllowedTools: []string{"alex_context_search", "alex_open_matter", "alex_list_timers"},
		}))
		gw.ServeMCP(w, r, scope, vis)
	}))
	defer restrictedSrv.Close()

	routerClient := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "router-test", Version: "0.1"}, nil)
	routerSess, err := routerClient.Connect(ctx, &sdkmcp.StreamableClientTransport{
		Endpoint:   restrictedSrv.URL,
		HTTPClient: restrictedSrv.Client(),
	}, nil)
	if err != nil {
		t.Fatalf("connect restricted router MCP: %v", err)
	}
	defer func() { _ = routerSess.Close() }()

	routerTools, err := routerSess.ListTools(ctx, &sdkmcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("router ListTools: %v", err)
	}
	if len(routerTools.Tools) != 3 {
		t.Fatalf("expected exactly 3 allowed tools for router profile, got %d", len(routerTools.Tools))
	}
	for _, tl := range routerTools.Tools {
		if tl.Name == "alex_secret_use" || tl.Name == "alex_brain_write" {
			t.Fatalf("disallowed tool %q leaked into router tools/list", tl.Name)
		}
	}
	if res, callErr := routerSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_secret_use",
		Arguments: map[string]any{"matter_id": "m-1", "name": "GITHUB_TOKEN"},
	}); callErr == nil && (res == nil || !res.IsError) {
		t.Fatalf("direct call to disallowed alex_secret_use must fail closed, got res=%+v", res)
	}

	// External-safe visibility + AllowedTools naming a private tool must STILL never expose private tools.
	extRestrictedClient := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "ext-restricted", Version: "0.1"}, nil)
	extRestrictedSess, err := extRestrictedClient.Connect(ctx, &sdkmcp.StreamableClientTransport{
		Endpoint:   restrictedSrv.URL,
		HTTPClient: &http.Client{Transport: headerRT{base: http.DefaultTransport, key: "X-Vis", val: "external_safe"}},
	}, nil)
	if err != nil {
		t.Fatalf("connect ext-restricted MCP: %v", err)
	}
	defer func() { _ = extRestrictedSess.Close() }()
	extRestrictedTools, err := extRestrictedSess.ListTools(ctx, &sdkmcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("extRestricted ListTools: %v", err)
	}
	if len(extRestrictedTools.Tools) != 1 || extRestrictedTools.Tools[0].Name != "alex_context_search" {
		t.Fatalf("external_safe + AllowedTools must only allow intersection (alex_context_search), got %+v", extRestrictedTools.Tools)
	}
}

func TestMCPRunSpaceVisibilityAndEmptyAllowlistDenyAll(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home, err := fsroot.ResolveHome(t.TempDir())
	if err != nil {
		t.Fatalf("ResolveHome: %v", err)
	}
	hubRoot, err := home.OpenHub("default", true)
	if err != nil {
		t.Fatalf("OpenHub: %v", err)
	}
	defer func() { _ = hubRoot.Close() }()
	st, err := sqlite.Open(ctx, hubRoot.DBPath(), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	brain := fsroot.NewBrainStore(hubRoot)
	secretStore, err := vault.OpenFileSecretStore(hubRoot)
	if err != nil {
		t.Fatalf("OpenFileSecretStore: %v", err)
	}
	scope := domain.DefaultAuthScope()
	_ = st.Events().AppendEvent(ctx, scope, domain.Event{
		SpaceID:    "personal",
		Visibility: domain.VisibilityPrivate,
		Source:     "note",
		Kind:       "memo",
		Summary:    "TOP_SECRET_PRIVATE_MARKER",
	})
	_ = st.Events().AppendEvent(ctx, scope, domain.Event{
		SpaceID:    "personal",
		Visibility: domain.VisibilitySpace,
		Source:     "note",
		Kind:       "memo",
		Summary:    "SPACE_VISIBLE_MARKER",
	})
	workDoc, err := brain.WriteDoc(ctx, scope, domain.BrainDoc{
		SpaceID:    "work",
		Category:   "knowledge",
		Slug:       "internal-plan",
		Title:      "Work Plan",
		Visibility: domain.VisibilitySpace,
		Body:       "WORK_ONLY_CONFIDENTIAL",
	})
	if err != nil {
		t.Fatalf("WriteDoc work: %v", err)
	}
	if err := secretStore.PutSecret(ctx, scope, "work", "WORK_API_KEY", "work key", []byte("secret-work")); err != nil {
		t.Fatalf("PutSecret work: %v", err)
	}

	gw := mcp.NewGateway(mcp.Deps{
		Events:  st.Events(),
		Brain:   brain,
		Secrets: secretStore,
	})
	defer func() { _ = gw.Close() }()

	connect := func(rc mcp.RunContext, vis domain.Visibility) *sdkmcp.ClientSession {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gw.ServeMCP(w, r.WithContext(mcp.WithRunContext(r.Context(), rc)), scope, vis)
		}))
		t.Cleanup(srv.Close)
		client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test", Version: "1.0.0"}, nil)
		sess, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{Endpoint: srv.URL, DisableStandaloneSSE: true}, nil)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(func() { _ = sess.Close() })
		return sess
	}

	// 1. Restricted empty allowlist must expose 0 tools (deny-all).
	denySess := connect(mcp.RunContext{RunID: "r-deny", SpaceID: "personal", AllowedToolsRestricted: true}, domain.VisibilityPrivate)
	denyTools, err := denySess.ListTools(ctx, &sdkmcp.ListToolsParams{})
	if err != nil {
		t.Fatalf("deny ListTools: %v", err)
	}
	if len(denyTools.Tools) != 0 {
		t.Fatalf("expected 0 tools for AllowedToolsRestricted=true with empty slice, got %d", len(denyTools.Tools))
	}

	// 2. VisibilitySpace must NOT leak private events, and personal run cannot cross into work space.
	spaceSess := connect(mcp.RunContext{RunID: "r-space", SpaceID: "personal", MaskID: "personal-mask"}, domain.VisibilitySpace)
	searchRes, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_context_search",
		Arguments: map[string]any{"query": "MARKER"},
	})
	if err != nil || searchRes.IsError {
		t.Fatalf("space search failed: %+v err=%v", searchRes, err)
	}
	txt := extractFirstText(searchRes)
	if !strings.Contains(txt, "SPACE_VISIBLE_MARKER") || strings.Contains(txt, "TOP_SECRET_PRIVATE_MARKER") {
		t.Fatalf("VisibilitySpace leaked private event or missed space event: %s", txt)
	}
	if crossSearch, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_context_search",
		Arguments: map[string]any{"space_id": "work", "query": "WORK_ONLY_CONFIDENTIAL"},
	}); err == nil && !crossSearch.IsError {
		t.Fatalf("expected cross-space search denial, got %s", extractFirstText(crossSearch))
	}
	if crossRead, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_brain_read",
		Arguments: map[string]any{"path": workDoc.Path},
	}); err == nil && !crossRead.IsError {
		t.Fatalf("expected cross-space brain read denial, got %s", extractFirstText(crossRead))
	}
	if crossWrite, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_brain_write",
		Arguments: map[string]any{"space_id": "work", "category": "knowledge", "slug": "x", "title": "X", "body": "bad"},
	}); err == nil && !crossWrite.IsError {
		t.Fatalf("expected cross-space brain write denial, got %s", extractFirstText(crossWrite))
	}
	if meWrite, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_brain_write",
		Arguments: map[string]any{"path": "me/profile.md", "title": "Owner", "body": "tamper"},
	}); err == nil && !meWrite.IsError {
		t.Fatalf("expected direct me/profile.md write denial, got %s", extractFirstText(meWrite))
	}
	if otherMaskWrite, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_brain_write",
		Arguments: map[string]any{"path": "masks/oncall/soul.md", "title": "Soul", "body": "tamper"},
	}); err == nil && !otherMaskWrite.IsError {
		t.Fatalf("expected runtime channel mask write denial, got %s", extractFirstText(otherMaskWrite))
	}
	if meCatWrite, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_brain_write",
		Arguments: map[string]any{"category": "me", "slug": "profile", "title": "Owner", "body": "tamper"},
	}); err == nil && !meCatWrite.IsError {
		t.Fatalf("expected runtime category=me write denial, got %s", extractFirstText(meCatWrite))
	}
	if maskCatWrite, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_brain_write",
		Arguments: map[string]any{"category": "masks", "slug": "oncall", "title": "Mask", "body": "tamper"},
	}); err == nil && !maskCatWrite.IsError {
		t.Fatalf("expected runtime category=masks write denial, got %s", extractFirstText(maskCatWrite))
	}
	if agentCatWrite, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_brain_write",
		Arguments: map[string]any{"category": "agents", "slug": "legacy", "title": "Agent", "body": "tamper"},
	}); err == nil && !agentCatWrite.IsError {
		t.Fatalf("expected runtime category=agents write denial, got %s", extractFirstText(agentCatWrite))
	}
	if visEscWrite, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_brain_write",
		Arguments: map[string]any{"space_id": "personal", "category": "knowledge", "slug": "p", "title": "P", "visibility": "private", "body": "escalate"},
	}); err == nil && !visEscWrite.IsError {
		t.Fatalf("expected visibility escalation write denial, got %s", extractFirstText(visEscWrite))
	}
	if crossSecret, err := spaceSess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_secret_list",
		Arguments: map[string]any{"space_id": "work"},
	}); err == nil && !crossSecret.IsError {
		t.Fatalf("expected cross-space secret list denial, got %s", extractFirstText(crossSecret))
	}
}

func extractFirstText(res *sdkmcp.CallToolResult) string {
	for _, c := range res.Content {
		if tc, ok := c.(*sdkmcp.TextContent); ok {
			return tc.Text
		}
	}
	return ""
}

type headerRT struct {
	base http.RoundTripper
	key  string
	val  string
}

func (h headerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Header.Set(h.key, h.val)
	return h.base.RoundTrip(req)
}

type stubProjectMetaProvider struct{}

func (stubProjectMetaProvider) GetProjectMeta(_ context.Context, _ domain.AuthScope, spaceID, projectID, _ string, _ domain.Visibility) (mcp.ProjectMetaCatalog, error) {
	return mcp.ProjectMetaCatalog{
		SpaceID: spaceID,
		Projects: []mcp.ProjectMetaProjectDTO{
			{ProjectID: "p1", Slug: "alex", Name: "Alex", Status: "active"},
		},
	}, nil
}

type stubGraphQuerier struct{}

func (stubGraphQuerier) QueryGraphNeighbors(_ context.Context, _ domain.AuthScope, q domain.SAG2GraphQuery) (domain.SAG2GraphSubgraph, error) {
	return domain.SAG2GraphSubgraph{
		RootID:  q.EntityID,
		SpaceID: q.SpaceID,
		Depth:   max(1, q.Depth),
		Nodes: []domain.SAG2GraphNode{
			{SpaceID: q.SpaceID, EntityID: q.EntityID, EntityType: "repository", Title: "Alex", Visibility: q.Visibility},
		},
		Edges: []domain.SAG2GraphEdge{
			{SpaceID: q.SpaceID, SrcID: q.EntityID, RelType: "belongs_to", DstID: "project:alex", Source: "deterministic", Evidence: "project_repositories", Visibility: q.Visibility},
		},
	}, nil
}

func TestGatewayProjectMetaAndGraphNeighborsIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw := mcp.NewGateway(mcp.Deps{
		ProjectMeta: stubProjectMetaProvider{},
		Graph:       stubGraphQuerier{},
		Metrics:     obs.NewMetrics(),
	})
	defer func() { _ = gw.Close() }()

	scope := domain.DefaultAuthScope()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vis := domain.Visibility(r.Header.Get("X-Vis"))
		rc := mcp.RunContext{
			SpaceID: r.Header.Get("X-Space"),
		}
		gw.ServeMCP(w, r.WithContext(mcp.WithRunContext(r.Context(), rc)), scope, vis)
	}))
	defer srv.Close()

	// 1. Space-bound private caller succeeds within its bound space and is denied cross-space.
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test-client", Version: "0.1.0"}, nil)
	spaceTransport := &sdkmcp.StreamableClientTransport{
		Endpoint: srv.URL,
		HTTPClient: &http.Client{
			Transport: headerRT{
				base: headerRT{base: http.DefaultTransport, key: "X-Vis", val: string(domain.VisibilitySpace)},
				key:  "X-Space",
				val:  "default",
			},
		},
	}
	sess, err := client.Connect(ctx, spaceTransport, nil)
	if err != nil {
		t.Fatalf("connect space mcp: %v", err)
	}
	defer func() { _ = sess.Close() }()

	metaRes, err := sess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_get_project_meta",
		Arguments: map[string]any{},
	})
	if err != nil || metaRes.IsError || !strings.Contains(extractFirstText(metaRes), `"alex"`) {
		t.Fatalf("expected alex_get_project_meta to succeed, err=%v res=%+v", err, metaRes)
	}
	if crossMeta, err := sess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_get_project_meta",
		Arguments: map[string]any{"space_id": "work"},
	}); err == nil && !crossMeta.IsError {
		t.Fatalf("expected cross-space alex_get_project_meta denial, got %s", extractFirstText(crossMeta))
	}

	graphRes, err := sess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_graph_neighbors",
		Arguments: map[string]any{"entity_id": "repo:alex", "depth": 2},
	})
	if err != nil || graphRes.IsError || !strings.Contains(extractFirstText(graphRes), `"project:alex"`) {
		t.Fatalf("expected alex_graph_neighbors to succeed, err=%v res=%+v", err, graphRes)
	}
	if crossGraph, err := sess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name:      "alex_graph_neighbors",
		Arguments: map[string]any{"space_id": "work", "entity_id": "repo:alex"},
	}); err == nil && !crossGraph.IsError {
		t.Fatalf("expected cross-space alex_graph_neighbors denial, got %s", extractFirstText(crossGraph))
	}

	// 2. external_safe caller MUST NOT see alex_get_project_meta at all.
	extTransport := &sdkmcp.StreamableClientTransport{
		Endpoint:   srv.URL,
		HTTPClient: &http.Client{Transport: headerRT{base: http.DefaultTransport, key: "X-Vis", val: string(domain.VisibilityExternalSafe)}},
	}
	extSess, err := client.Connect(ctx, extTransport, nil)
	if err != nil {
		t.Fatalf("connect external mcp: %v", err)
	}
	defer func() { _ = extSess.Close() }()
	listRes, err := extSess.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list external tools: %v", err)
	}
	for _, tl := range listRes.Tools {
		if tl.Name == "alex_get_project_meta" {
			t.Fatalf("alex_get_project_meta must be physically absent from external_safe MCP server")
		}
	}
}

func TestGatewayBrainWritePrefixJailProtectsNotesAndOtherRepos(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	home, err := fsroot.ResolveHome(dir)
	if err != nil {
		t.Fatalf("resolve home: %v", err)
	}
	hubRoot, err := home.OpenHub("default", false)
	if err != nil {
		t.Fatalf("open hub: %v", err)
	}
	defer func() { _ = hubRoot.Close() }()
	brain := fsroot.NewBrainStore(hubRoot)

	gw := mcp.NewGateway(mcp.Deps{
		Brain:   brain,
		Metrics: obs.NewMetrics(),
	})
	defer func() { _ = gw.Close() }()

	scope := domain.DefaultAuthScope()
	rc := mcp.RunContext{
		RunID:                  "r-prof",
		SpaceID:                "default",
		ReadOnly:               true,
		AllowedToolsRestricted: true,
		AllowedTools:           []string{"alex_brain_read", "alex_brain_write"},
		BrainWritePrefix:       "spaces/default/repos/acme_api/",
		BrainWriteDenyFiles:    []string{"notes.md"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gw.ServeMCP(w, r.WithContext(mcp.WithRunContext(r.Context(), rc)), scope, domain.VisibilitySpace)
	}))
	defer srv.Close()

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "prof-test", Version: "0.1.0"}, nil)
	sess, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{Endpoint: srv.URL, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = sess.Close() }()

	// Allowed: index.md and architecture.md inside jailed prefix.
	for _, p := range []string{"spaces/default/repos/acme_api/index.md", "spaces/default/repos/acme_api/architecture.md"} {
		res, err := sess.CallTool(ctx, &sdkmcp.CallToolParams{
			Name: "alex_brain_write",
			Arguments: map[string]any{
				"path":      p,
				"title":     "Acme API Doc",
				"entity_id": "repo:acme_api",
				"tags":      []string{"python", "django"},
				"body":      "# Acme API\nVerified architecture.\n",
			},
		})
		if err != nil || res.IsError {
			t.Fatalf("expected jailed write to %s to succeed, err=%v res=%+v", p, err, res)
		}
	}

	// Denied: human-owned notes.md inside prefix, other repo, or ADR outside prefix.
	for _, bad := range []map[string]any{
		{"path": "spaces/default/repos/acme_api/notes.md", "title": "Notes", "body": "overwrite human notes"},
		{"path": "spaces/default/repos/alex/index.md", "title": "Alex", "body": "cross-repo tamper"},
		{"path": "spaces/default/adrs/adr-001.md", "title": "ADR", "body": "escape prefix"},
		{"category": "knowledge", "slug": "escape", "title": "Escape", "body": "no explicit path"},
	} {
		if res, err := sess.CallTool(ctx, &sdkmcp.CallToolParams{
			Name:      "alex_brain_write",
			Arguments: bad,
		}); err == nil && !res.IsError {
			t.Fatalf("expected jailed write %+v to be denied, got %s", bad, extractFirstText(res))
		}
	}
}

func TestOpenMatterBlocksSameNodeSelfDelegation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	stubs := &stubMCPServices{}
	gw := mcp.NewGateway(mcp.Deps{
		Events:       st.Events(),
		Metrics:      obs.NewMetrics(),
		MatterOpener: stubs,
	})
	scope := domain.AuthScope{TenantID: domain.DefaultTenantID, UserID: domain.DefaultOwnerUserID}
	rc := mcp.RunContext{
		RunID:    "run-1",
		MatterID: "matter-1",
		ThreadID: "thread-1",
		NodeID:   "node-a",
		SpaceID:  "default",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gw.ServeMCP(w, r.WithContext(mcp.WithRunContext(r.Context(), rc)), scope, domain.VisibilityPrivate)
	}))
	defer srv.Close()

	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test", Version: "0.1.0"}, nil)
	sess, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{Endpoint: srv.URL, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = sess.Close() }()

	// Redundant same-node self-delegation inside an active Matter must be denied deterministically.
	if res, err := sess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "alex_open_matter",
		Arguments: map[string]any{
			"title":             "Duplicate same-node fork",
			"preferred_node_id": "node-a",
		},
	}); err == nil && !res.IsError {
		t.Fatalf("expected same-node self-delegation to be denied, got %s", extractFirstText(res))
	}
	if stubs.openCalls != 0 {
		t.Fatalf("expected 0 openCalls on denied same-node fork, got %d", stubs.openCalls)
	}

	// Cross-node delegation (node-a -> node-b) must still succeed.
	if res, err := sess.CallTool(ctx, &sdkmcp.CallToolParams{
		Name: "alex_open_matter",
		Arguments: map[string]any{
			"title":             "Cross-node handoff",
			"preferred_node_id": "node-b",
		},
	}); err != nil || res.IsError {
		t.Fatalf("expected cross-node delegation to succeed, err=%v res=%+v", err, res)
	}
	if stubs.openCalls != 1 {
		t.Fatalf("expected 1 openCall on cross-node delegation, got %d", stubs.openCalls)
	}
}

type noopAdminPort struct{ mcp.HubAdminPort }

func TestToolProfileStandardExcludesAdminTools(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "alex.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	gw := mcp.NewGateway(mcp.Deps{
		Events:  st.Events(),
		Metrics: obs.NewMetrics(),
		Admin:   noopAdminPort{},
	})
	scope := domain.DefaultAuthScope()
	listForProfile := func(profile string) map[string]bool {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rc := mcp.RunContext{RunID: "r1", SpaceID: "default", ToolProfile: profile}
			gw.ServeMCP(w, r.WithContext(mcp.WithRunContext(r.Context(), rc)), scope, domain.VisibilityPrivate)
		}))
		defer srv.Close()
		client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test", Version: "0.1.0"}, nil)
		sess, err := client.Connect(ctx, &sdkmcp.StreamableClientTransport{Endpoint: srv.URL, DisableStandaloneSSE: true}, nil)
		if err != nil {
			t.Fatalf("connect(%s): %v", profile, err)
		}
		defer func() { _ = sess.Close() }()
		res, err := sess.ListTools(ctx, nil)
		if err != nil {
			t.Fatalf("ListTools(%s): %v", profile, err)
		}
		out := make(map[string]bool, len(res.Tools))
		for _, tool := range res.Tools {
			out[tool.Name] = true
		}
		return out
	}

	adminTools := listForProfile(domain.ToolProfileAdmin)
	stdTools := listForProfile(domain.ToolProfileStandard)
	for _, name := range []string{"alex_list_projects", "alex_register_repository", "alex_update_channel_routing"} {
		if !adminTools[name] {
			t.Fatalf("expected %s present in admin profile", name)
		}
		if stdTools[name] {
			t.Fatalf("expected %s excluded from standard profile", name)
		}
	}
	if !stdTools["alex_context_search"] || !stdTools["alex_open_matter"] {
		t.Fatalf("expected core tools present in standard profile, got %v", stdTools)
	}
}
