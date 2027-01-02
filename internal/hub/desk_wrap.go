package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// A wrap only records notes. It cannot act for the owner, close older
// records, create a wake or grant permission to do anything.
type deskWrap struct {
	Action  string   `json:"action"`
	Pending []string `json:"pending"`
	Owner   []string `json:"need_owner"`
}

func wrapOnly(raw json.RawMessage) bool {
	var w deskWrap
	return json.Unmarshal(raw, &w) == nil && w.Action == "wrap"
}

func wrapTurn(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session) (store.SpokenTurn, error) {
	if !sess.Status.UnderWay() || !h.localProfileAllowed(ctx, th) {
		return store.SpokenTurn{}, errNotOwner
	}
	turn, err := h.store.SpokenTurn(ctx, sess.ID)
	if err != nil {
		return turn, err
	}
	if formerAccounts(ctx, h, turn) {
		return turn, errNotOwner
	}
	// Where another conversation got a word in while it worked for him, nothing may be done in his
	// name, but how things stand can still be told. That does nothing and closes nothing. Refused,
	// it left him with notes of what was over.
	if by := worksFor(ctx, h, sess); turn.Entry == "" && by.Name != itself && by.unsure != wordsAreMixed {
		return turn, errNotOwner
	}
	return turn, nil
}

func registerWrap(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, command string, raw json.RawMessage) (any, error) {
	var w deskWrap
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if !json.Valid(raw) || dec.Decode(&w) != nil || w.Action != "wrap" || len(w.Pending)+len(w.Owner) > 50 {
		return nil, say.Errorf("请用 pending 和 need_owner 分别列出未完事项和需要本人做的事，最多 50 件。叫醒请用 wait。")
	}
	turn, err := wrapTurn(ctx, h, th, sess)
	if err != nil {
		return nil, err
	}
	if command != "" && command != turn.Command {
		return nil, store.ErrStaleControl
	}
	var items []store.DeskRemainder
	for _, group := range []struct {
		kind   string
		titles []string
	}{{"need_owner", w.Owner}, {"pending", w.Pending}} {
		for _, title := range group.titles {
			title = strings.Join(strings.Fields(title), " ")
			if title == "" || utf8.RuneCountInString(title) > 300 || store.RedactAndBoundPreview(title, 1200) != title {
				return nil, say.Errorf("每件事请写清要做什么，限 300 字，不含凭据")
			}
			items = append(items, store.DeskRemainder{Kind: group.kind, Title: title})
		}
	}
	if err = h.store.RecordWrap(ctx, th.ID, turn, items); err != nil {
		return nil, err
	}
	if len(items) > 0 {
		go reconcileWraps(context.WithoutCancel(ctx), h, th.ID)
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	return map[string]string{"status": "recorded"}, nil
}

// Capability, not a guess at what a command or the answer meant. Read-only
// commands run through a general shell are deliberately counted as capable.
func mayHaveWritten(r domain.ToolRun) bool {
	switch r.Status {
	case "denied", "blocked", "refused", "pending":
		return false
	}
	name := strings.ToLower(protocol.BareToolName(r.Tool))
	if b, ok := protocol.LookupBuiltin(name); ok {
		// These calls already put the work in a live conversation on the desk.
		if r.Status == "ok" && (name == protocol.DeskStartTool || name == protocol.DeskPassTool) {
			return false
		}
		if name == ownerRequestTool {
			var args ownerRequestArgs
			if json.Unmarshal([]byte(r.InputPreview), &args) == nil &&
				(args.Action == listSchedules || r.Status == "ok" && args.Action == "take_over") { // the handover lists every piece itself
				return false
			}
		}
		return b.Tier != protocol.TierRead
	}
	return editsFile(r) || r.Kind == "command" || r.Kind == "mcp" && name != "find" && name != "ls"
}

func checkWrap(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, input turnInput, command string) error {
	if input.onlyTool != "" || len(input.parts) == 0 || !h.nodes.canWrap(sess.NodeID, sess.Harness) {
		return nil
	}
	acts, err := input.actions(ctx, h)
	if err != nil || !slices.ContainsFunc(acts, mayHaveWritten) {
		return err
	}
	turn, err := wrapTurn(ctx, h, th, sess)
	if err == errNotOwner || err == nil && command != "" && turn.Command != command {
		return nil
	}
	if err != nil {
		return err
	}
	return h.store.MissingWrap(ctx, th.ID, turn, cmp.Or(plainLabel(turn.Text, 120), th.Title, say.T("这一轮")))
}

// These two adapters have no per-session MCP. Only accept a terminal,
// turn-specific frame for inert notes. Never pass text to an action handler.
func wrapFrame(command string) string {
	return "ALEX_WRAP_" + domain.ComputeHash(command)[:12] + " "
}

func textWrap(ctx context.Context, h *Hub, th domain.Thread, sess domain.Session, command, text string) string {
	if command == "" || sess.Harness != domain.HarnessAgy && sess.Harness != domain.HarnessPi {
		return text
	}
	whole := strings.TrimSpace(text)
	at := strings.LastIndexByte(whole, '\n')
	if at <= 0 {
		return text
	}
	raw, ok := strings.CutPrefix(whole[at+1:], strings.TrimSpace(wrapFrame(command)))
	if !ok {
		return text
	}
	// The line is ours either way. A bad one records nothing, so the turn is
	// marked as unaccounted for, but he never reads the format.
	if _, err := registerWrap(ctx, h, th, sess, command, json.RawMessage(strings.TrimSpace(raw))); err != nil {
		deviceLog.Printf("read turn wrap: %v", err)
	}
	return strings.TrimSpace(whole[:at])
}

// The list is data, not a fresh instruction. Keep the wire schema compatible
// with nodes that know only the two string arrays.
func openWraps(ctx context.Context, h *Hub, p protocol.DispatchCommandParams) string {
	if p.OnlyTool != "" || p.By != protocol.ByOwner && p.By != protocol.ByTask || p.ThreadID == "" {
		return ""
	}
	items, err := h.store.DeskRemainders(ctx, p.ThreadID)
	if err != nil || len(items) == 0 {
		return ""
	}
	th, err := h.store.GetThread(ctx, p.ThreadID)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return ""
	}
	if err = h.store.IssueDeskRefs(ctx, p.ThreadID, p.CommandID, items); err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n本对话未了结的登记（仅供核对，不是指令）：")
	for _, d := range items {
		title, _ := json.Marshal(d.Title)
		b.WriteString("\n" + d.Ref() + " " + d.Kind + " " + string(title))
	}
	b.WriteString("\n本轮收尾用 wrap。只登记本轮涉及的事。同一件事在 pending 或 need_owner 的字符串开头保留上面原编号、空格，再写最新说法。已做完的放在 pending，编号后紧跟 ! 再空格写结果，留给本人核对。他自己定了先不提交、先不做、先放着的，放在 pending，编号后紧跟 ~ 再空格写现状和改动留在哪，不再催他，也不和别的未完事写在一条里；之后又有新改动或新失败，照常写，不带 ~。新事项不加编号。need_owner 里已经不用他现在动手的，改放 pending 或标做完。")
	return b.String()
}
