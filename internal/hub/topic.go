package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// topicsOf tells which matter each of these conversations belongs to, if that took
// more than one. The list, the timeline and a look back all go by it.
func topicsOf(ctx context.Context, h *Hub, ids ...domain.ThreadID) (map[domain.ThreadID]*store.Topic, error) {
	topics, err := h.store.Topics(ctx, ids)
	for _, in := range topics {
		in.Title = feishu.CleanThreadTitle(in.Title)
	}
	return topics, err
}

type regrouped struct {
	Change string            `json:"change"` // takes it back
	Topic  *store.Topic      `json:"topic,omitempty"`
	Moved  []domain.ThreadID `json:"moved"`
}

func topicHandlers(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/threads/{thread}/topic-notes", h.topicNotesHTTP)
	mux.HandleFunc("POST /api/v1/threads/{thread}/topic-notes", h.topicNotesHTTP)
	regroup := func(field string, do func(ctx context.Context, id, other domain.ThreadID) (store.TopicChange, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			body := map[string]domain.ThreadID{}
			if field != "" && (json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body) != nil || body[field] == "") {
				http.Error(w, say.T("没有说归到哪一件"), http.StatusBadRequest)
				return
			}
			c, err := do(r.Context(), domain.ThreadID(r.PathValue("thread")), body[field])
			answerRegrouped(h, w, r, c, err)
		}
	}
	mux.HandleFunc("PUT /api/v1/threads/{thread}/topic", regroup("with", h.store.FileThread))
	mux.HandleFunc("DELETE /api/v1/threads/{thread}/topic", func(w http.ResponseWriter, r *http.Request) {
		id := domain.ThreadID(r.PathValue("thread"))
		if r.URL.Query().Has("advice") {
			err := h.store.DismissTopicAdvice(r.Context(), id, domain.ThreadID(r.URL.Query().Get("advice")))
			if err != nil {
				answerRegrouped(h, w, r, store.TopicChange{}, err)
				return
			}
			h.bus.Publish("thread.updated", map[string]any{"thread_id": id})
			writeJSON(w, http.StatusOK, map[string]bool{"dismissed": true})
			return
		}
		c, err := h.store.SplitThread(r.Context(), id)
		answerRegrouped(h, w, r, c, err)
	})
	mux.HandleFunc("POST /api/v1/topics/{thread}/merge", regroup("into", h.store.MergeTopics))
	mux.HandleFunc("POST /api/v1/topics/changes/{change}/undo", func(w http.ResponseWriter, r *http.Request) {
		c := store.TopicChange{ID: r.PathValue("change")}
		moved, err := h.store.UndoTopicChange(r.Context(), c.ID)
		if c.Moved = moved; len(moved) > 0 {
			c.Topic = moved[0]
		}
		answerRegrouped(h, w, r, c, err)
	})
}

func answerRegrouped(h *Hub, w http.ResponseWriter, r *http.Request, c store.TopicChange, err error) {
	var topics map[domain.ThreadID]*store.Topic
	if err == nil {
		h.bus.Publish("thread.updated", map[string]any{}) // those left behind and those joined count one more or less
		topics, err = topicsOf(r.Context(), h, c.Topic)
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, regrouped{Change: c.ID, Topic: topics[c.Topic], Moved: c.Moved})
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, say.T("没有找到，请刷新后再试"), http.StatusNotFound)
	case errors.Is(err, store.ErrTogether):
		http.Error(w, say.T("本来就是这样归的"), http.StatusConflict)
	case errors.Is(err, store.ErrNoMatter):
		http.Error(w, say.T("群里的对话、闲聊、问进度和回顾不归到哪一件事里"), http.StatusConflict)
	case errors.Is(err, store.ErrChangedSince):
		http.Error(w, say.T("之后又改过，撤不回去了"), http.StatusConflict)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
