package hub

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

func TestChangesOnAnotherDevice(t *testing.T) {
	h := newTestHub(t)
	const id = domain.NodeID("studio")
	url, token := addDevice(t, h, id)
	if _, err := h.store.CreateSession(t.Context(), domain.Session{ID: "ses_far", ThreadID: "thr_far", NodeID: id, Harness: domain.HarnessFake, CWD: "/work/app"}); err != nil {
		t.Fatal(err)
	}
	look := func(code int, want ...string) {
		t.Helper()
		w := webCall(t, h, http.MethodGet, "/api/v1/sessions/ses_far/worktree/diff", nil, nil)
		if w.Code != code {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		for _, s := range want {
			if !strings.Contains(w.Body.String(), s) {
				t.Fatalf("%q is missing in %s", s, w.Body)
			}
		}
	}
	// device answers every question about changes with the given reply.
	device := func(program, reply string) {
		c, _ := signIn(t, url, string(id), token, `{"protocol_version":1,`+program+`"node_name":"Studio"}`)
		go func() {
			for {
				_, data, err := c.Read(t.Context())
				if err != nil {
					return
				}
				var msg protocol.WireMessage
				if json.Unmarshal(data, &msg) == nil && msg.Method == protocol.MethodTurnChanges && string(msg.Params) == `{"session_id":"ses_far"}` {
					_ = c.Write(t.Context(), websocket.MessageText, []byte(`{"id":"`+msg.ID+`",`+reply+`}`))
				}
			}
		}()
	}

	look(http.StatusConflict, "设备 Studio 不在线，等它连上再看")
	device(`"version":"3.0.1",`, `"result":{"worktree_path":"/work/app","branch":"main","clipped":true,"files":[{"path":"账单.md","added":1,"removed":2,"status":"modified"}],"diff":"+口径二\n"}`)
	look(http.StatusOK, `"path":"账单.md"`, `口径二`, `"branch":"main"`, `"clipped":true`, `"isolated":false`)
	device(`"version":"3.0.1",`, `"error":{"code":-32003,"message":"超出该设备允许的目录范围","ours":true}`)
	look(http.StatusConflict, "超出该设备允许的目录范围")
	device(`"version":"3.0.1",`, `"error":{"code":-32601,"message":"这台设备的版本不支持"}`)
	look(http.StatusConflict, "这台设备的程序旧，升级后可看")
	device("", "")
	look(http.StatusConflict, "这台设备的程序旧，升级后可看")
}
