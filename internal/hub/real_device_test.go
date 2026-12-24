package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/node"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

// realDevice connects the device program itself, which has one executor, played
// by hand. It takes files from the Hub the way it always does.
func realDevice(t *testing.T, h *Hub, tune ...func(*node.DaemonConfig)) *handAdapter {
	t.Helper()
	id := domain.NodeID("nod_mac")
	if err := h.store.UpsertNode(t.Context(), domain.Node{ID: id, Name: "mac", AuthTokenHash: store.HashToken("t"), Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}
	var hand *handAdapter
	mux := http.NewServeMux()
	mux.HandleFunc("/", h.nodes.ServeWS)
	mux.HandleFunc("/api/v1/assets/", func(w http.ResponseWriter, r *http.Request) {
		hand.line.RLock()
		defer hand.line.RUnlock()
		h.assets.HandleDownload(w, r, domain.VisibilityPrivate)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	hand = &handAdapter{events: make(chan protocol.AdapterEvent, 16), started: make(chan domain.SessionID, 16), asked: make(chan protocol.AdapterStartRequest, 16),
		stopped: make(chan domain.SessionID, 16), allowed: make(chan domain.ApprovalID, 16)}
	cfg := node.DaemonConfig{NodeID: string(id), NodeName: "mac", NodeDir: t.TempDir(), BearerToken: "t",
		HubWSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), Harnesses: []domain.NodeHarness{{Harness: domain.HarnessFake, Status: "ready"}},
		Adapters: map[domain.HarnessKind]protocol.HarnessAdapter{domain.HarnessFake: hand}}
	for _, f := range tune {
		f(&cfg)
	}
	d, err := node.NewDaemon(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close(context.Background()) })
	go func() { _ = d.Run(t.Context()) }()
	if err := d.WaitConnected(t.Context()); err != nil {
		t.Fatal(err)
	}
	return hand
}
