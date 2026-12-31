package feishu

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

type dmTransport func(*http.Request) (*http.Response, error)

func (f dmTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUserDMIdentityAndScopes(t *testing.T) {
	for _, tc := range []struct {
		name, token, who string
		expected         bool
	}{
		{"pending", `{"error":"authorization_pending"}`, "", false},
		{"another login", `{"scope":"` + UserDMScopes + `","access_token":"mock","expires_in":500,"token_type":"Bearer"}`, "ou_another", false},
		{"only send", `{"scope":"im:message.send_as_user","access_token":"mock","expires_in":500,"token_type":"Bearer"}`, "", false},
		{"missing scope report", `{"access_token":"mock","expires_in":500,"token_type":"Bearer"}`, "", false},
		{"unsupported token", `{"scope":"` + UserDMScopes + `","access_token":"mock","expires_in":500,"token_type":"DPoP"}`, "", false},
		{"owner", `{"scope":"` + UserDMScopes + `","access_token":"mock","expires_in":500,"token_type":"Bearer"}`, "ou_owner", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewOpenLarkClientWithBaseURL("feishu", "test-app", "mock-secret", "https://example.org")
			c.HTTPClient.Transport = dmTransport(func(r *http.Request) (*http.Response, error) {
				body := tc.token
				switch r.URL.Path {
				case "/oauth/v3/token":
					if r.URL.Host != "accounts.feishu.cn" {
						t.Error("wrong issuer")
					}
				case "/open-apis/authen/v1/user_info":
					if tc.who == "" || r.Header.Get("Authorization") != "Bearer mock" {
						t.Error("invalid identity lookup")
					}
					body = fmt.Sprintf(`{"code":0,"data":{"open_id":"%s"}}`, tc.who)
				default:
					t.Fatalf("unexpected call %s", r.URL.Path)
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			d := UserDM{client: c, owner: "ou_owner", code: "mock-code", expires: time.Now().Add(time.Minute)}
			err := d.Complete(t.Context())
			if (err == nil) != tc.expected || d.Ready() != tc.expected || (!tc.expected && d.token != "") {
				t.Fatalf("unexpected authorization: %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "mock") {
				t.Fatal("credential in error")
			}
			d.expires = time.Now().Add(-time.Minute)
			if _, e := d.Send(t.Context(), "hello", "", nil, "id"); e == nil {
				t.Fatal("expired token used")
			}
		})
	}
}

func TestUserDMRejectsWrongSenderOrMissingReceipt(t *testing.T) {
	for _, body := range []string{`{"code":0,"data":{}}`, `{"code":0,"data":{"sender":{"sender_type":"app","id":"ou_bot"},"msg_type":"text","chat_id":"oc_chat","message_id":"om_wrong","create_time":"1200"}}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer example" {
				t.Error("unexpected fallback")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
		}))
		d := UserDM{client: NewOpenLarkClientWithBaseURL("feishu", "app", "secret", server.URL), email: "person@example.org", owner: "ou_owner", token: "example", expires: time.Now().Add(time.Minute), sent: map[string]int64{}}
		receipt, err := d.Send(t.Context(), "hello", "", nil, "request")
		server.Close()
		if err == nil || receipt.ID != "" || d.chat != "" || len(d.sent) > 0 {
			t.Fatal("unverified receipt")
		}
	}
}

func TestUserDMApprovalShowsIdentityAndContents(t *testing.T) {
	for _, action := range []string{"send", "replies"} {
		args := map[string]any{"action": action, "app": "秘书", "email": "person@example.org", "authorization_id": "dm_test"}
		what := "消息原文"
		if action == "send" {
			args["text"] = what
		} else {
			what = "om_first"
			args["message_id"] = what
		}
		p := PresentApproval(toolRequest(protocol.UserDMTool, args), "", "")
		if !strings.Contains(p.Title, "person@example.org") || p.Parts[1].Text != "秘书" || p.Parts[2].Text != what {
			t.Fatalf("missing approval details: %+v", p)
		}
	}
}

func TestPersonalSendRejectsChatOrRecipientList(t *testing.T) {
	for _, address := range []string{"oc_room", "ou_employee", "a@example.org,b@example.org", "<a@example.org>", "x\n@example.org"} {
		d := UserDM{email: address, token: "test", expires: time.Now().Add(time.Minute)}
		if _, e := d.Send(t.Context(), "hello", "", nil, "id"); e == nil {
			t.Fatal("not a mailbox", address)
		}
		c := OpenLarkClient{appID: "bot"}
		if _, e := c.SendPrivateImage(t.Context(), "bot", "name", address, "photo.png", nil, "id"); e == nil || !strings.Contains(e.Error(), "收件人") {
			t.Fatal("bot accepted", address, e)
		}
	}
}
