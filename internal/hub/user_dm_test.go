package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

type localUserEndpoints struct{ host *url.URL }

func (l localUserEndpoints) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.URL.Scheme, clone.URL.Host = l.host.Scheme, l.host.Host
	return http.DefaultTransport.RoundTrip(clone)
}

func TestUserDMThroughOwnerGateway(t *testing.T) {
	ctx := t.Context()
	h := newTestHub(t)
	ag, per, err := h.EnsureDefaults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	th := ownerToolThread(t, h, ag, per)
	sess, err := h.store.CreateSession(ctx, domain.Session{ThreadID: th.ID, NodeID: "node", Harness: domain.HarnessFake})
	if err != nil {
		t.Fatal(err)
	}
	h.turnPrompt[sess.ID] = turnInput{extensionOwner: true}
	h.assets = feishu.NewAssetStore(h.store, t.TempDir(), 0)
	var picture bytes.Buffer
	if err = png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	a, err := h.assets.Store(ctx, bytes.NewReader(picture.Bytes()), "guide.png", "image/png", sess.ID, sess.NodeID, domain.VisibilityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.store.SaveProduct(ctx, store.Product{ID: domain.NewID("prd"), Thread: th.ID, Title: "指南", Path: "guide.png", Kind: "picture", Asset: a.ID, State: "ready", At: h.now()}, ""); err != nil {
		t.Fatal(err)
	}
	var starts, uploads, sends, reads, revokes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		reply := func(body string) {
			if _, e := io.WriteString(w, body); e != nil {
				t.Error(e)
			}
		}
		if strings.HasPrefix(r.URL.Path, "/open-apis/im/") || strings.HasSuffix(r.URL.Path, "/user_info") {
			if r.Header.Get("Authorization") != "Bearer mock-user" {
				t.Error("not the user's token")
			}
		}
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			reply(`{"code":0,"tenant_access_token":"mock-bot","expire":7200}`)
		case "/open-apis/bot/v3/info":
			reply(`{"code":0,"bot":{"open_id":"ou_bot","app_name":"秘书"}}`)
		case "/open-apis/application/v6/applications/cli_example/app_versions":
			reply(`{"code":0,"data":{"items":[{"status":1,"publish_time":"100","scopes":[{"scope":"im:message","token_types":["user"]},{"scope":"im:resource","token_types":["tenant"]}]}]}}`)
		case "/oauth/v1/device_authorization":
			starts.Add(1)
			app, secret, ok := r.BasicAuth()
			if !ok || app != "cli_example" || secret != "mock" || r.FormValue("scope") != feishu.UserDMScopes {
				t.Error("bad device request")
			}
			reply(`{"verification_uri_complete":"https://accounts.feishu.cn/verify?code=test","device_code":"mock-private","expires_in":240,"interval":5}`)
		case "/oauth/v3/token":
			if r.FormValue("device_code") != "mock-private" || r.FormValue("client_id") != "cli_example" || r.FormValue("client_secret") != "mock" {
				t.Error("wrong device")
			}
			reply(`{"access_token":"mock-user","token_type":"Bearer","expires_in":7200,"scope":"` + feishu.UserDMScopes + `"}`)
		case "/open-apis/authen/v1/user_info":
			reply(`{"code":0,"data":{"open_id":"ou_owner"}}`)
		case "/open-apis/im/v1/images":
			uploads.Add(1)
			if r.FormValue("image_type") != "message" {
				t.Error("image type")
			}
			reply(`{"code":0,"data":{"image_key":"img_demo"}}`)
		case "/open-apis/im/v1/messages":
			if r.Method == http.MethodGet {
				reads.Add(1)
				q := r.URL.Query()
				if q.Get("container_id") != "oc_dm" || q.Get("start_time") != "1700000000" {
					t.Error("unscoped read")
				}
				reply(`{"code":0,"data":{"has_more":false,"items":[
                    {"message_id":"om_unrelated","chat_id":"oc_dm","create_time":"1700000000200","msg_type":"text","sender":{"id":"ou_peer","sender_type":"user"},"body":{"content":"{\"text\":\"private\"}"}},
                    {"message_id":"om_self","chat_id":"oc_dm","parent_id":"om_guide","create_time":"1700000000200","msg_type":"text","sender":{"id":"ou_owner","sender_type":"user"},"body":{"content":"{\"text\":\"self\"}"}},
                    {"message_id":"om_early","chat_id":"oc_dm","parent_id":"om_guide","create_time":"1700000000001","msg_type":"text","sender":{"id":"ou_peer","sender_type":"user"},"body":{"content":"{\"text\":\"early\"}"}},
                    {"message_id":"om_good","chat_id":"oc_dm","parent_id":"om_guide","create_time":"1700000000200","msg_type":"text","sender":{"id":"ou_peer","sender_type":"user"},"body":{"content":"{\"text\":\"收到\"}"}}
                ]}}`)
				return
			}
			sends.Add(1)
			var m map[string]string
			if json.NewDecoder(r.Body).Decode(&m) != nil || r.URL.Query().Get("receive_id_type") != "email" || m["receive_id"] != "person@example.org" || m["uuid"] == "" {
				t.Error("wrong recipient")
			}
			if m["msg_type"] == "image" && m["content"] == `{"image_key":"img_demo"}` {
				reply(`{"code":0,"data":{"message_id":"om_guide","chat_id":"oc_dm","create_time":"1700000000100","msg_type":"image","sender":{"id":"ou_owner","sender_type":"user"}}}`)
			} else if m["msg_type"] == "text" && m["content"] == `{"text":"确认"}` {
				reply(`{"code":0,"data":{"message_id":"om_next","chat_id":"oc_dm","create_time":"1700000000300","msg_type":"text","sender":{"id":"ou_owner","sender_type":"user"}}}`)
			} else if m["msg_type"] == "text" && m["content"] == `{"text":"未知"}` {
				reply(`{"code":0,"data":{"message_id":"om_bad","chat_id":"oc_other","create_time":"1700000000600","msg_type":"text","sender":{"id":"ou_owner","sender_type":"user"}}}`)
			} else {
				t.Error("unexpected content")
			}
		case "/oauth/v1/revoke":
			if r.FormValue("token") != "mock-user" {
				t.Error("wrong token")
			}
			revokes.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	cfg := domain.FeishuConfig{Enabled: true, Mode: "ws", Brand: "feishu", OwnerOpenID: "ou_owner", AppID: "cli_example"}
	raw, _ := json.Marshal(cfg)
	if err := h.store.SetSystemState(ctx, feishu.ConfigKey, string(raw)); err != nil {
		t.Fatal(err)
	}
	if err = h.vault.SetSecret(ctx, feishu.AppSecretVaultKey, "channel:feishu", "mock"); err != nil {
		t.Fatal(err)
	}
	cli := feishu.NewOpenLarkClientWithBaseURL("feishu", cfg.AppID, "mock", server.URL)
	local, _ := url.Parse(server.URL)
	cli.HTTPClient.Transport = localUserEndpoints{local}
	h.SetFeishuClient(cli)
	defer h.feishuMgr.userDMs.clear()
	h.gateway.recordTool = func(_ context.Context, r domain.ToolRun) {
		if r.InputPreview != "" || r.OutputPreview != "" {
			t.Error("preview retained")
		}
	}
	call := func(action, extra string) protocol.MCPProxyResponse {
		t.Helper()
		name := protocol.UserAuthTool
		if action == "send" || action == "replies" {
			name = protocol.UserDMTool
		}
		args := `{"app":"秘书","email":"person@example.org","action":"` + action + `"` + extra + `}`
		r := h.gateway.Handle(ctx, protocol.MCPProxyRequest{NodeID: sess.NodeID, SessionID: sess.ID, ToolName: name, Arguments: json.RawMessage(args)})
		if strings.Contains(string(r.Result), "mock-") {
			t.Fatal("credential in output")
		}
		return r
	}
	approve := func(r protocol.MCPProxyResponse) {
		t.Helper()
		var body struct {
			ID domain.ApprovalID `json:"approval_id"`
		}
		if !r.NeedsAsk || r.Allowed || json.Unmarshal(r.Result, &body) != nil || body.ID == "" {
			t.Fatalf("no request: %+v", r)
		}
		if e := h.store.ResolveApproval(ctx, body.ID, domain.ApprovalApproved, "owner"); e != nil {
			t.Fatal(e)
		}
	}
	const pictureArg = `,"picture":"指南"`
	const replyArg = `,"message_id":"om_guide"`
	const textArg = `,"text":"确认"`
	if r := call("status", ""); !r.Allowed || !strings.Contains(string(r.Result), `"im:resource":"missing"`) || !strings.Contains(string(r.Result), `"im:message":"enabled"`) {
		t.Fatalf("status: %+v", r)
	}
	h.turnPrompt[sess.ID] = turnInput{}
	if r := call("start", ""); r.Allowed || starts.Load() != 0 {
		t.Fatal("not owner")
	}
	h.turnPrompt[sess.ID] = turnInput{extensionOwner: true}
	for range 2 {
		if r := call("start", ""); !r.Allowed || !strings.Contains(string(r.Result), "verification_url") {
			t.Fatalf("start: %+v", r)
		}
	}
	if starts.Load() != 1 {
		t.Fatal("duplicate start")
	}
	if r := call("send", pictureArg); r.Allowed || r.NeedsAsk {
		t.Fatal("not authorized")
	}
	// Observe the minimum interval for this real HTTP exchange with the simulator.
	select {
	case <-time.After(5 * time.Second):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if r := call("finish", ""); !r.Allowed || !strings.Contains(string(r.Result), "ready") {
		t.Fatalf("finish: %+v", r)
	}
	if r := call("send", pictureArg+`,"email":"other@example.org"`); r.NeedsAsk || r.Allowed {
		t.Fatal("other recipient")
	}
	if r := call("replies", replyArg); r.NeedsAsk || r.Allowed {
		t.Fatal("unrelated message")
	}
	approve(call("send", pictureArg))
	if r := call("send", textArg); !r.NeedsAsk || sends.Load() != 0 || uploads.Load() != 0 {
		t.Fatal("approved another action")
	}
	if r := call("send", pictureArg); !r.Allowed || !strings.Contains(string(r.Result), "om_guide") {
		t.Fatalf("image: %+v", r)
	}
	if r := call("send", pictureArg); !r.NeedsAsk || uploads.Load() != 1 || sends.Load() != 1 {
		t.Fatal("replayed")
	}
	approve(call("replies", replyArg))
	if reads.Load() != 0 {
		t.Fatal("read before approval")
	}
	if r := call("replies", replyArg); !r.Allowed || !strings.Contains(string(r.Result), "收到") || strings.Contains(string(r.Result), "private") || strings.Contains(string(r.Result), "self") || strings.Contains(string(r.Result), "early") {
		t.Fatalf("replies: %+v", r)
	}
	approve(call("send", textArg))
	if r := call("send", textArg); !r.Allowed || !strings.Contains(string(r.Result), "om_next") {
		t.Fatalf("text: %+v", r)
	}
	approve(call("send", pictureArg))
	const uncertain = `,"text":"未知"`
	approve(call("send", uncertain))
	if r := call("send", uncertain); r.Allowed || r.NeedsAsk || sends.Load() != 3 {
		t.Fatal("different chat receipt accepted", r)
	}
	if r := call("send", uncertain); r.Allowed || r.NeedsAsk || sends.Load() != 3 {
		t.Fatal("retried uncertain delivery", r)
	}
	if r := call("status", ""); r.Allowed || !strings.Contains(r.Reason, "未知") {
		t.Fatal("missing unknown result", r)
	}
	if r := call("close", ""); !r.Allowed || revokes.Load() != 1 {
		t.Fatal("failed to close")
	}
	if r := call("send", pictureArg); r.Allowed || r.NeedsAsk || sends.Load() != 3 {
		t.Fatal("used closed authorization")
	}
	if e := checkUserDelivery(ctx, h, th.ID, "PERSON@example.org"); e == nil {
		t.Fatal("forgot unknown send after closing authentication")
	}
}
