package feishu

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/open-alex/alex/pkg/plugin"
)

type spyInboundSink struct {
	admitFn   func(env plugin.InboundEnvelope) plugin.AdmitDecision
	mu        sync.Mutex
	admitted  []plugin.InboundEnvelope
	delivered []plugin.InboundMessage
	doneCh    chan struct{}
}

func (s *spyInboundSink) AdmitInbound(_ context.Context, env plugin.InboundEnvelope) plugin.AdmitDecision {
	s.mu.Lock()
	s.admitted = append(s.admitted, env)
	s.mu.Unlock()
	if s.admitFn != nil {
		return s.admitFn(env)
	}
	return plugin.AdmitDecision{Allow: false, Reason: "deny"}
}

func (s *spyInboundSink) HandleMessage(_ context.Context, msg plugin.InboundMessage) error {
	s.mu.Lock()
	s.delivered = append(s.delivered, msg)
	s.mu.Unlock()
	if s.doneCh != nil {
		select {
		case s.doneCh <- struct{}{}:
		default:
		}
	}
	return nil
}

func (s *spyInboundSink) HandleAction(_ context.Context, _ plugin.ActionCallback) (plugin.ActionResult, error) {
	return plugin.ActionResult{}, nil
}

func newTestFeishuPluginWithMockAPI(t *testing.T, ownerOpenID, botOpenID string, handler http.HandlerFunc) *Plugin {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	p, err := NewPlugin(Config{
		AppID:               "cli_test_app",
		AppSecret:           "sec_test_app",
		OwnerOpenID:         ownerOpenID,
		RequireGroupMention: true,
	}, nil)
	if err != nil {
		t.Fatalf("NewPlugin: %v", err)
	}
	p.baseURL = srv.URL
	p.client = lark.NewClient(
		"cli_test_app",
		"sec_test_app",
		lark.WithOpenBaseUrl(srv.URL),
		lark.WithLogLevel(larkcore.LogLevelError),
	)
	p.mu.Lock()
	p.botOpenID = botOpenID
	p.mu.Unlock()
	return p
}

func makeMessageEvent(msgID, chatID, chatType, threadID, senderOpenID, msgType, content string, mentionOpenIDs ...string) *larkim.P2MessageReceiveV1 {
	senderType := "user"
	mentions := make([]*larkim.MentionEvent, 0, len(mentionOpenIDs))
	for _, oid := range mentionOpenIDs {
		id := oid
		key := "@_user_1"
		mentions = append(mentions, &larkim.MentionEvent{
			Key: &key,
			Id:  &larkim.UserId{OpenId: &id},
		})
	}
	return &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: &senderType,
				SenderId:   &larkim.UserId{OpenId: &senderOpenID},
			},
			Message: &larkim.EventMessage{
				MessageId:   &msgID,
				ChatId:      &chatID,
				ChatType:    &chatType,
				ThreadId:    &threadID,
				MessageType: &msgType,
				Content:     &content,
				Mentions:    mentions,
			},
		},
	}
}

func TestFeishuA10PreDownloadAdmissionAndBotMentionMatrix(t *testing.T) {
	t.Parallel()

	const (
		ownerID = "ou_owner_verified"
		otherID = "ou_colleague_other"
		botID   = "ou_bot_self"
	)

	cases := []struct {
		name            string
		cfgOwner        string
		botID           string
		chatType        string
		chatID          string
		threadID        string
		boundThread     bool
		senderID        string
		mentions        []string
		wantAllow       bool
		wantOwnerChatID string
	}{
		{
			name:            "p2p_owner_allowed_updates_owner_chat_id",
			cfgOwner:        ownerID,
			botID:           botID,
			chatType:        "p2p",
			chatID:          "oc_owner_dm",
			senderID:        ownerID,
			wantAllow:       true,
			wantOwnerChatID: "oc_owner_dm",
		},
		{
			name:            "p2p_non_owner_denied_no_download_no_owner_hijack",
			cfgOwner:        ownerID,
			botID:           botID,
			chatType:        "p2p",
			chatID:          "oc_attacker_dm",
			senderID:        otherID,
			wantAllow:       false,
			wantOwnerChatID: "",
		},
		{
			name:            "p2p_unpaired_empty_owner_fails_closed_no_hijack",
			cfgOwner:        "",
			botID:           botID,
			chatType:        "p2p",
			chatID:          "oc_first_comer",
			senderID:        otherID,
			wantAllow:       false,
			wantOwnerChatID: "",
		},
		{
			name:      "group_owner_mentions_self_allowed",
			cfgOwner:  ownerID,
			botID:     botID,
			chatType:  "group",
			chatID:    "oc_group_1",
			senderID:  ownerID,
			mentions:  []string{botID},
			wantAllow: true,
		},
		{
			name:      "group_owner_mentions_other_person_denied",
			cfgOwner:  ownerID,
			botID:     botID,
			chatType:  "group",
			chatID:    "oc_group_1",
			senderID:  ownerID,
			mentions:  []string{"ou_someone_else"},
			wantAllow: false,
		},
		{
			name:      "group_owner_no_mention_denied",
			cfgOwner:  ownerID,
			botID:     botID,
			chatType:  "group",
			chatID:    "oc_group_1",
			senderID:  ownerID,
			wantAllow: false,
		},
		{
			name:      "group_owner_unknown_bot_open_id_fails_closed",
			cfgOwner:  ownerID,
			botID:     "",
			chatType:  "group",
			chatID:    "oc_group_1",
			senderID:  ownerID,
			mentions:  []string{botID},
			wantAllow: false,
		},
		{
			name:      "group_non_owner_mentions_self_denied",
			cfgOwner:  ownerID,
			botID:     botID,
			chatType:  "group",
			chatID:    "oc_group_1",
			senderID:  otherID,
			mentions:  []string{botID},
			wantAllow: false,
		},
		{
			name:        "group_topic_unbound_no_mention_denied",
			cfgOwner:    ownerID,
			botID:       botID,
			chatType:    "group",
			chatID:      "oc_group_1",
			threadID:    "omt_topic_unbound",
			boundThread: false,
			senderID:    ownerID,
			wantAllow:   false,
		},
		{
			name:        "group_topic_owner_bound_followup_without_mention_allowed",
			cfgOwner:    ownerID,
			botID:       botID,
			chatType:    "group",
			chatID:      "oc_group_1",
			threadID:    "omt_topic_bound",
			boundThread: true,
			senderID:    ownerID,
			wantAllow:   true,
		},
		{
			name:        "group_topic_non_owner_even_if_bound_denied",
			cfgOwner:    ownerID,
			botID:       botID,
			chatType:    "group",
			chatID:      "oc_group_1",
			threadID:    "omt_topic_bound",
			boundThread: true,
			senderID:    otherID,
			mentions:    []string{botID},
			wantAllow:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var apiHits atomic.Int32
			p := newTestFeishuPluginWithMockAPI(t, tc.cfgOwner, tc.botID, func(w http.ResponseWriter, r *http.Request) {
				apiHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"tok","expire":7200,"data":{"items":[{"sender":{"name":"Owner"}}]}}`))
			})

			doneCh := make(chan struct{}, 1)
			sink := &spyInboundSink{
				doneCh: doneCh,
				admitFn: func(env plugin.InboundEnvelope) plugin.AdmitDecision {
					if tc.cfgOwner == "" {
						return plugin.AdmitDecision{Allow: false, Reason: "unpaired_owner"}
					}
					if env.SenderID != tc.cfgOwner {
						return plugin.AdmitDecision{Allow: false, Reason: "non_owner"}
					}
					if env.Target.ChatType != "p2p" && !env.MentionedSelf {
						if env.Target.ThreadID != "" && tc.boundThread {
							return plugin.AdmitDecision{Allow: true, Reason: "owner"}
						}
						return plugin.AdmitDecision{Allow: false, Reason: "group_not_mentioned"}
					}
					return plugin.AdmitDecision{Allow: true, Reason: "owner"}
				},
			}

			// Send an image message so any leak past AdmitInbound would attempt attachment download via HTTP!
			ev := makeMessageEvent(
				"om_msg_"+tc.name,
				tc.chatID,
				tc.chatType,
				tc.threadID,
				tc.senderID,
				"image",
				`{"image_key":"img_v3_secret_check"}`,
				tc.mentions...,
			)
			if err := p.onMessageReceive(context.Background(), ev, sink); err != nil {
				t.Fatalf("onMessageReceive: %v", err)
			}

			if tc.wantAllow {
				select {
				case <-doneCh:
				case <-time.After(3 * time.Second):
					t.Fatalf("expected admitted message to reach HandleMessage")
				}
			} else {
				// Denied path returns synchronously without spawning any download goroutine.
				if gotHits := apiHits.Load(); gotHits != 0 {
					t.Fatalf("denied message must make ZERO Feishu API/download requests, got %d", gotHits)
				}
				sink.mu.Lock()
				delivered := len(sink.delivered)
				sink.mu.Unlock()
				if delivered != 0 {
					t.Fatalf("denied message must not invoke HandleMessage, got %d", delivered)
				}
			}

			p.mu.Lock()
			gotOwnerChat := p.ownerChatID
			p.mu.Unlock()
			if gotOwnerChat != tc.wantOwnerChatID {
				t.Fatalf("ownerChatID = %q, want %q", gotOwnerChat, tc.wantOwnerChatID)
			}
		})
	}
}

func TestFeishuA10ActorDisplayOmitsGroupTitle(t *testing.T) {
	t.Parallel()
	var chatLookupHits atomic.Int32
	p := newTestFeishuPluginWithMockAPI(t, "ou_owner", "ou_bot", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/im/v1/chats/oc_group_renamed" {
			chatLookupHits.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"tok","expire":7200}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"sender":{"name":"Alice"}}]}}`))
	})

	got := p.resolveInboundActorDisplay(context.Background(), "om_1", "ou_owner")
	if got != "Alice" {
		t.Fatalf("expected sender name only 'Alice', got %q", got)
	}
	if chatLookupHits.Load() != 0 {
		t.Fatalf("must never query mutable group chat title for actor display (N7)")
	}
}
