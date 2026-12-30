package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/feishu"
)

func TestParseFeishuInboundLineNestedV2Envelope(t *testing.T) {
	line := `{
		"schema": "2.0",
		"header": {
			"event_id": "evt_001",
			"event_type": "im.message.receive_v1",
			"create_time": "1766130000000"
		},
		"event": {
			"sender": {
				"sender_type": "user",
				"sender_id": {
					"open_id": "ou_sender_123",
					"user_id": "u_fallback"
				}
			},
			"message": {
				"message_id": "om_nested_001",
				"chat_id": "oc_group_abc",
				"parent_id": "om_parent_001",
				"root_id": "om_root_001",
				"message_type": "text",
				"content": "{\"text\":\"@_user_1 check build status\"}",
				"mentions": [
					{"key": "@_user_1", "id": {"open_id": "ou_bot_999"}, "name": "Alex"}
				]
			}
		}
	}`

	ev, ok := ParseFeishuInboundLine(line)
	if !ok {
		t.Fatal("expected nested v2 envelope to parse")
	}
	if ev.MessageID != "om_nested_001" {
		t.Fatalf("MessageID=%q", ev.MessageID)
	}
	if ev.ChatID != "oc_group_abc" {
		t.Fatalf("ChatID=%q", ev.ChatID)
	}
	if ev.ParentID != "om_parent_001" {
		t.Fatalf("ParentID=%q", ev.ParentID)
	}
	if ev.SenderID != "ou_sender_123" {
		t.Fatalf("SenderID=%q", ev.SenderID)
	}
	if ev.MsgType != "text" {
		t.Fatalf("MsgType=%q", ev.MsgType)
	}
	if ev.Text != "@_user_1 check build status" {
		t.Fatalf("Text=%q", ev.Text)
	}
	if ev.IsMention {
		t.Fatal("somebody is mentioned, but nobody has looked who")
	}
	if ev.settleMention("ou_bot_999"); !ev.IsMention {
		t.Fatal("it was the bot")
	}
	if ev.settleMention(""); ev.IsMention {
		t.Fatal("a guess")
	}
}

func TestParseFeishuInboundLineNestedPostAndAudioAndBotSkip(t *testing.T) {
	postLine := `{
		"schema": "2.0",
		"event": {
			"sender": {"sender_type": "user", "sender_id": {"open_id": "ou_post"}},
			"message": {
				"message_id": "om_post_1",
				"chat_id": "oc_post",
				"root_id": "om_root_post",
				"message_type": "post",
				"content": "{\"title\":\"Deploy\",\"content\":[[{\"tag\":\"text\",\"text\":\"step 1\"}]]}"
			}
		}
	}`
	ev, ok := ParseFeishuInboundLine(postLine)
	if !ok || ev.ParentID != "om_root_post" || ev.Text != "Deploy\nstep 1" {
		t.Fatalf("unexpected post parse: ok=%v ev=%+v", ok, ev)
	}

	botLine := `{
		"schema": "2.0",
		"event": {
			"sender": {"sender_type": "bot", "sender_id": {"open_id": "ou_bot"}},
			"message": {
				"message_id": "om_bot_echo",
				"chat_id": "oc_1",
				"message_type": "text",
				"content": "{\"text\":\"self echo\"}"
			}
		}
	}`
	if _, ok := ParseFeishuInboundLine(botLine); ok {
		t.Fatal("expected bot self-echo message to be ignored")
	}
}

func TestParseFeishuInboundLineLarkCLIFlattenedAndLegacyFlat(t *testing.T) {
	// Actual lark-cli 1.0.99 `event consume im.message.receive_v1` schema.
	cliLine := `{
		"type": "im.message.receive_v1",
		"event_id": "evt_cli_1",
		"message_id": "om_cli_001",
		"chat_id": "oc_cli_group",
		"chat_type": "group",
		"sender_id": "ou_cli_user",
		"sender_type": "user",
		"message_type": "text",
		"reply_to": "om_cli_parent",
		"content": "hello from lark-cli",
		"mentions": [{"id": "ou_bot", "key": "@_user_1", "name": "Alex"}]
	}`
	ev, ok := ParseFeishuInboundLine(cliLine)
	if !ok {
		t.Fatal("expected flattened lark-cli line to parse")
	}
	if ev.MessageID != "om_cli_001" || ev.ChatID != "oc_cli_group" || ev.ParentID != "om_cli_parent" || ev.SenderID != "ou_cli_user" || ev.MsgType != "text" || ev.Text != "hello from lark-cli" {
		t.Fatalf("unexpected lark-cli parse: %+v", ev)
	}

	// Legacy flat FeishuInboundEvent shape.
	legacyLine := `{"message_id":"om_leg_1","chat_id":"oc_leg","parent_id":"om_leg_p","sender_id":"ou_leg","msg_type":"text","text":"hi legacy","is_mention":true}`
	ev2, ok := ParseFeishuInboundLine(legacyLine)
	if !ok || ev2.MessageID != "om_leg_1" || ev2.Text != "hi legacy" || !ev2.IsMention {
		t.Fatalf("unexpected legacy parse: ok=%v ev=%+v", ok, ev2)
	}

	if _, ok := ParseFeishuInboundLine("not json"); ok {
		t.Fatal("expected invalid JSON to return ok=false")
	}
	if _, ok := ParseFeishuInboundLine("   "); ok {
		t.Fatal("expected blank line to return ok=false")
	}
}

func TestParseFeishuRecallLine(t *testing.T) {
	if id, ok := feishu.ParseRecallLine(`{"message_id":"om_rec_flat"}`); !ok || id != "om_rec_flat" {
		t.Fatalf("flat recall failed: id=%q ok=%v", id, ok)
	}
	if id, ok := feishu.ParseRecallLine(`{"schema":"2.0","event":{"message_id":"om_rec_nested"}}`); !ok || id != "om_rec_nested" {
		t.Fatalf("nested recall failed: id=%q ok=%v", id, ok)
	}
	if id, ok := feishu.ParseRecallLine(`{"schema":"2.0","event":{"message":{"message_id":"om_rec_msg"}}}`); !ok || id != "om_rec_msg" {
		t.Fatalf("nested message recall failed: id=%q ok=%v", id, ok)
	}
	if _, ok := feishu.ParseRecallLine(`{"other":"x"}`); ok {
		t.Fatal("expected missing message_id recall to return ok=false")
	}
}
