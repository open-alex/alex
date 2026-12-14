package server

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
	"github.com/open-alex/alex/internal/vault"
)

func TestChannelBindingThreadsHTTPEndpoints(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	scope := domain.DefaultAuthScope()

	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "w6b1-http.db"), obs.NewMetrics())
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = st.Close() }()

	metrics := obs.NewMetrics()
	auth := vault.NewAuthService(st.Auth())
	eng := engine.NewService(st, metrics)
	srv := New(Config{HubID: "test"}, nil, st, eng, auth, metrics, obs.NewLocalTracer(32))
	defer srv.Close()

	tok, err := auth.IssueAccessToken(ctx, scope, "owner", []string{vault.ScopeAPIFull}, time.Hour)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doReq := func(method, path string, body any, wantStatus int) []byte {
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
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, dErr := http.DefaultClient.Do(req)
		if dErr != nil {
			t.Fatalf("Do: %v", dErr)
		}
		defer func() { _ = resp.Body.Close() }()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s %s status=%d want=%d: %s", method, path, resp.StatusCode, wantStatus, buf.String())
		}
		return buf.Bytes()
	}

	// 1. Initial route creates default thread & binding.
	rawRoute := doReq(http.MethodPost, "/api/v1/channels/route", map[string]any{
		"channel":       "feishu:work",
		"session_key":   "oc_http_1",
		"chat_id":       "oc_http_1",
		"chat_type":     "p2p",
		"default_title": "默认会话",
		"message_text":  "你好",
	}, http.StatusOK)
	var routeResp openapi.RouteInboundChannelResponse
	if err := json.Unmarshal(rawRoute, &routeResp); err != nil {
		t.Fatalf("unmarshal routeResp: %v", err)
	}
	if routeResp.Thread.Id == "" || routeResp.DecisionRule == nil || *routeResp.DecisionRule == "" {
		t.Fatalf("unexpected routeResp: %+v", routeResp)
	}

	// 2. PATCH multi_thread_enabled=true on binding.
	doReq(http.MethodPatch, "/api/v1/channels/bindings", map[string]any{
		"channel":              "feishu:work",
		"session_key":          "oc_http_1",
		"chat_id":              "oc_http_1",
		"chat_type":            "p2p",
		"multi_thread_enabled": true,
	}, http.StatusOK)

	// 3. Create a second topic via /new reset.
	doReq(http.MethodPost, "/api/v1/channels/bindings/reset", map[string]any{
		"channel":     "feishu:work",
		"session_key": "oc_http_1",
		"chat_id":     "oc_http_1",
		"chat_type":   "p2p",
		"target_mode": "new_topic",
		"title":       "话题二",
	}, http.StatusOK)

	// 4. GET /api/v1/channels/bindings/threads lists both threads with multi_thread_enabled=true.
	rawList := doReq(http.MethodGet, "/api/v1/channels/bindings/threads?channel=feishu:work&session_key=oc_http_1", nil, http.StatusOK)
	var listResp openapi.ListChannelBindingThreadsResponse
	if err := json.Unmarshal(rawList, &listResp); err != nil {
		t.Fatalf("unmarshal listResp: %v", err)
	}
	if !listResp.MultiThreadEnabled || len(listResp.Threads) != 2 {
		t.Fatalf("expected multi_thread_enabled=true and 2 threads, got %+v", listResp)
	}
}
