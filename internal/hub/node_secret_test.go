package hub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// Node API responses must never carry the node auth token hash.
func TestNodeAPIResponsesOmitAuthTokenHash(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	handler := h.Handler()

	hash := store.HashToken("alex_node_secret_for_leak_test")
	if err := h.store.UpsertNode(ctx, domain.Node{ID: "nod_leak", Name: "leak-box", AuthTokenHash: hash, Status: domain.NodeOffline}); err != nil {
		t.Fatal(err)
	}

	call := func(method, path, body string) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:9740"
		asOwner(req)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s got %d: %s", method, path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	assertClean := func(label, body, secretHash string) {
		t.Helper()
		if strings.Contains(body, "AuthTokenHash") || strings.Contains(strings.ToLower(body), "auth_token_hash") {
			t.Fatalf("%s exposes the AuthTokenHash field: %s", label, body)
		}
		if secretHash != "" && strings.Contains(body, secretHash) {
			t.Fatalf("%s exposes the token hash value: %s", label, body)
		}
	}

	list := call(http.MethodGet, "/api/v1/nodes", "")
	if !strings.Contains(list, "leak-box") {
		t.Fatalf("node list missing seeded node: %s", list)
	}
	assertClean("GET /api/v1/nodes", list, hash)
	assertClean("GET /api/v1/nodes/{id}", call(http.MethodGet, "/api/v1/nodes/nod_leak", ""), hash)
	assertClean("PATCH /api/v1/nodes/{id}", call(http.MethodPatch, "/api/v1/nodes/nod_leak", `{"name":"leak-box-2"}`), hash)

	// Pairing legitimately returns the raw token once, but not its stored hash.
	pair := call(http.MethodPost, "/api/v1/nodes/pair", `{"name":"pair-box","token":"alex_node_pair_leak_test"}`)
	assertClean("POST /api/v1/nodes/pair", pair, store.HashToken("alex_node_pair_leak_test"))

	// The stored hash must survive, otherwise node auth would break.
	got, err := h.store.GetNode(ctx, "nod_leak")
	if err != nil || got.AuthTokenHash != hash {
		t.Fatalf("stored hash changed: %q err=%v", got.AuthTokenHash, err)
	}
}

// Principal API responses must never carry the principal bearer token hash.
func TestPrincipalAPIResponsesOmitTokenHash(t *testing.T) {
	ctx := context.Background()
	h := newTestHub(t)
	handler := h.Handler()

	hash := HashPrincipalToken("principal_secret_for_leak_test")
	call := func(method, body string) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/principals", strings.NewReader(body))
		req.Host = "127.0.0.1:9740"
		asOwner(req)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s /api/v1/principals got %d: %s", method, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	assertClean := func(label, body string) {
		t.Helper()
		if strings.Contains(body, "token_hash") || strings.Contains(body, "TokenHash") || strings.Contains(body, hash) {
			t.Fatalf("%s exposes the principal token hash: %s", label, body)
		}
	}

	saved := call(http.MethodPost, `{"id":"viewer_leak","role":"viewer","token_hash":"`+hash+`"}`)
	if !strings.Contains(saved, "viewer_leak") {
		t.Fatalf("upsert response missing principal: %s", saved)
	}
	assertClean("POST /api/v1/principals", saved)

	list := call(http.MethodGet, "")
	if !strings.Contains(list, "viewer_leak") {
		t.Fatalf("principal list missing seeded principal: %s", list)
	}
	assertClean("GET /api/v1/principals", list)

	// The stored hash must survive, otherwise principal auth would break.
	stored, err := h.ListPrincipals(ctx)
	if err != nil || len(stored) != 1 || stored[0].TokenHash != hash {
		t.Fatalf("stored principal token hash changed: %+v err=%v", stored, err)
	}
}
