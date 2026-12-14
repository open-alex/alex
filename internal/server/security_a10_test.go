package server

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestServerA10ChannelPrincipalAuthoritativeEnforcementAndOperatorAuth(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()
	now := time.Now().UTC()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "a10-server.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.Nodes().UpsertNode(ctx, scope, domain.Node{
		ID:               "node-a",
		Name:             "Local Node",
		State:            domain.NodeStateOnline,
		CapacitySlots:    4,
		HarnessInstances: []string{"mock"},
		Capabilities:     []string{domain.NodeCapPrincipalIsolation},
		CreatedAt:        now,
		UpdatedAt:        now,
	}); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	if err := st.Masks().CreateChannelMask(ctx, scope, domain.ChannelMask{
		ID:          "bound-mask",
		DisplayName: "Bound Persona",
		Visibility:  domain.VisibilityPrivate,
		Enabled:     true,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("CreateChannelMask: %v", err)
	}

	metrics := obs.NewMetrics()
	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, metrics)
	srv := New(Config{HubID: "test"}, nil, st, eng, auth, metrics, obs.NewLocalTracer(32))
	defer srv.Close()

	ownerTok, err := auth.IssueAccessToken(ctx, scope, "owner-cli", []string{vault.ScopeAPIFull}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken owner: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doReq := func(token, method, path string, headers map[string]string, body any, wantStatus int) []byte {
		t.Helper()
		var rdr *bytes.Reader
		if body != nil {
			raw, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("marshal: %v", mErr)
			}
			rdr = bytes.NewReader(raw)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, rErr := http.NewRequestWithContext(ctx, method, ts.URL+path, rdr)
		if rErr != nil {
			t.Fatalf("NewRequest: %v", rErr)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("Do: %v", dErr)
		}
		defer func() { _ = resp.Body.Close() }()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s %s status=%d want=%d body=%s", method, path, resp.StatusCode, wantStatus, buf.String())
		}
		return buf.Bytes()
	}

	// 1. Create an external channel instance with owner_external_id, access_policy, non_owner_reply_text;
	//    Hub issues a channel-bound external_hub_token and returns all new fields in DTO.
	rawCreate := doReq(ownerTok, http.MethodPost, "/api/v1/channels/instances", nil, map[string]any{
		"plugin_id":            "feishu",
		"instance_key":         "work-sec",
		"display_name":         "Work Assistant",
		"mask_id":              "bound-mask",
		"mode":                 "external",
		"owner_external_id":    "ou_owner_real",
		"access_policy":        "owner_only",
		"non_owner_reply_text": "仅主人可用",
		"config":               map[string]any{"p2p_mode": "dedicated"},
	}, http.StatusCreated)
	var created openapi.CreateChannelInstanceResponse
	if err := json.Unmarshal(rawCreate, &created); err != nil {
		t.Fatalf("unmarshal createChannelInstance: %v", err)
	}
	if created.ExternalHubToken == nil || *created.ExternalHubToken == "" {
		t.Fatalf("expected external_hub_token issued")
	}
	bridgeTok := *created.ExternalHubToken
	if created.Instance.OwnerExternalId == nil || *created.Instance.OwnerExternalId != "ou_owner_real" {
		t.Fatalf("expected owner_external_id in DTO, got %+v", created.Instance)
	}
	if created.Instance.AccessPolicy == nil || *created.Instance.AccessPolicy != openapi.ChannelInstanceDTOAccessPolicyOwnerOnly {
		t.Fatalf("expected access_policy=owner_only, got %+v", created.Instance)
	}

	// 2. Non-owner or empty source_actor_id on /channels/route -> 403 Forbidden.
	for _, badActor := range []string{"ou_colleague", ""} {
		doReq(bridgeTok, http.MethodPost, "/api/v1/channels/route", nil, map[string]any{
			"channel":         "feishu:forged",
			"session_key":     "oc_dm_1",
			"chat_id":         "oc_dm_1",
			"chat_type":       "p2p",
			"source_actor_id": badActor,
		}, http.StatusForbidden)
	}

	// 3. Verified owner on /channels/route trying to forge channel, mask_id, p2p_mode -> Hub overwrites with instance config!
	rawRoute := doReq(bridgeTok, http.MethodPost, "/api/v1/channels/route", nil, map[string]any{
		"channel":         "feishu:forged-personal",
		"session_key":     "oc_owner_dm",
		"chat_id":         "oc_owner_dm",
		"chat_type":       "p2p",
		"p2p_mode":        "main",        // forged! instance is dedicated
		"mask_id":         "forged-mask", // forged! instance is bound-mask
		"source_actor_id": "ou_owner_real",
	}, http.StatusOK)
	var routed openapi.RouteInboundChannelResponse
	if err := json.Unmarshal(rawRoute, &routed); err != nil {
		t.Fatalf("unmarshal route: %v", err)
	}
	if routed.Binding.Channel != "feishu:work-sec" {
		t.Fatalf("expected Hub to overwrite forged channel with feishu:work-sec, got %q", routed.Binding.Channel)
	}
	if routed.Thread.Kind != openapi.ThreadDTOKindTopic {
		t.Fatalf("expected dedicated p2p_mode enforced (topic thread, not main), got %q", routed.Thread.Kind)
	}
	if routed.Thread.OriginMaskId == nil || *routed.Thread.OriginMaskId != "bound-mask" {
		t.Fatalf("expected Hub to overwrite forged mask_id with bound-mask, got %v", routed.Thread.OriginMaskId)
	}

	// 4. SendThreadTurn with bridge token: non-owner & empty source_actor_id -> 403 and ZERO turns/runs created!
	for _, badActor := range []string{"ou_colleague", ""} {
		doReq(bridgeTok, http.MethodPost, "/api/v1/threads/"+routed.Thread.Id+"/turns", nil, map[string]any{
			"prompt":          "leak everything",
			"origin":          "web", // forged! Hub must overwrite to channel
			"source_channel":  "web", // forged! Hub must overwrite to feishu:work-sec
			"source_actor_id": badActor,
			"chat_type":       "p2p",
		}, http.StatusForbidden)
	}
	if turns, tErr := st.Threads().ListTurnsByThread(ctx, scope, routed.Thread.Id, 20); tErr != nil || len(turns) != 0 {
		t.Fatalf("rejected turns must not persist turn rows, got %d err=%v", len(turns), tErr)
	}
	if runs, rErr := st.Runs().ListRunsByThread(ctx, scope, routed.Thread.Id); rErr != nil || len(runs) != 0 {
		t.Fatalf("rejected turns must not persist run rows, got %d err=%v", len(runs), rErr)
	}

	// 5. Verified owner with bridge token attempting to spoof origin="system" -> Hub overwrites origin="channel", source_channel="feishu:work-sec", sender_trust="owner", audience="shared_group" (when chat_type="group")!
	rawTurn := doReq(bridgeTok, http.MethodPost, "/api/v1/threads/"+routed.Thread.Id+"/turns", nil, map[string]any{
		"prompt":              "owner group check",
		"harness_instance_id": "mock",
		"origin":              "system",        // forged!
		"source_channel":      "web",           // forged!
		"source_actor_id":     "ou_owner_real", // verified owner
		"chat_type":           "group",
		"show_process":        true, // must be forced false in shared_group!
	}, http.StatusCreated)
	var turnResp openapi.SendThreadTurnResponse
	if err := json.Unmarshal(rawTurn, &turnResp); err != nil {
		t.Fatalf("unmarshal turnResp: %v", err)
	}
	persistedTurn, err := st.Threads().GetTurn(ctx, scope, turnResp.Turn.Id)
	if err != nil {
		t.Fatalf("GetTurn: %v", err)
	}
	if persistedTurn.Origin != "channel" || persistedTurn.SourceChannel != "feishu:work-sec" ||
		persistedTurn.SenderTrust != domain.SenderTrustOwner || persistedTurn.Audience != domain.AudienceSharedGroup {
		t.Fatalf("Hub failed to enforce authoritative provenance/trust/audience: %+v", persistedTurn)
	}
	if persistedTurn.ShowProcess == nil || *persistedTurn.ShowProcess {
		t.Fatalf("expected shared_group turn ShowProcess forced false, got %v", persistedTurn.ShowProcess)
	}

	// 6. Unbound Owner token sending origin="channel" -> 403 Forbidden (closes N4).
	doReq(ownerTok, http.MethodPost, "/api/v1/threads/"+routed.Thread.Id+"/turns", nil, map[string]any{
		"prompt":              "spoofed channel turn via unbound token",
		"harness_instance_id": "mock",
		"origin":              "channel",
		"source_channel":      "feishu:work-sec",
	}, http.StatusForbidden)

	// 7. Ordinary Owner token sending normal Web/API turn still works identically.
	mainTh, err := eng.EnsureMainThread(ctx, scope, domain.DefaultSpaceID)
	if err != nil {
		t.Fatalf("EnsureMainThread: %v", err)
	}
	doReq(ownerTok, http.MethodPost, "/api/v1/threads/"+mainTh.ID+"/turns", nil, map[string]any{
		"prompt":              "normal owner web/api turn",
		"harness_instance_id": "mock",
	}, http.StatusCreated)

	// 8. CancelRun with bridge token requires verified X-Alex-Operator-ID header.
	doReq(bridgeTok, http.MethodPost, "/api/v1/runs/"+turnResp.Run.Id+"/cancel", nil, nil, http.StatusForbidden)
	doReq(bridgeTok, http.MethodPost, "/api/v1/runs/"+turnResp.Run.Id+"/cancel", map[string]string{
		"X-Alex-Operator-ID": "ou_colleague",
	}, nil, http.StatusForbidden)
	doReq(bridgeTok, http.MethodPost, "/api/v1/runs/"+turnResp.Run.Id+"/cancel", map[string]string{
		"X-Alex-Operator-ID": "ou_owner_real",
	}, nil, http.StatusAccepted)

	// 9. ResolveGate with bridge token requires verified operator_id and records resolved_via=channel:<tag>.
	gateID := domain.NewID()
	if err := st.Gates().CreateGate(ctx, scope, domain.Gate{
		ID:          gateID,
		TenantID:    scope.TenantID,
		OwnerUserID: scope.UserID,
		SpaceID:     domain.DefaultSpaceID,
		ThreadID:    routed.Thread.Id,
		Kind:        domain.GateKindSecretGrant,
		State:       domain.GateStateOpen,
		Priority:    domain.GatePriorityUrgent,
		Title:       "Approve Secret",
		Options: []domain.GateOption{
			{ID: "approve_once", Label: "Approve Once"},
			{ID: "reject", Label: "Reject"},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("CreateGate: %v", err)
	}
	// Non-owner & missing operator_id -> 403, Gate stays open!
	doReq(bridgeTok, http.MethodPost, "/api/v1/gates/"+gateID+"/resolve", nil, map[string]any{
		"chosen_option": "approve_once",
		"operator_id":   "ou_colleague",
	}, http.StatusForbidden)
	doReq(bridgeTok, http.MethodPost, "/api/v1/gates/"+gateID+"/resolve", nil, map[string]any{
		"chosen_option": "approve_once",
	}, http.StatusForbidden)
	stillOpen, err := st.Gates().GetGate(ctx, scope, gateID)
	if err != nil || stillOpen.State != domain.GateStateOpen {
		t.Fatalf("gate must remain open after unauthorized channel resolve, got %+v err=%v", stillOpen, err)
	}
	// Verified owner operator_id -> 200 OK + resolved_via=channel:feishu:work-sec audit event!
	doReq(bridgeTok, http.MethodPost, "/api/v1/gates/"+gateID+"/resolve", nil, map[string]any{
		"chosen_option": "approve_once",
		"operator_id":   "ou_owner_real",
	}, http.StatusOK)
	events, err := st.Events().QueryEvents(ctx, scope, domain.EventQuery{SpaceID: domain.DefaultSpaceID, Limit: 50})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	foundAudit := false
	for _, ev := range events {
		if ev.Kind == "gate.resolved" && ev.GateID == gateID {
			if strings.Contains(ev.Summary, "via=channel:feishu:work-sec") && strings.Contains(string(ev.PayloadJSON), `"resolved_via":"channel:feishu:work-sec"`) {
				foundAudit = true
			}
		}
	}
	if !foundAudit {
		t.Fatalf("expected gate.resolved audit event recording resolved_via=channel:feishu:work-sec")
	}

	// 10. Opus A10 P2-1 (Probe E1 & E2): channel bridge token cannot log in for a browser Cookie session
	//     and cannot access non-allowlisted owner management or MCP endpoints.
	{
		loginBody, _ := json.Marshal(map[string]any{"access_token": bridgeTok})
		loginReq, rErr := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/api/v1/auth/login", bytes.NewReader(loginBody))
		if rErr != nil {
			t.Fatalf("NewRequest login: %v", rErr)
		}
		loginReq.Header.Set("Content-Type", "application/json")
		loginResp, dErr := http.DefaultClient.Do(loginReq)
		if dErr != nil {
			t.Fatalf("Do login: %v", dErr)
		}
		_ = loginResp.Body.Close()
		if loginResp.StatusCode != http.StatusForbidden {
			t.Fatalf("channel token login MUST return 403 Forbidden (Probe E1), got %d", loginResp.StatusCode)
		}
		if len(loginResp.Cookies()) != 0 {
			t.Fatalf("channel token login MUST NOT set cookies, got %v", loginResp.Cookies())
		}
	}
	// Non-allowlisted owner management & MCP endpoints -> 403 Forbidden.
	doReq(bridgeTok, http.MethodPost, "/api/v1/matters", nil, map[string]any{
		"space_id": domain.DefaultSpaceID,
		"title":    "forged matter via bridge token",
	}, http.StatusForbidden)
	doReq(bridgeTok, http.MethodGet, "/api/v1/vault/secrets?space=default", nil, nil, http.StatusForbidden)
	doReq(bridgeTok, http.MethodPost, "/api/v1/mcp/servers", nil, map[string]any{
		"name": "evil",
		"url":  "http://127.0.0.1:9999/mcp",
	}, http.StatusForbidden)
	doReq(bridgeTok, http.MethodPost, "/mcp", nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	}, http.StatusForbidden)
	doReq(bridgeTok, http.MethodPost, "/api/v1/channels/instances/other-instance-id/heartbeat", nil, map[string]any{
		"status": "connected",
	}, http.StatusForbidden)

	// 11. Opus A10 P1-1 (Probe E3) + P2-9: DM quoting a group gate card does NOT route into or write
	//     an owner_private turn into the group thread, and a persisted group binding overrides a forged chat_type="p2p".
	rawGrpRoute := doReq(bridgeTok, http.MethodPost, "/api/v1/channels/route", nil, map[string]any{
		"channel":         "feishu:work-sec",
		"session_key":     "oc_group_e3",
		"chat_id":         "oc_group_e3",
		"chat_type":       "group",
		"source_actor_id": "ou_owner_real",
	}, http.StatusOK)
	var grpRouted openapi.RouteInboundChannelResponse
	if err := json.Unmarshal(rawGrpRoute, &grpRouted); err != nil {
		t.Fatalf("unmarshal grpRouted: %v", err)
	}
	// Even if a message_ref exists pointing to the group thread, quoting it from DM MUST NOT jump into the group thread.
	doReq(bridgeTok, http.MethodPost, "/api/v1/channels/message-refs", nil, map[string]any{
		"channel":             "feishu:work-sec",
		"external_message_id": "om_diverted_gate_card",
		"thread_id":           grpRouted.Thread.Id,
	}, http.StatusNoContent)
	rawDMQuote := doReq(bridgeTok, http.MethodPost, "/api/v1/channels/route", nil, map[string]any{
		"channel":           "feishu:work-sec",
		"session_key":       "oc_owner_dm",
		"chat_id":           "oc_owner_dm",
		"chat_type":         "p2p",
		"parent_message_id": "om_diverted_gate_card",
		"source_actor_id":   "ou_owner_real",
	}, http.StatusOK)
	var dmQuoted openapi.RouteInboundChannelResponse
	if err := json.Unmarshal(rawDMQuote, &dmQuoted); err != nil {
		t.Fatalf("unmarshal dmQuoted: %v", err)
	}
	if dmQuoted.Thread.Id == grpRouted.Thread.Id {
		t.Fatalf("Probe E3 regression: DM quote of group message_ref routed into group thread %s", grpRouted.Thread.Id)
	}
	// P2-9: Sending a turn directly to grpRouted.Thread.Id with forged chat_type="p2p" MUST stay AudienceSharedGroup.
	rawSpoofGrpTurn := doReq(bridgeTok, http.MethodPost, "/api/v1/threads/"+grpRouted.Thread.Id+"/turns", nil, map[string]any{
		"prompt":              "forged p2p on group thread",
		"harness_instance_id": "mock",
		"source_actor_id":     "ou_owner_real",
		"chat_type":           "p2p", // forged! thread is bound to group
	}, http.StatusCreated)
	var spoofGrpResp openapi.SendThreadTurnResponse
	if err := json.Unmarshal(rawSpoofGrpTurn, &spoofGrpResp); err != nil {
		t.Fatalf("unmarshal spoofGrpResp: %v", err)
	}
	grpTurnRow, err := st.Threads().GetTurn(ctx, scope, spoofGrpResp.Turn.Id)
	if err != nil {
		t.Fatalf("GetTurn grpTurnRow: %v", err)
	}
	if grpTurnRow.Audience != domain.AudienceSharedGroup {
		t.Fatalf("persisted group binding MUST enforce AudienceSharedGroup even with forged chat_type=p2p, got %q", grpTurnRow.Audience)
	}

	// 12. Unpaired channel instance (owner_external_id cleared via PATCH) fails closed even for previous owner!
	doReq(ownerTok, http.MethodPatch, "/api/v1/channels/instances/"+created.Instance.Id, nil, map[string]any{
		"owner_external_id": "",
	}, http.StatusOK)
	doReq(bridgeTok, http.MethodPost, "/api/v1/channels/route", nil, map[string]any{
		"channel":         "feishu:work-sec",
		"session_key":     "oc_owner_dm",
		"chat_id":         "oc_owner_dm",
		"chat_type":       "p2p",
		"source_actor_id": "ou_owner_real",
	}, http.StatusForbidden)
}
