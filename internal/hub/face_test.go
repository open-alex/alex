package hub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAlexGetsANameAndAFace(t *testing.T) {
	h, _ := ownerSite(t)
	put := func(kind string, body []byte) (int, alexLook) {
		t.Helper()
		r := httptest.NewRequest("PUT", "http://127.0.0.1:9740/api/v1/settings/look", bytes.NewReader(body))
		r.RemoteAddr = "127.0.0.1:12345"
		for k, v := range map[string]string{"X-Alex-Web": "1", "Origin": "http://127.0.0.1:9740", "Content-Type": kind} {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, r)
		var look alexLook
		_ = json.Unmarshal(w.Body.Bytes(), &look)
		return w.Code, look
	}
	picture := func(wide, high int) []byte {
		img := image.NewRGBA(image.Rect(0, 0, wide, high))
		img.Set(1, 1, color.White)
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	code, look := put("image/png", append(picture(256, 256), "31.2304,121.4737"...)) // where it was taken
	kept, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(look.Face, "data:image/jpeg;base64,"))
	if code != 200 || err != nil || len(kept) == 0 || bytes.Contains(kept, []byte("31.2304")) {
		t.Fatalf("%d %v, %d bytes", code, err, len(kept))
	}
	for name, bad := range map[string][]byte{"not a picture": []byte("<svg/>"), "not square": picture(300, 200), "too large": picture(1024, 1024)} {
		if code, _ := put("image/png", bad); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code, _ := put("text/plain", []byte("https://example.org/x.png")); code != 400 {
		t.Errorf("an address was taken for a drawing: %d", code)
	}
	if code, look = put("text/plain", []byte("orbit")); code != 200 || look.Face != "orbit" {
		t.Fatalf("%d %+v", code, look)
	}
	if code, look = put("text/plain", nil); code != 200 || look.Face != "" {
		t.Fatalf("%d %+v", code, look)
	}
	if w := webCall(t, h, "GET", "/api/v1/settings/look", nil, func(r *http.Request) { r.RemoteAddr = "192.0.2.9:4000" }); w.Code == 200 {
		t.Fatalf("shown to a stranger: %d", w.Code)
	}

	// The name is on cards in the owner's own chat and nowhere else.
	p, err := h.readSettings()
	if err != nil {
		t.Fatal(err)
	}
	p.Assistant, p.binding = "阿力", feishuOwnerBinding(h.GetFeishuConfig(t.Context()))
	if err = h.writeSettings(p); err != nil {
		t.Fatal(err)
	}
	for want, target := range map[string]FeishuReplyTarget{"阿力": {ChatType: "p2p"}, "": {ChatType: "group"}} {
		if got := nameOnCard(t.Context(), h, target); got != want {
			t.Errorf("%s: %q", target.ChatType, got)
		}
	}
	if got := nameOnCard(t.Context(), h, FeishuReplyTarget{ChatType: "p2p", Restricted: true}); got != "" {
		t.Errorf("shown to somebody else: %q", got)
	}
}
