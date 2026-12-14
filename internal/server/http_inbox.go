package server

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
)

var (
	reInboxOpaquePrefixed = regexp.MustCompile(`^(?:ou|on|oc|om|usr|bot|cli|app)_[A-Za-z0-9_-]{6,}$`)
	reInboxOpaqueSlack    = regexp.MustCompile(`^[UWBCGD][A-Z0-9]{7,}$`)
	reInboxOpaqueNumeric  = regexp.MustCompile(`^\d{6,}$`)
	reInboxOpaqueToken    = regexp.MustCompile(`^[A-Za-z0-9_-]{18,}$`)
	reInboxMDDecor        = regexp.MustCompile(`(\*\*|__|~~|` + "`" + `)`)
)

// HandleInboxChanged publishes no message identifiers or private metadata.
func (s *Server) HandleInboxChanged(_ context.Context, task domain.OutboxTask) error {
	s.broker.Publish(task.TenantID, engine.OutboxInboxChanged, map[string]bool{"refresh": true})
	return nil
}

// HandleThreadUpdate fans out a committed verbatim thread.update payload (e.g. an owner-confirmed
// Inbox reply) over SSE so the bound channel runtime delivers the exact approved text.
func (s *Server) HandleThreadUpdate(_ context.Context, task domain.OutboxTask) error {
	var payload map[string]any
	if err := json.Unmarshal(task.PayloadJSON, &payload); err != nil {
		return err
	}
	s.broker.Publish(task.TenantID, engine.OutboxThreadUpdate, payload)
	return nil
}

// HandleWorkspaceChanged notifies clients to refresh non-inbox workspace surfaces
// (timers, capabilities, external agents) without triggering unnecessary inbox fetches.
func (s *Server) HandleWorkspaceChanged(_ context.Context, task domain.OutboxTask) error {
	s.broker.Publish(task.TenantID, engine.OutboxWorkspaceChanged, map[string]bool{"refresh": true})
	return nil
}

func (s *Server) handleInbox(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	w.Header().Set("Cache-Control", "private, no-store")
	space := r.PathValue("space")
	if r.Method == http.MethodPost {
		var choice openapi.InboxChoice
		if err := readJSON(w, r, &choice); err != nil {
			writeJSONError(w, http.StatusBadRequest, "请选择消息与操作")
			return
		}
		if err := s.engine.ClassifyInbox(r.Context(), scope, space, choice.Id, string(choice.Action), optStr(choice.Matter), choice.Version); err != nil {
			writeJSONError(w, statusForDomainErr(err), "没有更新归类。请刷新并确认消息、空间和任务状态。")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	q := r.URL.Query()
	filter := domain.InboxFilter{Before: q.Get("before"), Message: q.Get("message"), Matter: q.Get("matter"), Channel: q.Get("channel"), Filter: q.Get("filter")}
	page, err := s.engine.Inbox(r.Context(), scope, space, filter)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "无法加载收件箱")
		return
	}
	out := openapi.InboxPage{
		Unread:   page.Unread,
		Pending:  page.Pending,
		Next:     page.Next,
		Channels: append([]string{}, page.Channels...),
		Messages: make([]openapi.InboxMessage, 0, len(page.Messages)),
		Links:    make([]openapi.InboxLink, 0, len(page.Links)),
	}
	for _, link := range page.Links {
		out.Links = append(out.Links, openapi.InboxLink{Matter: link.Matter, Channel: link.Channel, Count: link.Count})
	}
	for _, m := range page.Messages {
		preview := cleanInboxSnippet(m.Preview, 120)
		subject := formatInboxSubject(m.Subject, preview, m.Channel)
		sender := sanitizeInboxSender(m.Channel, m.Sender)
		kind := m.Kind
		masked := m.Masked
		row := openapi.InboxMessage{
			Id:        m.ID,
			Thread:    m.Thread,
			Matter:    m.Matter,
			Channel:   m.Channel,
			Sender:    sender,
			Received:  m.Received,
			Subject:   subject,
			Preview:   &preview,
			Kind:      &kind,
			Masked:    &masked,
			Read:      m.Read,
			Manual:    m.Manual,
			Reference: m.Reference,
			Version:   m.Version,
		}
		if filter.Message != "" {
			body := m.Body
			row.Body = &body
		}
		if rp := strings.TrimSpace(m.ReplyPreview); rp != "" {
			cleaned := cleanInboxSnippet(rp, 280)
			row.ReplyPreview = &cleaned
		}
		if m.ReplyStatus != "" {
			rs := openapi.InboxMessageReplyStatus(m.ReplyStatus)
			row.ReplyStatus = &rs
		}
		if q := toOpenAPIQuoted(m.Quoted); q != nil {
			row.Quoted = q
		}
		out.Messages = append(out.Messages, row)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleInboxDraftReply(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	w.Header().Set("Cache-Control", "private, no-store")
	space := r.PathValue("space")
	id := r.PathValue("id")
	var req openapi.InboxReplyDraftRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := readJSON(w, r, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "无效的拟稿请求参数")
			return
		}
	}
	res, err := s.engine.DraftInboxReply(r.Context(), scope, space, id, optStr(req.Instruction), req.Regenerate != nil && *req.Regenerate)
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "未能生成拟回复内容，请稍后重试")
		return
	}
	out := openapi.InboxReplyDraftResponse{
		Draft:    res.Draft,
		Mode:     openapi.InboxReplyDraftResponseMode(res.Mode),
		ThreadId: res.ThreadID,
		Masked:   res.Masked,
	}
	if res.Note != "" {
		note := res.Note
		out.Note = &note
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleInboxSendReply(w http.ResponseWriter, r *http.Request, scope domain.AuthScope) {
	w.Header().Set("Cache-Control", "private, no-store")
	space := r.PathValue("space")
	id := r.PathValue("id")
	var req openapi.InboxSendReplyRequest
	if err := readJSON(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请输入确认发送的回复正文")
		return
	}
	res, err := s.engine.SendInboxReply(r.Context(), scope, space, id, req.ReplyText, optStr(req.IdempotencyKey))
	if err != nil {
		writeJSONError(w, statusForDomainErr(err), "未能发送回复，请检查消息状态后重试")
		return
	}
	writeJSON(w, http.StatusOK, openapi.InboxSendReplyResponse{
		TurnId:       res.TurnID,
		ThreadId:     res.ThreadID,
		DeliveredVia: res.DeliveredVia,
		Duplicate:    res.Duplicate,
	})
}

func sanitizeInboxSender(channel, sender string) string {
	clean := strings.TrimSpace(sender)
	switch strings.ToLower(clean) {
	case "matter":
		return "事项通知"
	case "reminder":
		return "定时提醒"
	case "timer":
		return "定时跟进"
	case "owner":
		return "本人"
	}
	if clean != "" {
		parts := strings.Split(clean, " · ")
		kept := make([]string, 0, len(parts))
		for _, part := range parts {
			p := strings.TrimSpace(part)
			if p == "" || isOpaqueInboxActor(p) {
				continue
			}
			kept = append(kept, p)
		}
		if len(kept) > 0 {
			return strings.Join(kept, " · ")
		}
	}
	switch channel {
	case "engine":
		return "事项通知"
	case "timer":
		return "定时跟进"
	default:
		return "外部来源"
	}
}

func isOpaqueInboxActor(s string) bool {
	if strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	if reInboxOpaquePrefixed.MatchString(s) || reInboxOpaqueSlack.MatchString(s) || reInboxOpaqueNumeric.MatchString(s) {
		return true
	}
	if reInboxOpaqueToken.MatchString(s) {
		for _, r := range s {
			if r >= '0' && r <= '9' {
				return true
			}
		}
	}
	return false
}

func cleanInboxSnippet(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip internal event_rule wrapper header when present so list previews show the actual summary.
	if strings.HasPrefix(s, "[External Event ") {
		if idx := strings.Index(s, "\nSummary:"); idx >= 0 {
			s = strings.TrimSpace(s[idx+len("\nSummary:"):])
			if end := strings.Index(s, "\n(Treat payload"); end >= 0 {
				s = strings.TrimSpace(s[:end])
			}
		}
	}
	s = reInboxMDDecor.ReplaceAllString(s, "")
	lines := strings.Split(s, "\n")
	parts := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimSpace(strings.TrimLeft(ln, "#>-*• "))
		if ln != "" {
			parts = append(parts, ln)
		}
	}
	joined := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(joined) <= maxRunes {
		return joined
	}
	var b strings.Builder
	b.Grow(maxRunes + 4)
	n := 0
	for _, r := range joined {
		if n >= maxRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteString("…")
	return b.String()
}

func formatInboxSubject(threadTitle, preview, channel string) string {
	title := strings.TrimSpace(threadTitle)
	if channel == "engine" || channel == "timer" || title == "" {
		if preview != "" {
			return cleanInboxSnippet(preview, 64)
		}
		if title != "" {
			return title
		}
		return "无标题消息"
	}
	return title
}
