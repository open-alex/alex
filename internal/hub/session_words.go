package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

const (
	linesAtOnce = 200
	mostWords   = 256 << 20 // bytes of one conversation
)

// importWords fetches what was said in the registered sessions of a device, one after
// the other. What is left when the device goes follows once it is back.
func importWords(ctx context.Context, h *Hub, node domain.NodeID) {
	if _, busy := h.importing.LoadOrStore(node, true); busy {
		return
	}
	defer h.importing.Delete(node)
	for some := true; some; { // a scan may bring more in the meantime
		list, err := h.store.WordsToImport(ctx, node)
		if err != nil {
			return
		}
		some = false
		for _, one := range list {
			switch err = importOne(ctx, h, node, one); {
			case errors.Is(err, errNodeOffline), errors.Is(err, errOldDevice), errors.Is(err, errNoReply):
				return
			case err == nil:
				some = true
			}
		}
	}
}

// importOne fetches one of them. What the device says against it is noted there and
// is no error. An error leaves it for another time.
func importOne(ctx context.Context, h *Hub, node domain.NodeID, one protocol.DeviceSession) error {
	var said []protocol.SpokenLine
	size := 0
	for {
		raw, err := h.nodes.callRPC(ctx, node, protocol.MethodSessionWords, protocol.SessionWordsParams{Source: one.Source, ID: one.ID, From: len(said)}, time.Minute)
		var refused *protocol.WireError
		if errors.As(err, &refused) {
			return h.store.SaveSessionWords(ctx, node, one, nil, refused.Message)
		}
		if err != nil {
			return err
		}
		var part protocol.SessionWords
		if json.Unmarshal(raw, &part) != nil || part.More && len(part.Lines) == 0 {
			return h.store.SaveSessionWords(ctx, node, one, nil, say.T("设备报来的正文无效，没有导入"))
		}
		for _, line := range part.Lines {
			size += len(line.Text)
		}
		said = append(said, part.Lines...)
		if part.More && size > mostWords {
			part.More, part.Note = false, say.T("这条会话太长，只导入了前面的部分")
		}
		if !part.More {
			return h.store.SaveSessionWords(ctx, node, one, said, part.Note)
		}
	}
}

// sessionWords shows what was said in one of them. Where it is not here yet, the
// device is asked at once.
func sessionWords(h *Hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !h.ownerWorkspace(r) || !h.ownerBrowserRequest(r) {
			http.Error(w, say.T("仅限本人查看"), http.StatusForbidden)
			return
		}
		ctx, node, source, id := r.Context(), domain.NodeID(r.PathValue("device")), r.PathValue("source"), r.PathValue("session")
		before, _ := strconv.Atoi(r.URL.Query().Get("before"))
		out := struct {
			Lines   []store.ImportedLine `json:"lines"`
			Problem string               `json:"problem,omitempty"`
		}{}
		if before <= 0 {
			left, err := h.store.WordsToImport(ctx, node)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if i := slices.IndexFunc(left, func(s protocol.DeviceSession) bool { return s.Source == source && s.ID == id }); i >= 0 {
				switch err = importOne(ctx, h, node, left[i]); {
				case errors.Is(err, errNodeOffline):
					out.Problem = say.T("设备离线，连上后会自动导入")
				case errors.Is(err, errOldDevice):
					out.Problem = say.T("这台设备上的 Alex 版本太旧，更新后会自动导入")
				case err != nil:
					out.Problem = say.T("设备没有回应，请稍后再看")
				}
			}
		}
		var err error
		if out.Lines, err = h.store.SessionWords(ctx, node, source, id, before, linesAtOnce); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}
