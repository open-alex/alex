package hub

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// searchHistory backs both the search panel and the assistant's own lookup. Each hit keeps
// about 300 characters, starting at most lead characters before the first match.
func searchHistory(ctx context.Context, st *store.Store, query string, limit, lead int, asking domain.ThreadID) ([]store.MessageHit, error) {
	hits, err := st.SearchMessages(ctx, query, limit, asking)
	for i := range hits {
		hits[i].ThreadTitle = cleanThreadTitle(hits[i].ThreadTitle)
		hits[i].Content = excerpt(hits[i].Content, strings.Fields(query), lead)
	}
	return hits, err
}

func excerpt(text string, words []string, lead int) string {
	runes, lower := []rune(text), strings.ToLower(text)
	first := len(runes)
	for _, w := range words {
		if i := strings.Index(lower, strings.ToLower(w)); i >= 0 {
			first = min(first, utf8.RuneCountInString(lower[:i]))
		}
	}
	from := max(0, first-lead)
	to := min(from+300, len(runes))
	out := string(runes[from:to])
	if from > 0 {
		out = "…" + out
	}
	if to < len(runes) {
		out += "…"
	}
	return out
}

// listedThreads are the conversations of the sidebar, or with find= every one with
// those words in its title or in something said there, however long ago.
func listedThreads(r *http.Request, st *store.Store) ([]domain.Thread, error) {
	if words := strings.TrimSpace(r.URL.Query().Get("find")); words != "" {
		return st.FindThreads(r.Context(), words, 200)
	}
	return st.SidebarThreads(r.Context())
}

func threadSearch(ctx context.Context, st *store.Store, query string, asking domain.ThreadID) (map[string]any, error) {
	found, err := searchHistory(ctx, st, query, 10, 100, asking)
	if err != nil {
		return nil, err
	}
	hits := []map[string]any{}
	for _, h := range found {
		title, text := h.ThreadTitle, h.Content
		if h.External {
			// The title is the first thing said in the group.
			title, _ = WrapExternalData("history", "title", title)
			text, _ = WrapExternalData("history", "excerpt", text)
		}
		hits = append(hits, map[string]any{"thread_id": h.ThreadID, "message_id": h.ID, "title": title,
			"date": h.CreatedAt.Local().Format("2006-01-02 15:04"), "from": h.SenderType, "text": text})
	}
	res := map[string]any{"hits": hits}
	if len(hits) == 0 {
		res["hint"] = say.T("没有找到。只匹配原文里出现过的字，请换成两三个字的关键词再搜，多个词用空格隔开。")
	}
	return res, nil
}

func threadList(ctx context.Context, st *store.Store) (map[string]any, error) {
	threads, err := st.ListThreads(ctx, 20)
	if err != nil {
		return nil, err
	}
	for i, th := range threads {
		chat, err := st.GetChat(ctx, th.ChatID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if domain.IsExternalTrustDomain(chat.TrustDomain) {
			threads[i].Title, _ = WrapExternalData("history", "title", cleanThreadTitle(th.Title))
		}
	}
	return map[string]any{"threads": threads}, nil
}
