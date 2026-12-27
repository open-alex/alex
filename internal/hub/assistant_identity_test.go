package hub

import (
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

func TestIdentitySeparateFromPersonalInstructions(t *testing.T) {
	h, _, _, send := verifiedDMFixture(t)
	const private = "只在本人工作时使用的排班偏好"
	const public = "核验结果并指出相反证据"
	const path = "/api/v1/settings/instructions"
	publish := func(scope string, rev int, text string, on bool) int {
		request := map[string]any{"revision": rev, "markdown": text, "on": on}
		return webCall(t, h, "PUT", path+scope, request, nil).Code
	}
	if publish("", 0, private, true) != 200 || publish("?scope=assistant", 0, public, true) != 200 {
		t.Fatal("the two documents should have separate revisions")
	}
	if publish("?scope=assistant", 0, "旧窗口", true) != 409 || publish("?scope=invalid", 1, "写错了", true) != 400 {
		t.Fatal("an invalid or stale write went through")
	}
	for _, scope := range []string{"", "?scope=assistant"} {
		res := webCall(t, h, "GET", path+scope, nil, nil)
		if res.Code != 200 || strings.Contains(res.Body.String(), private) != (scope == "") || strings.Contains(res.Body.String(), public) != (scope != "") {
			t.Fatal("wrong version history")
		}
		if w := webCall(t, h, "GET", path+scope, nil, func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.2") }); w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	first := send("identity-one", "输出简要核对结果")
	has(t, first.PrefixBlock, private, public)
	group := groupPrefix(t.Context(), h, domain.Profile{Name: "答疑"}, false)
	if !strings.Contains(group, public) || strings.Contains(group, private) {
		t.Fatal("the room must see only the assistant description")
	}
	if publish("?scope=assistant", 1, public, false) != 200 {
		t.Fatal("disable failed")
	}
	next := send("identity-two", "继续")
	if first.SessionID == next.SessionID || !strings.Contains(next.PrefixBlock, private) || strings.Contains(next.PrefixBlock, public) || strings.Contains(groupPrefix(t.Context(), h, domain.Profile{}, false), public) {
		t.Fatal("the disabled description is still in use")
	}
}
