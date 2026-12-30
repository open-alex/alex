package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/store"
)

// What he picked by "@" or "#" reaches the model with its number, wherever the
// sentence is said, waits or is moved to. It opens nothing and moves nothing.
func TestWhatHePointsAtReachesTheModel(t *testing.T) {
	h, mac := ownerDesk(t)
	book := sayOnWeb(viaLocal)(t, h, "", "整理手册")
	mac.answers(mac.dispatched(1), "手册分三章")
	id, err := h.store.SaveProject(t.Context(), store.Project{Name: "值班", Folders: []store.ProjectFolder{{NodeID: mac.id, Path: "/work/duty"}}})
	if err != nil {
		t.Fatal(err)
	}
	bill := newOnWeb(viaDomain)(t, h, "", "核对账单")
	mac.answers(mac.dispatched(2), "账单对上了")

	all := []map[string]string{
		{"kind": "thread", "id": string(book.ThreadID), "name": "#整理手册"},
		{"kind": "project", "id": id, "name": "@值班"},
		{"kind": "device", "id": string(mac.id), "name": "@mac"},
	}
	want := []string{"对照 #整理手册 和 @值班", "thread_id=" + string(book.ThreadID), "project_id=" + id, "node_id=" + string(mac.id)}
	reads := func(what, prompt string) {
		t.Helper()
		for _, w := range want {
			if strings.Count(prompt, w) != 1 {
				t.Errorf("%s: %q is not there once in %q", what, w, prompt)
			}
		}
	}
	say := func(path string, more map[string]any) SendResult {
		t.Helper()
		body := map[string]any{"mentions": all}
		for k, v := range more {
			body[k] = v
		}
		w := webCall(t, h, "POST", path, body, viaDomain)
		var res SendResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return res
	}

	res := say(inTheirOwn, map[string]any{"prompt": "对照 #整理手册 和 @值班", "thread_id": bill.ThreadID, "external_msg_id": "web_1"})
	if res.ThreadID != bill.ThreadID {
		t.Fatalf("it went to %s", res.ThreadID)
	}
	cmd := mac.dispatched(3)
	reads("in a conversation", cmd.UserPrompt)
	if said := openThread(t, h, bill.ThreadID).said(); strings.Contains(said, "thread_id=") {
		t.Errorf("the conversation shows the numbers\n%s", said)
	}

	say(inTheirOwn, map[string]any{"prompt": "对照 #整理手册 和 @值班", "thread_id": bill.ThreadID, "external_msg_id": "web_2"})
	mac.answers(cmd, "对好了")
	cmd = mac.dispatched(4)
	reads("after it waited", cmd.UserPrompt)
	mac.answers(cmd, "又对好了")

	fresh := say(fromHome, map[string]any{"prompt": "对照 #整理手册 和 @值班", "force_new_session": true, "external_msg_id": "web_3"})
	cmd = mac.dispatched(5)
	reads("from the overview", cmd.UserPrompt)
	if fresh.ThreadID == book.ThreadID || fresh.ThreadID == bill.ThreadID {
		t.Errorf("pointing at a conversation sent it there: %+v", fresh)
	}
	mac.answers(cmd, "都好了")
	if w := webCall(t, h, "POST", "/api/v1/routes/"+routed(t, h, fresh.ThreadID, "对照 #整理手册 和 @值班")+"/move", map[string]any{"thread_id": bill.ThreadID}, viaLocal); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	reads("moved", mac.dispatched(6).UserPrompt)
}

func TestWhatCannotBePointedAt(t *testing.T) {
	h, mac := ownerDesk(t)
	mine := sayOnWeb(viaLocal)(t, h, "", "整理手册")
	mac.answers(mac.dispatched(1), "手册分三章")
	before := len(everyThread(t, h))
	for _, m := range []map[string]string{{"kind": "thread", "id": "thr_nowhere"}, {"kind": "project", "id": "prj_nowhere"}, {"kind": "device", "id": "nod_nowhere"}, {"kind": "file", "id": "x"}} {
		m["name"] = "@没有的"
		for _, path := range []string{fromHome, inTheirOwn} {
			if w := webCall(t, h, "POST", path, map[string]any{"prompt": "看看 @没有的", "mentions": []any{m}}, viaLocal); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "@没有的") {
				t.Errorf("%s %v: %d %s", path, m, w.Code, w.Body)
			}
		}
	}
	if w := webCall(t, h, "POST", inTheirOwn, map[string]any{"prompt": "看看", "channel": "cli", "mentions": []any{map[string]string{"kind": "thread", "id": string(mine.ThreadID), "name": "#整理手册"}}}, noOwner); w.Code != http.StatusBadRequest {
		t.Errorf("a program points for him: %d %s", w.Code, w.Body)
	}
	if n := len(everyThread(t, h)); n != before {
		t.Errorf("%d conversations were %d", n, before)
	}
}
