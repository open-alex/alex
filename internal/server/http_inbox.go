package server

import (
	"context"
	"github.com/open-alex/alex/api/gen/openapi"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/engine"
	"net/http"
)

// HandleInboxChanged publishes no message identifiers or private metadata.
func (s *Server) HandleInboxChanged(_ context.Context, task domain.OutboxTask) error {
	s.broker.Publish(task.TenantID, engine.OutboxInboxChanged, map[string]bool{"refresh": true})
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
	out := openapi.InboxPage{Unread: page.Unread, Pending: page.Pending, Next: page.Next, Channels: append([]string{}, page.Channels...), Messages: make([]openapi.InboxMessage, 0, len(page.Messages))}
	out.Links = make([]openapi.InboxLink, 0, len(page.Links))
	for _, link := range page.Links {
		out.Links = append(out.Links, openapi.InboxLink{Matter: link.Matter, Channel: link.Channel, Count: link.Count})
	}
	for _, m := range page.Messages {
		row := openapi.InboxMessage{Id: m.ID, Thread: m.Thread, Matter: m.Matter, Channel: m.Channel, Sender: m.Sender, Received: m.Received, Subject: m.Subject, Read: m.Read, Manual: m.Manual, Reference: m.Reference, Version: m.Version}
		if filter.Message != "" {
			row.Body = &m.Body
		} else if m.Subject == "" || m.Channel == "timer" || m.Channel == "engine" {
			row.Subject = m.Body
		}
		out.Messages = append(out.Messages, row)
	}
	writeJSON(w, http.StatusOK, out)
}
