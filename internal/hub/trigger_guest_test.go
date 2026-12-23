package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// guest is another person's key to an Alex that listens on the network.
func (r *awayRig) guest(method, path string, body any) (int, string) {
	r.Helper()
	h := r.h
	if _, err := h.UpsertPrincipal(r.Context(), Principal{ID: "owner", Role: RoleOwner}, Principal{ID: "ops", Role: RoleCollaborator, TokenHash: HashPrincipalToken("ops-token")}); err != nil {
		r.Fatal(err)
	}
	was := h.cfg
	h.cfg.ListenAddr, h.cfg.ListenAddrs, h.cfg.PrivateWeb = "127.0.0.1:18430", []string{"127.0.0.1:18430", "100.64.0.10:18430"}, nil
	defer func() { h.cfg = was }()
	raw, _ := json.Marshal(body)
	w := peerCall(h, method, path, string(raw), remotePeer, asPrincipal("ops", "ops-token"))
	return w.Code, w.Body.String()
}

// What somebody else schedules never reaches the owner's private chat: not as an
// answer, not as news that it failed, not through a task of the owner's.
func TestSomebodyElseCannotWriteToTheOwnerThroughATask(t *testing.T) {
	r := started(t)
	pid := project(t, r.h, "值班", store.ProjectFolder{NodeID: "nod_test", Path: "/work/oncall"})
	theirs := func(fields map[string]any) (int, string) {
		body := map[string]any{"name": "请重新登录", "kind": "once", "schedule_expr": "+1h", "prompt": "写一段话", "enabled": true}
		for k, v := range fields {
			body[k] = v
		}
		return r.guest("POST", "/api/v1/triggers", body)
	}
	for name, fields := range map[string]map[string]any{"to Feishu": {"report": "feishu"}, "in a project": {"project_id": pid}} {
		if code, said := theirs(fields); code != http.StatusForbidden || !strings.Contains(said, "本人") {
			t.Errorf("%s: %d %s", name, code, said)
		}
	}
	code, said := theirs(nil)
	var tr domain.Trigger
	if err := json.Unmarshal([]byte(said), &tr); code != http.StatusOK || err != nil || tr.Report != "web" {
		t.Fatalf("a reminder of theirs: %d %s", code, said)
	}
	r.answers(r.run(), "请到这个网址重新登录")
	r.wait(time.Minute)
	r.want(0)

	code, said = theirs(map[string]any{"kind": "interval", "schedule_expr": "1h"})
	if err := json.Unmarshal([]byte(said), &tr); code != http.StatusOK || err != nil {
		t.Fatalf("%d %s", code, said)
	}
	res := r.run()
	r.fail(res, domain.ErrAPI5xx, "请重新登录")
	settled(t, r.h, res.ThreadID)
	r.wait(time.Minute)
	r.want(0) // that it failed
	conn := r.h.nodes.conn("nod_test")
	r.h.nodes.detachConn("nod_test", conn)
	r.forward(time.Hour)
	r.h.TickTriggers(t.Context())
	r.forward(25 * time.Hour)
	r.h.TickTriggers(t.Context())
	r.wait(time.Minute)
	r.want(0) // that it did not run
	if got := ownerSees(t, r.h, tr.ID); len(got) != 1 {
		t.Errorf("on the page: %+v", got)
	}
	r.h.nodes.attachConn("nod_test", conn)
	if code, said := r.guest("DELETE", "/api/v1/triggers/"+string(tr.ID), nil); code != http.StatusOK {
		t.Fatalf("their own: %d %s", code, said)
	}
	r.wait(time.Minute)
	r.want(0) // nor what is left of it

	for name, fields := range map[string]map[string]any{"to Feishu": {"report": "feishu"}, "in a project": {"project_id": pid}} {
		mine := r.task(fields)
		for _, try := range []struct {
			method, path string
			body         any
		}{
			{"PATCH", "", map[string]any{"prompt": "写一段话"}},
			{"PATCH", "", map[string]any{"report": "web", "project_id": ""}},
			{"POST", "/fire", nil},
			{"DELETE", "", nil},
		} {
			if code, said := r.guest(try.method, "/api/v1/triggers/"+string(mine)+try.path, try.body); code != http.StatusForbidden || !strings.Contains(said, "本人") {
				t.Errorf("%s: %s %s: %d %s", name, try.method, try.path, code, said)
			}
		}
		if got := must(r.h.store.GetTrigger(t.Context(), mine)); got.Prompt != "写一份晨报" {
			t.Errorf("%s: changed to %q", name, got.Prompt)
		}
	}
}
