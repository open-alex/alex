package hub

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
)

func TestPrivateImageRequiresApprovalForTheExactDM(t *testing.T) {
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
	save := func(thread domain.ThreadID) {
		t.Helper()
		a, err := h.assets.Store(ctx, bytes.NewReader(picture.Bytes()), "guide.png", "image/png", sess.ID, sess.NodeID, domain.VisibilityPrivate)
		if err != nil {
			t.Fatal(err)
		}
		if err = h.store.SaveProduct(ctx, store.Product{ID: domain.NewID("prd"), Thread: thread, Title: "指南", Path: "guide.png", Kind: "picture", Asset: a.ID, State: "ready", At: h.now()}, ""); err != nil {
			t.Fatal(err)
		}
	}
	var calls, uploads, sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		reply := func(body string) {
			if _, e := io.WriteString(w, body); e != nil {
				t.Error(e)
			}
		}
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			reply(`{"code":0,"tenant_access_token":"test","expire":7200}`)
		case "/open-apis/bot/v3/info":
			reply(`{"code":0,"bot":{"open_id":"ou_example","app_name":"小助手"}}`)
		case "/open-apis/im/v1/images":
			uploads.Add(1)
			file, _, e := r.FormFile("image")
			if e != nil {
				t.Error(e)
				return
			}
			defer func() { _ = file.Close() }()
			b, e := io.ReadAll(file)
			if e != nil || !bytes.Equal(b, picture.Bytes()) || r.FormValue("image_type") != "message" {
				t.Error("wrong upload")
			}
			reply(`{"code":0,"data":{"image_key":"img_example"}}`)
		case "/open-apis/im/v1/messages":
			n := sends.Add(1)
			var msg map[string]string
			if json.NewDecoder(r.Body).Decode(&msg) != nil || r.URL.Query().Get("receive_id_type") != "email" || msg["receive_id"] != "member@example.com" || msg["msg_type"] != "image" || msg["content"] != `{"image_key":"img_example"}` || msg["uuid"] == "" {
				t.Errorf("unexpected DM: %v", msg)
			}
			if n == 1 {
				reply(`{"code":0,"data":{"message_id":"om_picture"}}`)
			} else {
				reply(`{"code":0,"data":{}}`)
			}
		default:
			t.Errorf("unexpected call %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	configure := func(app string) {
		cfg := domain.FeishuConfig{Enabled: true, Mode: "ws", Brand: "feishu", OwnerOpenID: "ou_owner", AppID: app}
		raw, _ := json.Marshal(cfg)
		if err := h.store.SetSystemState(ctx, feishu.ConfigKey, string(raw)); err != nil {
			t.Fatal(err)
		}
		h.SetFeishuClient(feishu.NewOpenLarkClientWithBaseURL("feishu", app, "test", server.URL))
	}
	if err = h.vault.SetSecret(ctx, feishu.AppSecretVaultKey, "channel:feishu", "test"); err != nil {
		t.Fatal(err)
	}
	configure("cli_demo")
	call := func(args string) protocol.MCPProxyResponse {
		return h.gateway.Handle(ctx, protocol.MCPProxyRequest{NodeID: sess.NodeID, SessionID: sess.ID, ToolName: protocol.PrivateImageTool, Arguments: json.RawMessage(args)})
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
	const args = `{"bot":"小助手","email":"member@example.com","picture":"指南"}`
	save(ownerToolThread(t, h, ag, per).ID)
	if r := call(args); r.NeedsAsk || r.Allowed {
		t.Fatal("another thread's picture")
	}
	save(th.ID)
	for _, bad := range []string{
		strings.Replace(args, "member@example.com", "oc_group", 1),
		strings.Replace(args, "member@example.com", "a@example.com,b@example.com", 1),
		strings.Replace(args, "{", `{"path":"/etc/data",`, 1),
	} {
		if r := call(bad); r.NeedsAsk || r.Allowed {
			t.Fatal("accepted", bad)
		}
	}
	for _, mode := range []domain.PermissionMode{domain.PermPlan, domain.PermAuto, domain.PermBypass, domain.PermDefault} {
		if err := h.store.SetPermission(ctx, sess.ID, mode); err != nil {
			t.Fatal(err)
		}
		r := call(args)
		if r.Allowed || r.NeedsAsk != (mode != domain.PermPlan) {
			t.Fatalf("%s: %+v", mode, r)
		}
	}
	h.turnPrompt[sess.ID] = turnInput{}
	if r := call(args); r.NeedsAsk || r.Allowed {
		t.Fatal("unbound session")
	}
	h.turnPrompt[sess.ID] = turnInput{extensionOwner: true}
	approve(call(args))
	if r := call(strings.Replace(args, "member@", "other@", 1)); !r.NeedsAsk {
		t.Fatalf("recipient changed: %+v", r)
	}
	configure("cli_changed")
	if r := call(args); !r.NeedsAsk {
		t.Fatalf("app changed: %+v", r)
	}
	configure("cli_demo")
	save(th.ID)
	approve(call(args)) // New stored copy, despite the identical title.
	if calls.Load() != 0 {
		t.Fatal("network before approval")
	}
	if r := call(args); !r.Allowed || !strings.Contains(string(r.Result), "om_picture") {
		t.Fatalf("not sent: %+v", r)
	}
	if r := call(args); !r.NeedsAsk || sends.Load() != 1 || uploads.Load() != 1 {
		t.Fatalf("replayed: %+v", r)
	}
	wrong := strings.Replace(args, "小助手", "其他机器人", 1)
	approve(call(wrong))
	if r := call(wrong); r.Allowed || uploads.Load() != 1 {
		t.Fatal("wrong bot received an upload")
	}
	approve(call(args))
	if r := call(args); r.Allowed || !strings.Contains(r.Reason, "未知") || sends.Load() != 2 {
		t.Fatalf("missing receipt: %+v", r)
	}
}
