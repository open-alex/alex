package hub

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
)

// Feishu tells what the page tells, in the same words, while a turn works in
// another tier than the one that was chosen.
func TestFeishuSaysWhichTierIsInEffect(t *testing.T) {
	for name, tc := range map[string]struct {
		tier    string
		harness domain.HarnessKind
		started map[string]any
		note    string // empty for nothing
	}{
		"as chosen":             {"auto", domain.HarnessCC, map[string]any{"permission_mode": "auto"}, ""},
		"full not reported":     {"bypass", domain.HarnessCC, map[string]any{"permission_mode": "", "permission_why": protocol.TierUnreported}, "没有回报实际权限"},
		"full reports ask":      {"bypass", domain.HarnessCC, map[string]any{"permission_mode": "default"}, "没有按这一档启动，现在按「询问」执行"},
		"auto it does not have": {"auto", domain.HarnessCC, map[string]any{"permission_mode": "default"}, "Claude 这次没能进入「自动」，现在按「询问」执行"},
		"auto its settings forbid": {"auto", domain.HarnessCC, map[string]any{"permission_mode": "default", "permission_why": protocol.TierOff + "\n~/.claude/settings.json"},
			"「mini」上的 Claude 设置关掉了「自动」，所以每一步都来问你，换模型没有用。要恢复，在那台设备上打开 ~/.claude/settings.json，删掉 disableAutoMode 这一项"},
		"auto a company forbids": {"auto", domain.HarnessCC, map[string]any{"permission_mode": "default", "permission_why": protocol.TierOff + "\n/Library/Application Support/ClaudeCode/managed-settings.json\n~/.claude/settings.json"},
			"这是公司统一下发的设置（/Library/Application Support/ClaudeCode/managed-settings.json 里的 disableAutoMode），要改得找管理员"},
		"auto forbidden, not found where": {"auto", domain.HarnessCC, map[string]any{"permission_mode": "default", "permission_why": protocol.TierOff}, "没找到是哪个文件关的"},
		"full its settings forbid": {"bypass", domain.HarnessCC, map[string]any{"permission_mode": "default", "permission_why": protocol.TierOff + "\n~/.claude/settings.json"},
			"设置关掉了「完全放开」，所以每一步都来问你，换模型没有用。要恢复，在那台设备上打开 ~/.claude/settings.json，删掉 disableBypassPermissionsMode 这一项"},
		"an old device":          {"auto", domain.HarnessCC, map[string]any{}, "到设备页更新它"},
		"limited, asking Codex":  {"default", domain.HarnessCodex, map[string]any{"permission_mode": ""}, "目录里的文件会直接改，不会先问"},
		"limited, asking Claude": {"default", domain.HarnessCC, map[string]any{"permission_mode": ""}, "目录里的文件会直接改，不会先问"},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, mock := feishuDesk(t)
			h.nodes.DisconnectNode("nod_mac")
			mini := newStopDevice(t, h, "mini", runs(tc.harness))
			onlyThese(t, h, tc.harness)
			inSettings(t, h, tc.tier)
			res := tellFeishu(t, h, "om_1", "整理值班手册")
			cmd := mini.dispatched(1)
			tc.started["command_id"], tc.started["cli_session_ref"] = cmd.CommandID, "native"
			mini.event(cmd.SessionID, protocol.EventSessionStarted, tc.started)
			note := ""
			if _, actual := shownTier(t, h, res.ThreadID); actual != nil {
				note = actual.Note
			}
			if !strings.Contains(note, tc.note) || (note == "") != (tc.note == "") {
				t.Fatalf("the page says %q", note)
			}
			if note != "" { // while it works, and not only at the end
				waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_1"), note) }, "the card to say so")
			}
			mini.event(cmd.SessionID, protocol.EventAssistantMessage, map[string]any{"text": "目录写好了", "command_id": cmd.CommandID})
			mini.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
			waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_1"), "目录写好了") }, "the answer")
			if tc.note == "" && strings.Contains(mock.under("om_1"), "执行。") {
				t.Error(mock.under("om_1"))
			}
			// The next turn in the same session starts with it, before the program has said anything.
			if note != "" {
				tellFeishu(t, h, "om_2", "再加一节交接")
				mini.dispatched(2)
				waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_2"), note) }, "the next card to say so")
			}
		})
	}
}

// Without the process there is only the answer, and that says it too. Whoever
// takes over from a program does not take over what was said about it.
func TestFeishuSaysTheTierWithoutACardAndDropsItAtATakeover(t *testing.T) {
	const note = "没能进入「自动」"
	begin := func(t *testing.T, process bool, list ...domain.HarnessKind) (*stopDevice, *mockFeishuOpenAPI, protocol.DispatchCommandParams) {
		mock := newMockFeishuOpenAPI(t)
		h, _ := setupFeishuLiveHub(t, mock, process)
		inSettings(t, h, "auto")
		t.Cleanup(func() { h.StopFeishu(context.Background()) })
		h.nodes.DisconnectNode("nod_test")
		mac := newStopDevice(t, h, "mac", runs(list...))
		onlyThese(t, h, list...)
		tellFeishu(t, h, "om_1", "整理值班手册")
		cmd := mac.dispatched(1)
		mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "native", "permission_mode": "default"})
		return mac, mock, cmd
	}
	t.Run("no card", func(t *testing.T) {
		mac, mock, cmd := begin(t, false, domain.HarnessCC)
		mac.event(cmd.SessionID, protocol.EventAssistantMessage, map[string]any{"text": "目录写好了", "command_id": cmd.CommandID})
		mac.event(cmd.SessionID, protocol.EventSessionCompleted, ending(cmd, map[string]any{}))
		waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_1"), "目录写好了") }, "the answer")
		if said := mock.under("om_1"); !strings.Contains(said, note) {
			t.Fatal(said)
		}
	})
	t.Run("takeover", func(t *testing.T) {
		mac, mock, cmd := begin(t, true, domain.HarnessCC, domain.HarnessCodex)
		waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_1"), note) }, "the card to say so")
		mac.event(cmd.SessionID, protocol.EventSessionError, ending(cmd, map[string]any{"error_class": domain.ErrRateLimit, "message": "429"}))
		took := mac.dispatched(2)
		if took.Harness != domain.HarnessCodex {
			t.Fatal(took.Harness)
		}
		mac.event(took.SessionID, protocol.EventAssistantMessage, ending(took, map[string]any{"text": "目录写好了"}))
		mac.event(took.SessionID, protocol.EventSessionCompleted, ending(took, map[string]any{}))
		waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.shows("card_ck_1"), "目录写好了") }, "the answer")
		if said := mock.shows("card_ck_1"); strings.Contains(said, note) {
			t.Fatal(said)
		}
	})
}

// The note goes away once the program works as it was told, and what others in a
// group read does not have it.
func TestFeishuCardTakesTheTierNoteBack(t *testing.T) {
	snap := feishu.TurnCardSnapshot{State: feishu.TurnStateRunning, Markdown: "正在写目录", Tier: "现在按「询问」执行"}
	if body := feishu.BuildTurnBodyMarkdown(snap, feishu.TurnCardOptions{}); !strings.Contains(body, "现在按「询问」执行") || !strings.Contains(body, "正在写目录") {
		t.Fatal(body)
	}
	snap.Restricted = true
	if body := feishu.BuildTurnBodyMarkdown(snap, feishu.TurnCardOptions{}); strings.Contains(body, "询问") {
		t.Fatal(body)
	}

	h, mac, mock := feishuDesk(t)
	inSettings(t, h, "auto")
	onlyThese(t, h, domain.HarnessCC)
	tellFeishu(t, h, "om_1", "整理值班手册")
	cmd := mac.dispatched(1)
	says := func(mode string) {
		mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "native", "permission_mode": mode})
	}
	card := h.feishuLive.running(cmd.SessionID)
	shown := func() string {
		card.mu.Lock()
		defer card.mu.Unlock()
		return card.snap.Tier
	}
	says("default")
	waitForCondition(t, 5*time.Second, func() bool { return strings.Contains(mock.under("om_1"), "没能进入「自动」") }, "the card to say so")
	says("auto")
	waitForCondition(t, 5*time.Second, func() bool { return shown() == "" }, "the note to go")
}

// A limited device changes files in its directories without asking, whatever the
// tier. Whoever chose to be asked has to read that.
func TestLimitedDevicesSayThatTheyDoNotAsk(t *testing.T) {
	const changes, reads = "这台设备限定了目录，目录里的文件会直接改，不会先问", "这台设备限定了目录，Claude Code 在这里只能读，不会改文件，也不会来问你"
	for name, tc := range map[string]struct {
		harness domain.HarnessKind
		edits   any // what the device says, nil for one that does not
		want    string
	}{
		"Codex":                   {domain.HarnessCodex, "/work", changes},
		"Codex, not told":         {domain.HarnessCodex, nil, changes},
		"Claude in its directory": {domain.HarnessCC, "here", changes},
		"Claude elsewhere":        {domain.HarnessCC, "/elsewhere", reads},
		"Claude with nothing it may change there": {domain.HarnessCC, "", reads},
		"Claude, not told":                        {domain.HarnessCC, nil, changes},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac", runs(tc.harness))
			res := chat(t, h, "整理值班手册", map[string]string{"harness": string(tc.harness), "permission_mode": "default"})
			cmd := mac.dispatched(1)
			sess, err := h.store.GetSession(t.Context(), cmd.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.edits != nil {
				n, err := h.store.GetNode(t.Context(), mac.id)
				if err != nil {
					t.Fatal(err)
				}
				edits := tc.edits
				if edits == "here" {
					edits = sess.CWD
				}
				for i := range n.Harnesses {
					n.Harnesses[i].Capabilities = map[string]any{"edits": edits, "asks": n.Harnesses[i].Harness == domain.HarnessCodex}
				}
				if err := h.store.UpsertNode(t.Context(), n); err != nil {
					t.Fatal(err)
				}
			}
			mac.event(cmd.SessionID, protocol.EventSessionStarted, map[string]any{"command_id": cmd.CommandID, "cli_session_ref": "native", "permission_mode": ""})
			if tier, actual := shownTier(t, h, res.ThreadID); tier != "default" || actual == nil || actual.Note != tc.want {
				t.Errorf("%s, %+v", tier, actual)
			}
		})
	}
}
