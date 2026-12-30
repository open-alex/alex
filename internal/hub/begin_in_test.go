package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/store"
)

// A conversation begun in a project is listed there, also where the directory belongs to
// two of them or to none, and it is no work of the default project. One that goes on stays.
func TestConversationBegunInAProjectIsListedThere(t *testing.T) {
	h, mac := ownerDesk(t)
	dir := t.TempDir()
	at := []store.ProjectFolder{{NodeID: mac.id, Path: dir}}
	var ids []string
	for _, p := range []store.Project{{Name: "Daily", Folders: at}, {Name: "Oncall", Folders: at}, {Name: "Redis"}} {
		id, err := h.store.SaveProject(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	for i, name := range []string{"Daily", "Oncall"} {
		id := chat(t, h, "看看工单", withCC(map[string]string{"cwd": dir, "filed_in": ids[i]})).ThreadID
		if got := listedIn(t, h, id); got != name+":" {
			t.Errorf("it is in %q, not in %s", got, name)
		}
	}
	id := chat(t, h, "看看容量", withCC(map[string]string{"filed_in": ids[2]})).ThreadID
	if got := listedIn(t, h, id); got != "Redis:" {
		t.Errorf("it is in %q", got)
	}
	chat(t, h, "再看看", withCC(map[string]string{"thread_id": string(id), "filed_in": ids[0]}))
	if got := listedIn(t, h, id); got != "Redis:" {
		t.Errorf("going on moved it to %q", got)
	}
	was := threadCount(t, h)
	if w := webCall(t, h, "POST", "/api/v1/chat/send", withCC(map[string]string{"prompt": "x", "filed_in": "prj_none"}), viaLocal); w.Code < 400 {
		t.Error("began in a project that is not there:", w.Code)
	}
	if now := threadCount(t, h); now != was {
		t.Errorf("left %d conversations behind", now-was)
	}
}
