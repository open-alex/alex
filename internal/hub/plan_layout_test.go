package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func TestPlanHTMLGuideAndFallback(t *testing.T) {
	h, mac := newerDesk(t)
	chat(t, h, "Review", map[string]string{"harness": "cc", "cwd": "/work/site"})
	cmd := mac.dispatched(1)
	call := func(q map[string]any) map[string]any {
		t.Helper()
		out, why := calls(t, h, cmd, protocol.PlanTool, q)
		if why != "" {
			t.Fatal(why)
		}
		return out
	}
	guide := call(map[string]any{"guide": true})
	if len(call(map[string]any{})["plans"].([]any)) != 0 {
		t.Fatal("guide made a plan")
	}
	q := guide["example"].(map[string]any)
	first := call(q)
	id := first["id"].(string)
	if first["format"] != "html" || first["warning"] != "" || call(q)["version"] != float64(1) {
		t.Fatal(first)
	}
	path := "/api/v1/plans/" + id
	if w := webCall(t, h, "GET", path, nil, asOwner); w.Code != 200 || !strings.Contains(w.Body.String(), `"layout":`) {
		t.Fatalf("owner: %d %s", w.Code, w.Body.String())
	}
	grant := webCall(t, h, "POST", path, map[string]any{"action": "share", "version": 1, "days": 1}, asOwner)
	var link struct{ URL string }
	if grant.Code != 200 || json.Unmarshal(grant.Body.Bytes(), &link) != nil {
		t.Fatal(grant.Body.String())
	}
	_, token, _ := strings.Cut(link.URL, "#")
	// Even with identical source bytes, a format change is a new version.
	next := call(map[string]any{"id": id, "version": 1, "format": "markdown", "content": q["content"]})
	if next["version"] != float64(2) {
		t.Fatal(next)
	}
	guest := webCall(t, h, "GET", "/api/v1/plan-review", nil, func(r *http.Request) { r.Header.Set("X-Alex-Review", token) })
	var view struct {
		Format, Content string
		Version         int
		Layout          []planElement
	}
	if json.Unmarshal(guest.Body.Bytes(), &view) != nil || view.Format != "html" || view.Content != "" || view.Version != 1 || len(view.Layout) == 0 {
		t.Fatal(guest.Body.String())
	}
	bad := map[string]any{"id": id, "version": 2, "format": "html", "content": "<p onclick='oops()'>Unacceptable</p>"}
	if _, why := calls(t, h, cmd, protocol.PlanTool, bad); why == "" {
		t.Fatal("invalid layout saved")
	}
	if p := call(map[string]any{"id": id}); p["version"] != float64(2) || p["format"] != "markdown" {
		t.Fatal(p)
	}
	bad["fallback"] = "## Alternate"
	third := call(bad)
	if third["format"] != "markdown" || third["warning"] == "" || third["version"] != float64(3) {
		t.Fatal(third)
	}
	if p := call(map[string]any{"id": id}); p["content"] != bad["fallback"] || p["format"] != "markdown" {
		t.Fatal(p)
	}
	if p := call(map[string]any{"id": id, "version": 1}); p["format"] != "html" || p["content"] != q["content"] {
		t.Fatal(p)
	}
}

func TestPlanHTMLBoundaries(t *testing.T) {
	for _, bad := range []string{
		"<p>Intro</p><script>alert(1)</script>", "<form>Login</form>", "<iframe>Frame</iframe>", "<img src='/private'>", "<svg><text>graphic</text></svg>",
		"<b style='color:red'>red</b>", "<div class='panel-title'>hidden</div>", "<p id='discussion'>other</p>",
		"<a href='javascript:alert(1)'>bad link</a>", "<a href='/api/v1/assets/a'>local</a>", "<div>  </div>",
		strings.Repeat("<div>", 40) + "nested" + strings.Repeat("</div>", 40),
	} {
		if _, err := parsePlanLayout(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := parsePlanLayout(`<details open><summary>More</summary><a href="https://example.org">Read</a></details>`); err != nil {
		t.Fatal(err)
	}
}
