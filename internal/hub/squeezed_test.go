package hub

import (
	"bufio"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// He opens the page from outside, on a phone too. What it reads again and again
// is sent small, and the program itself is fetched once.
func TestThePageIsLightFromOutside(t *testing.T) {
	h, _ := ownerDesk(t)
	sayOnWeb(viaLocal)(t, h, "", strings.Repeat("把值班手册的每一节都核对一遍。", 200))
	fetch := func(path, takes string) *httptest.ResponseRecorder {
		t.Helper()
		w := webCall(t, h, "GET", path, nil, func(r *http.Request) {
			viaDomain(r)
			if takes != "" {
				r.Header.Set("Accept-Encoding", takes)
			}
		})
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w
	}
	script := regexp.MustCompile(`/assets/[^"]+\.js`).FindString(fetch("/", "").Body.String())
	for path, keeps := range map[string]string{"/api/v1/timeline": "no-store", "/": "no-store", script: "private, max-age=31536000, immutable"} {
		whole, small := fetch(path, ""), fetch(path, "gzip")
		if got := small.Header().Get("Cache-Control"); !strings.HasPrefix(got, keeps) {
			t.Errorf("%s may be kept: %q", path, got)
		}
		if path == "/" { // too short to be worth it
			continue
		}
		size := small.Body.Len()
		z, err := gzip.NewReader(small.Body)
		if err != nil || small.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s: %v %v", path, small.Header(), err)
		}
		text, err := io.ReadAll(z)
		if err != nil || string(text) != whole.Body.String() || whole.Header().Get("Content-Encoding") != "" {
			t.Errorf("%s says something else: %v", path, err)
		}
		if size*2 > whole.Body.Len() {
			t.Errorf("%s: %d of %d bytes", path, size, whole.Body.Len())
		}
	}
	if w := webCall(t, h, "GET", "/assets/gone.js", nil, viaDomain); strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("what is not there may be kept: %d %v", w.Code, w.Header())
	}
}

// News must not wait until there is enough of it to compress.
func TestNewsIsNotHeldBackToBeCompressed(t *testing.T) {
	h, _ := ownerDesk(t)
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	defer h.Bus().Close()
	r, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Accept-Encoding", "gzip")
	res, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	first := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(res.Body).ReadString('\n')
		first <- line
	}()
	select {
	case line := <-first:
		if line != "event: ready\n" {
			t.Errorf("%d %v %q", res.StatusCode, res.Header, line)
		}
	case <-time.After(5 * time.Second):
		t.Error("it waits")
	}
}
