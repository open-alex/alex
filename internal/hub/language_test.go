package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// chineseIn finds Chinese words and punctuation. U+3000 is a wide space the
// cards use as a gap.
var chineseIn = regexp.MustCompile(`[^\n]*[\x{3001}-\x{303f}\x{4e00}-\x{9fff}\x{ff00}-\x{ffef}][^\n]*`)

// setLanguage is the language switch on the page.
func setLanguage(t *testing.T, h *Hub, language string) {
	t.Helper()
	t.Cleanup(func() { say.Use("") })
	cfg := h.GetRuntimeConfig(t.Context())
	cfg.Language = language
	if w := webCall(t, h, "PATCH", "/api/v1/config", cfg, nil); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestFeishuSpeaksTheChosenLanguage(t *testing.T) {
	h, mac, mock := feishuDesk(t)
	read := 0
	// fresh is what Feishu was sent since the last call, once it says all of want.
	fresh := func(want ...string) string {
		t.Helper()
		var words []string
		var sent int
		has := func() bool {
			calls := mock.snapshotCalls()
			words, sent = nil, len(calls)
			for _, c := range calls[read:] {
				if !strings.HasSuffix(c.Path, "/images") {
					words = append(words, cardWords(c.Body))
				}
			}
			for _, w := range want {
				if !strings.Contains(strings.Join(words, "\n"), w) {
					return false
				}
			}
			return true
		}
		waitForCondition(t, 4*time.Second, has, strings.Join(want, " / "))
		read = sent
		return strings.Join(words, "\n")
	}
	english := func(want ...string) {
		t.Helper()
		if left := chineseIn.FindAllString(fresh(want...), -1); left != nil {
			t.Errorf("still Chinese: %q", left)
		}
	}
	turns := 0
	begin := func(text string) protocol.DispatchCommandParams {
		t.Helper()
		turns++
		tellFeishu(t, h, domain.NewID("om"), text)
		cmd := mac.dispatched(turns)
		mac.works(cmd, "cli-mac")
		return cmd
	}
	tap := func(id, decision, want string) {
		t.Helper()
		resp, err := h.handleFeishuCardAction(t.Context(), &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_owner"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": "approval_resolve", "approval_id": id, "decision": decision}},
		}})
		if err != nil || resp.Toast == nil || resp.Card == nil {
			t.Fatalf("%+v %v", resp, err)
		}
		raw, _ := json.Marshal(resp)
		words := cardWords(string(raw))
		if left := chineseIn.FindAllString(words, -1); left != nil || !strings.Contains(words, want) {
			t.Errorf("no %q or still Chinese %q in %s", want, left, words)
		}
	}
	ask := func(cmd protocol.DispatchCommandParams, id, payload string) {
		t.Helper()
		mac.event(cmd.SessionID, protocol.EventApprovalRequested, map[string]any{"approval_id": id, "kind": "tool_perm", "payload": payload})
	}

	setLanguage(t, h, "en")

	cmd := begin("/new Check the build")
	english("Working on it") // else the next step may be the first thing on the card
	mac.event(cmd.SessionID, protocol.EventToolStarted, map[string]any{"id": "one", "tool": "mcp__alex__alex_read_file_scoped", "target": "README.md", "kind": "file"})
	english("Read file")
	ask(cmd, "apr_yes", `{"command":"git push origin main","cwd":"/srv"}`)
	english("Waiting for you", "Approve", "Deny", "Run a command in /srv on ")
	tap("apr_yes", "approve", "Approved")
	ask(cmd, "apr_no", `{"tool":"write","args":{"path":"a.txt","content":"hello"}}`)
	english("Write file: a.txt", "Content to write", "hello")
	tap("apr_no", "deny", "Denied")
	mac.answers(cmd, "| Check | Result |\n|---|---|\n| build | green |")
	english("Took", "green")

	cmd = begin("/new Publish the list")
	mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrProtocol, "message": "exit status 1"}))
	english("Run failed", "Retry")

	cmd = begin("/new Tidy the handbook")
	ask(cmd, "apr_open", `{"tool":"Bash","args":{"command":"rm -r old","dangerouslyDisableSandbox":true,"description":"Tidy up"},"start_dir":"/srv"}`)
	english("rm -r old", "Outside the sandbox", "Starts in: /srv", "Claude says: Tidy up")
	mac.event(cmd.SessionID, protocol.EventAssistantDelta, map[string]any{"command_id": cmd.CommandID, "text": "There are three chapters"})
	tellFeishu(t, h, "om_stop", "/stop")
	mac.killed(cmd)
	english("three chapters", "Stopped.", "Not run")

	for id, text := range map[string]string{"om_status": "/status", "om_help": "/help", "om_process": "/process"} {
		tellFeishu(t, h, id, text)
	}
	english("Alex on Feishu", "Commands", "Showing the process")
	mac.drop()
	if _, err := h.HandleFeishuInbound(t.Context(), FeishuInboundEvent{MessageID: "om_off", ChatID: "oc_dm", ChatType: "p2p", SenderID: "ou_owner", MsgType: "text",
		Text: "/new Look at the alerts", ownerBinding: feishuOwnerBinding(h.GetFeishuConfig(t.Context()))}); err != nil {
		t.Logf("not started: %v", err)
	}
	english("Not sent", "No device is online")

	mac.connect()
	setLanguage(t, h, "")
	cmd = begin("/new Check it again")
	ask(cmd, "apr_zh", `{"command":"make deploy"}`)
	if words := fresh("make deploy"); !strings.Contains(words, "批准") || strings.Contains(words, "Approve") {
		t.Errorf("not back in Chinese: %s", words)
	}
}

// The device runs elsewhere and only learns the language from what it is sent.
func TestTheDeviceIsToldTheLanguage(t *testing.T) {
	h, mac := ownerDesk(t)
	told := func() string {
		mac.mu.Lock()
		defer mac.mu.Unlock()
		return mac.got[len(mac.got)-1].Language
	}
	chat(t, h, "one", nil)
	mac.dispatched(1)
	if got := told(); got != "" {
		t.Fatalf("Chinese is said as %q", got)
	}
	setLanguage(t, h, "en")
	chat(t, h, "two", nil)
	mac.dispatched(2)
	if got := told(); got != "en" {
		t.Fatalf("told %q", got)
	}
}

func TestTiersAreNamedInTheChosenLanguage(t *testing.T) {
	h := newTestHub(t)
	tiers := func() map[string]domain.ModelTier {
		var all struct{ Tiers []domain.ModelTier }
		w := webCall(t, h, "GET", "/api/v1/tiers", nil, nil)
		if err := json.Unmarshal(w.Body.Bytes(), &all); err != nil {
			t.Fatal(err, w.Body)
		}
		byID := map[string]domain.ModelTier{}
		for _, one := range all.Tiers {
			byID[string(one.ID)] = one
		}
		return byID
	}
	zh := tiers()["workhorse"]
	setLanguage(t, h, "en")
	en := tiers()
	if en["workhorse"].Name != "Everyday" {
		t.Fatalf("%+v", en["workhorse"])
	}
	for _, one := range en {
		if left := chineseIn.FindAllString(one.Name+"\n"+one.Description, -1); left != nil {
			t.Errorf("%s: %q", one.ID, left)
		}
	}
	// The page sends back the name it shows, with whatever else was changed.
	save := func(id, name string) {
		t.Helper()
		if w := webCall(t, h, "PUT", "/api/v1/tiers/"+id, map[string]any{"name": name, "description": en[id].Description, "candidates": []map[string]string{{"harness": "fake"}}}, nil); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	save("workhorse", en["workhorse"].Name)
	save("fast", "My own name")
	setLanguage(t, h, "")
	if back := tiers(); back["workhorse"].Name != zh.Name || back["workhorse"].Description != zh.Description || back["fast"].Name != "My own name" {
		t.Errorf("%+v\n%+v", back["workhorse"], back["fast"])
	}
}

// A sentence of ours goes to the owner as it is. A program's own message comes
// with what to do next. That used to be told apart by the Chinese in it.
func TestFailuresAreExplainedInTheChosenLanguage(t *testing.T) {
	h := newTestHub(t)
	setLanguage(t, h, "en")
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"ours", say.Errorf("机器人没有连上"), "The bot is not connected."},
		{"a refusal", feishu.RefusalError("它就在这条对话里"), "."},
		{"ours, from a device", &protocol.WireError{Message: "The disk is full", Ours: true}, "The disk is full."},
		{"a program's", errors.New("exit status 1"), "Something went wrong inside Alex (exit status 1)"},
		{"a program's, from a device", &protocol.WireError{Message: "exit status 1"}, "Something went wrong inside Alex (exit status 1)"},
	} {
		got := failureReason(t.Context(), h, tc.err)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "inside Alex") != strings.HasPrefix(tc.name, "a program") || chineseIn.MatchString(got) {
			t.Errorf("%s: %s", tc.name, got)
		}
	}
	say.Use("")
	if got := failureReason(t.Context(), h, &protocol.WireError{Message: "磁盘满了"}); got != "磁盘满了。" {
		t.Errorf("a device from before this could say so: %s", got)
	}
}

func TestLoginPageSpeaksTheChosenLanguage(t *testing.T) {
	defer say.Use("")
	for language, want := range map[string]string{"": `<html lang="zh-CN">`, "en": `<html lang="en">`} {
		say.Use(language)
		w := httptest.NewRecorder()
		(&PrivateWeb{}).loginScreen(w, http.StatusUnauthorized, true, "/")
		body := w.Body.String()
		if !strings.Contains(body, want) || chineseIn.MatchString(body) != (language == "") {
			t.Errorf("%q: %s", language, body)
		}
	}
}
