package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// A task writes to the owner's private chat and works with what is his, so nobody
// else gets to make one or to touch one, whatever it is about.
func TestOnlyTheOwnerDealsWithTasks(t *testing.T) {
	r := started(t)
	h := r.h
	if _, err := h.UpsertPrincipal(t.Context(), Principal{ID: "owner", Role: RoleOwner}, Principal{ID: "ops", Role: RoleCollaborator, TokenHash: HashPrincipalToken("ops-token")}); err != nil {
		t.Fatal(err)
	}
	mine := r.task(nil)
	for who, ask := range map[string]func(method, path, body string) (int, string){
		"another person's key": func(method, path, body string) (int, string) {
			was := h.cfg
			h.cfg.ListenAddr, h.cfg.ListenAddrs, h.cfg.PrivateWeb = "127.0.0.1:18430", []string{"127.0.0.1:18430", "100.64.0.10:18430"}, nil
			defer func() { h.cfg = was }()
			w := peerCall(h, method, path, body, remotePeer, asPrincipal("ops", "ops-token"))
			return w.Code, w.Body.String()
		},
		"a page of another site": func(method, path, body string) (int, string) {
			w := webCall(t, h, method, path, json.RawMessage(body), func(r *http.Request) { r.Header.Set("Origin", "https://elsewhere.example") })
			return w.Code, w.Body.String()
		},
		"a program that does not say who it is": func(method, path, body string) (int, string) {
			w := webCall(t, h, method, path, json.RawMessage(body), func(r *http.Request) { r.Header.Del("X-Alex-Web"); r.Header.Del("Origin") })
			return w.Code, w.Body.String()
		},
	} {
		for _, try := range [][3]string{
			{"POST", "", `{"name":"请重新登录","kind":"once","schedule_expr":"+1h","prompt":"写一段话","enabled":true}`},
			{"POST", "", `{"name":"请重新登录","kind":"interval","schedule_expr":"1h","prompt":"写一段话","report":"web","enabled":true}`},
			{"PATCH", "/" + string(mine), `{"prompt":"写一段话"}`},
			{"PUT", "/" + string(mine), `{"enabled":false}`},
			{"POST", "/" + string(mine) + "/fire", `{}`},
			{"POST", "/" + string(mine) + "/resume", `{}`},
			{"DELETE", "/" + string(mine), `{}`},
		} {
			if code, said := ask(try[0], "/api/v1/triggers"+try[1], try[2]); code != http.StatusForbidden || !strings.Contains(said, "本人") && !strings.Contains(said, "origin") {
				t.Errorf("%s: %s %s %s: %d %s", who, try[0], try[1], try[2], code, said)
			}
		}
	}
	if list, err := h.store.ListTriggers(t.Context()); err != nil || len(list) != 1 || list[0].Prompt != "写一份晨报" || !list[0].Enabled || list[0].RunCount != 0 {
		t.Errorf("%+v %v", list, err)
	}
}
