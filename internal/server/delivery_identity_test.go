package server

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/hostinfo"
	"github.com/open-alex/alex/internal/obs"
	"github.com/open-alex/alex/internal/store/sqlite"
)

func TestDeliveryIdentityUsesLiveSession(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	scope := domain.DefaultAuthScope()
	m := obs.NewMetrics()
	st, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "test.db"), m)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	}()
	hub := NewNodeHub("test", st, nil, nil, m, newSSEBroker(m), nil)
	defer hub.Close()
	srv := Server{cfg: Config{HubID: "test"}, store: st, nodeHub: hub}
	rec := httptest.NewRecorder()
	srv.handleGetSystemInfo(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/system", nil), scope)
	var actual openapi.HubRuntimeDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &actual); err != nil {
		t.Fatal(err)
	}
	p := hostinfo.Process()
	if actual.HubId != "test" || actual.ProcessId != p.ID || actual.BinarySha256 != p.Digest || actual.ImageBound == nil || *actual.ImageBound != (p.Digest != "") || actual.FullRevision != p.Revision {
		t.Fatal("missing process identity")
	}
	n := domain.Node{TenantID: scope.TenantID, ID: "local", State: domain.NodeStateOnline}
	if srv.buildNodeDTO(n, nil, false).ProcessId != nil {
		t.Fatal("persisted online state is not live evidence")
	}
	hub.sessions[n.ID] = &nodeSession{tenantID: scope.TenantID, processID: "node-process", binarySHA256: p.Digest, fullRevision: "revision"}
	defer delete(hub.sessions, n.ID)
	dto := srv.buildNodeDTO(n, nil, false)
	if dto.ProcessId == nil || *dto.ProcessId != "node-process" || dto.BinarySha256 == nil || *dto.BinarySha256 != p.Digest || dto.FullRevision == nil || *dto.FullRevision != "revision" {
		t.Fatal("missing handshake evidence")
	}
	n.State = domain.NodeStateReconciling
	if srv.buildNodeDTO(n, nil, false).ProcessId != nil {
		t.Fatal("reconciling node counted as healthy")
	}
}
