package hub

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func fileList(pairs ...string) map[string]any {
	list := []map[string]string{}
	for i := 0; i < len(pairs); i += 2 {
		list = append(list, map[string]string{"thread_id": pairs[i], "project_id": pairs[i+1]})
	}
	return map[string]any{"file": list}
}

// He asks for it, also for those he has put away. What he chose stays, and he can take back
// on the page what was done.
func TestConversationsGoIntoProjectsWhenHeAsks(t *testing.T) {
	h, mac := ownerDesk(t)
	begin := func(n int, said string) string {
		id := chat(t, h, said, withCC(nil)).ThreadID
		mac.answers(mac.dispatched(n), "好了。")
		rests(t, h, id)
		return string(id)
	}
	old, his, none := begin(1, "风筝的标签太长"), begin(2, "风筝的颜色太深"), begin(3, "今天吃什么")
	kite, redis := newProject(t, h, "Kite"), newProject(t, h, "Redis")
	filingEnds(t, h)
	for id, to := range map[string]string{his: redis, none: ""} {
		if w := webCall(t, h, "PUT", "/api/v1/threads/"+id+"/project", map[string]any{"project": to}, viaDomain); w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	if w := webCall(t, h, "PATCH", "/api/v1/threads/"+old, map[string]any{"archived": true}, viaDomain); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}

	asking := chat(t, h, "把没归项目的对话归一下", withCC(nil))
	cmd := mac.dispatched(4)
	list := func(args map[string]any) string {
		t.Helper()
		out, refused := calls(t, h, cmd, protocol.FileThreadsTool, args)
		raw, err := json.Marshal(out["threads"])
		if refused != "" || err != nil {
			t.Fatal(refused, err)
		}
		return string(raw)
	}
	if away := list(map[string]any{"archived": true}); !strings.Contains(away, old) || !strings.Contains(away, "风筝的标签太长") {
		t.Fatalf("what he put away is missing: %s", away)
	}
	if open := list(nil); strings.Contains(open, his) || strings.Contains(open, none) || !strings.Contains(open, string(asking.ThreadID)) {
		t.Fatalf("open and in no project: %s", open)
	}

	files := fileList(old, kite, his, kite, none, kite, "thr_nowhere", kite, string(asking.ThreadID), "prj_nowhere")
	for range 2 { // the second time changes nothing
		out, refused := calls(t, h, cmd, protocol.FileThreadsTool, files)
		raw, _ := json.Marshal(out["refused"])
		if refused != "" || out["filed"] != 1.0 || strings.Count(string(raw), `"why"`) != 4 || strings.Count(string(raw), "本人已经定过") != 2 {
			t.Fatalf("%s %v", refused, out)
		}
	}
	filed, err := h.store.FiledThreads(t.Context(), []domain.ThreadID{domain.ThreadID(old), domain.ThreadID(his)})
	if err != nil || filed[domain.ThreadID(old)] != (store.Filed{Project: kite, By: store.FiledByAlex}) || filed[domain.ThreadID(his)].Project != redis {
		t.Fatalf("%+v %v", filed, err)
	}
	if f := filingNow(t, h); len(f.Moved) != 1 || string(f.Moved[0].ID) != old || f.Moved[0].To != kite {
		t.Fatalf("the page does not show it: %+v", f)
	}
	w := webCall(t, h, "POST", "/api/v1/projects/filing", map[string]any{"project": kite, "back": []string{old}}, viaDomain)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"back":1`) {
		t.Fatal(w.Code, w.Body)
	}
	if _, refused := calls(t, h, cmd, protocol.FileThreadsTool, map[string]any{"fiel": []string{}}); refused == "" {
		t.Fatal("a slip looked like a question")
	}

	// Nobody but him opens this door.
	for _, q := range []string{
		`DELETE FROM system_state WHERE key IN (SELECT 'owner-word:'||id FROM messages WHERE thread_id=?)`,
		`UPDATE messages SET sender_id='trigger' WHERE sender_type='user' AND thread_id=?`,
	} {
		if _, err := h.store.Writer().ExecContext(t.Context(), q, asking.ThreadID); err != nil {
			t.Fatal(err)
		}
	}
	if _, refused := calls(t, h, cmd, protocol.FileThreadsTool, nil); refused != errNotOwner.Error() {
		t.Fatalf("not his words: %q", refused)
	}
}

// What he asked for may have to wait for a release. The wake carries on with his words.
func TestConversationsAreFiledAfterAWait(t *testing.T) {
	h, mac := ownerDesk(t)
	h.cfg.HomeDir = t.TempDir()
	now := time.Now()
	h.SetClock(func() time.Time { return now })
	kite := newProject(t, h, "Kite")
	commit := strings.Repeat("b", 40)
	board := func(state string) {
		writeBoard(t, h, "site", "", map[string]any{"commit": commit, "title": "归类工具", "state": state})
	}
	board("queued")
	id := string(chat(t, h, "上线后把对话归好", map[string]string{"harness": "cc", "cwd": "/work/site"}).ThreadID)
	cmd := mac.dispatched(1)
	asks(t, h, cmd, map[string]any{"action": "wait", "until": "release", "commit": commit, "then": "把对话归好"})
	mac.answers(cmd, "已登记")
	board("live")
	now = now.Add(2 * conditionInterval)
	h.tickControls(t.Context())
	out, refused := calls(t, h, mac.dispatched(2), protocol.FileThreadsTool, fileList(id, kite))
	if refused != "" || out["filed"] != 1.0 {
		t.Fatalf("%s %v", refused, out)
	}
	if got := listedIn(t, h, domain.ThreadID(id)); got != "Kite:alex" {
		t.Fatalf("it is in %q", got)
	}
}
