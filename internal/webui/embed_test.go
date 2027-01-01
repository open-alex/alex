package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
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

func TestWhatWasCompressedForTheReleaseIsSentAsItIs(t *testing.T) {
	h := pages(fstest.MapFS{
		"index.html":        {Data: []byte("<title>Alex</title>")},
		"assets/a-1.js":     {Data: []byte("whole a")},
		"assets/a-1.js.br":  {Data: []byte("small a")},
		"assets/a-1.css":    {Data: []byte("whole style")},
		"assets/a-1.css.br": {Data: []byte("small style")},
		"assets/b-1.js":     {Data: []byte("whole b")},
	})
	for _, c := range []struct{ path, takes, body, kind, how string }{
		{"/assets/a-1.js", "gzip, deflate, br, zstd", "small a", "text/javascript", "br"},
		{"/assets/a-1.css", "gzip, deflate, br", "small style", "text/css", "br"},
		{"/assets/a-1.js", "gzip", "whole a", "text/javascript", ""},
		{"/assets/b-1.js", "gzip, br", "whole b", "text/javascript", ""},
	} {
		w := ask(h, c.path, c.takes)
		hd := w.Header()
		if w.Code != 200 || w.Body.String() != c.body || !strings.HasPrefix(hd.Get("Content-Type"), c.kind) || hd.Get("Content-Encoding") != c.how || !strings.Contains(hd.Get("Cache-Control"), "immutable") {
			t.Errorf("%s for %q: %d %q %v", c.path, c.takes, w.Code, w.Body, hd)
		}
	}
}
