package history

import (
	"bytes"
	"cmp"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// Who wrote a row is taken from its fields. What the text says decides nothing.
// Claude Code marks what a person typed with promptSource and origin, and a
// program that runs it with "sdk". What is typed while it works is taken in at
// once as an attachment, or waits for the next turn as "queued".
func claudeRow(row []byte, all bool) (record, bool) {
	has := func(s string) bool { return bytes.Contains(row, []byte(s)) }
	if has(`"type":"ai-title"`) || has(`"type":"custom-title"`) {
		var m struct{ Type, SessionID, AITitle, CustomTitle string }
		if json.Unmarshal(row, &m) == nil && strings.HasSuffix(m.Type, "-title") {
			title := cmp.Or(m.CustomTitle, m.AITitle)
			return record{talk: m.SessionID, title: title, named: m.CustomTitle != ""}, title != ""
		}
	}
	user := has(`"type":"user"`)
	if !user && !has(`"type":"queued_command"`) && (!all || !has(`"type":"assistant"`)) {
		return record{}, false
	}
	if user && has(`"tool_use_id"`) { // what a tool gave back; quotes in a person's words are escaped
		return record{}, false
	}
	var m struct {
		Type, PromptSource, Entrypoint, SessionID, UUID, CWD string
		Timestamp                                            time.Time
		IsSidechain, IsMeta, IsCompactSummary                bool
		Origin                                               json.RawMessage
		Message                                              struct{ Content json.RawMessage }
		Attachment                                           struct {
			Type, CommandMode string
			Prompt, Origin    json.RawMessage
		}
	}
	if json.Unmarshal(row, &m) != nil || m.IsSidechain || m.IsMeta || m.IsCompactSummary {
		return record{}, false
	}
	typed := m.PromptSource == "typed" || m.PromptSource == "queued"
	if m.Type == "attachment" {
		if m.Attachment.Type != "queued_command" || m.Attachment.CommandMode != "prompt" {
			return record{}, false
		}
		typed, m.Origin, m.Message.Content = true, m.Attachment.Origin, m.Attachment.Prompt
	}
	r := record{id: m.UUID, talk: m.SessionID, dir: m.CWD, at: m.Timestamp, text: words(m.Message.Content)}
	if m.Type == "assistant" {
		r.model = true
		return r, true
	}
	var origin struct{ Kind string }
	_ = json.Unmarshal(m.Origin, &origin)
	byProgram := strings.HasPrefix(m.Entrypoint, "sdk") || wrapped(r.text)
	r.owner = typed && origin.Kind == "human" && !byProgram
	r.unsure = !r.owner && (m.PromptSource == "" || origin.Kind == "human") && !byProgram && r.text != ""
	return r, r.owner || r.unsure || all
}

// Codex says in the first row who started the conversation, and since 0.17 with
// every part of a message whether the person or the program wrote it.
func codexRow(row []byte, all bool) (record, bool) {
	has := func(s string) bool { return bytes.Contains(row, []byte(s)) }
	if !has(`"role":"user"`) && !has(`"user_message"`) && !has(`"session_meta"`) && !has(`"turn_context"`) && (!all || !has(`"role":"assistant"`)) {
		return record{}, false
	}
	var m struct {
		Type      string
		Timestamp time.Time
		Payload   struct {
			Type, Role, ID, CWD, Originator, Message string
			SessionID                                string          `json:"session_id"`
			ThreadSource                             string          `json:"thread_source"`
			Source                                   json.RawMessage // text, or an object for a helper
			Content                                  []struct{ Text string }
			Parts                                    struct {
				Meta []struct{ Provenance struct{ Type string } } `json:"content_item_metadata"`
			} `json:"internal_chat_message_metadata_passthrough"`
		}
	}
	if json.Unmarshal(row, &m) != nil {
		return record{}, false
	}
	p := m.Payload
	r := record{at: m.Timestamp, dir: p.CWD}
	switch {
	case m.Type == "session_meta":
		r.talk = p.ID
		if r.talk == "" {
			r.talk = p.SessionID
		}
		r.skip = p.Originator == "alex" || p.Originator == "codex_exec" || p.ThreadSource == "subagent" || bytes.HasPrefix(p.Source, []byte("{")) || string(p.Source) == `"exec"`
		return r, true
	case m.Type == "turn_context":
		return r, p.CWD != ""
	case m.Type == "event_msg" && p.Type == "user_message":
		r.text = request(strings.TrimSpace(p.Message))
		r.owner = !wrapped(r.text)
		return r, true
	case m.Type != "response_item" || p.Type != "message" || p.Role != "user" && p.Role != "assistant":
		return record{}, false
	}
	r.id, r.model = p.ID, p.Role != "user"
	var parts []string
	for i, c := range p.Content {
		if len(p.Parts.Meta) == len(p.Content) && !r.model && p.Parts.Meta[i].Provenance.Type != "user" || wrapped(c.Text) {
			continue
		}
		parts = append(parts, c.Text)
	}
	r.text = request(strings.TrimSpace(strings.Join(parts, "\n")))
	r.owner = !r.model
	return r, r.text != ""
}

// Antigravity keeps one list of everything typed at its prompt. Its own commands
// and those for the shell have a type.
func agyRow(row []byte, _ bool) (record, bool) {
	var m struct {
		Display, Workspace, ConversationID, Type string
		Timestamp                                json.Number // milliseconds
	}
	if json.Unmarshal(row, &m) != nil || m.Type != "" {
		return record{}, false
	}
	ms, err := m.Timestamp.Int64()
	r := record{talk: cmp.Or(m.ConversationID, m.Workspace, "-"), dir: m.Workspace, at: time.UnixMilli(ms), text: strings.TrimSpace(m.Display)}
	r.owner = err == nil && r.text != "" && !wrapped(r.text)
	return r, r.owner
}

// request takes off what the Codex app writes above the words when files came along.
func request(text string) string {
	if strings.HasPrefix(text, "# Files mentioned by the user:") {
		if _, said, ok := strings.Cut(text, "\n## My request"); ok {
			_, said, _ = strings.Cut(said, "\n")
			return strings.TrimSpace(said)
		}
	}
	return text
}

// wrapped tells text that a program put in the place of what a person says. It
// always comes in one pair of tags or, from Codex, under a fixed heading.
func wrapped(text string) bool {
	text = strings.TrimSpace(text)
	return strings.HasPrefix(text, "<") && strings.HasSuffix(text, ">") && strings.Contains(text, "</") ||
		strings.HasPrefix(text, "# AGENTS.md instructions") || strings.HasPrefix(text, "Side conversation boundary.")
}

// Cursor may mark a whole message or just one of its text blocks as a thought.
type speechKind struct {
	Type, Channel                      string
	IsThinking, IsReasoning, Synthetic bool
	Thinking                           json.RawMessage // a flag or the separate reasoning content
}

func (k speechKind) hidden() bool {
	return k.IsThinking || k.IsReasoning || k.Synthetic || string(k.Thinking) == "true" ||
		k.Channel == "analysis" || k.Type == "thinking" || k.Type == "reasoning"
}

type cursorRow struct {
	speechKind
	Role    string
	Message struct {
		speechKind
		Content json.RawMessage
	}
}

func (r cursorRow) text() string {
	if r.hidden() || r.Message.hidden() {
		return ""
	}
	text := words(r.Message.Content)
	if r.Role == "user" {
		return tagged(text, "user_query")
	}
	return text
}

// words are the text parts of a message. Pictures and tool results are left out.
func words(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return strings.TrimSpace(text)
	}
	var blocks []struct {
		speechKind
		Text string
	}
	_ = json.Unmarshal(content, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && !b.hidden() {
			parts = append(parts, b.Text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// Match the entire notification. People also quote these markers in questions.
var (
	backgroundDone = regexp.MustCompile(`^\[BACKGROUND TASK COMPLETED\] Task "[^\n]*" finished in [0-9.hms ]+\. Use background_output with task_id="bg_[\w-]+" to get results\.$`)
	browserDone    = regexp.MustCompile(`^::browser-complete\{(?:[ \t]*\w+="(?:[^"\\\r\n]|\\.)*"[ \t]*)+\}$`)
)

func spokenText(text string) string {
	text = strings.TrimSpace(protocol.Scrub(text))
	if text == "[REDACTED]" || browserDone.MatchString(text) || backgroundDone.MatchString(text) {
		return ""
	}
	if inner, ok := strings.CutPrefix(text, "<system-reminder>"); ok {
		if _, rest, closed := strings.Cut(inner, "</system-reminder>"); closed && rest == "" {
			return ""
		}
	}
	return text
}
