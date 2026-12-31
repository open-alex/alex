package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func ask(h http.Handler, path, takes string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("Accept-Encoding", takes)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// A page opened before a release asks for a part by its old name. If it got the first page
// instead, the browser would keep that under the name, or run it.
func TestAPartThatIsGoneIsNotAPage(t *testing.T) {
	for path, want := range map[string]int{"/assets/gone.js": 404, "/assets/pdf-1/cmaps/gone.bcmap": 404, "/assets": 200, "/c/thread": 200, "/": 200} {
		w := ask(Handler(), path, "")
		if w.Code != want || (want == 404) == strings.Contains(w.Body.String(), "<title>Alex</title>") {
			t.Errorf("%s: %d %.60s", path, w.Code, w.Body)
		}
		if strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("%s may be kept", path)
		}
	}
	w := httptest.NewRecorder()
	Review(w, httptest.NewRequest("GET", "/review/assets/gone.js", nil), "assets/gone.js")
	if w.Code != 404 || strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("review: %d %v", w.Code, w.Header())
	}
}
