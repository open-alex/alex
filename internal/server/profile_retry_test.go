package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestInvalidProfileRequestNeverFallsThroughToAutomaticMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, body string }{
		{"truncated", `{"mode":"sync"`},
		{"oversize", strings.Repeat(" ", 8193) + `{"mode":"sync"}`},
		{"invalid", `{"mode":"invalid"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/repositories/demo/refresh-profile", strings.NewReader(tc.body))
			// No engine is attached. Invalid input must fail before any work is scheduled.
			s := new(Server)
			s.handleRefreshRepositoryProfile(w, r, domain.DefaultAuthScope())
			if w.Code != http.StatusBadRequest {
				t.Fatal(w.Code)
			}
		})
	}
}
