package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// fileHandlers lets the owner have a file that an answer mentions. It comes from
// the device of that turn, which decides whether to hand it out, and nothing of
// it stays here.
func fileHandlers(h *Hub, mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/sessions/{id}/files", func(w http.ResponseWriter, r *http.Request) { whichFiles(h, w, r) })
	mux.HandleFunc("GET /api/v1/sessions/{id}/file", func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) {
			http.Error(w, say.T("请在本人网页取文件"), http.StatusForbidden)
			return
		}
		ctx := r.Context()
		sess, err := h.store.GetSession(ctx, domain.SessionID(r.PathValue("id")))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		ask := protocol.TurnFileParams{SessionID: sess.ID, Path: r.URL.Query().Get("path")}
		first, err := turnFile(ctx, h, sess.NodeID, ask)
		if err != nil {
			http.Error(w, whyNoFile(ctx, h, sess.NodeID, err), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", cmp.Or(mime.TypeByExtension(filepath.Ext(first.Name)), "application/octet-stream"))
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": first.Name}))
		w.Header().Set("Content-Length", strconv.FormatInt(first.Size, 10))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		for part := first; ; {
			if _, err := w.Write(part.Data); err != nil {
				return
			}
			if ask.Offset += int64(len(part.Data)); ask.Offset >= first.Size {
				return
			}
			// Short of its announced length, the reader sees that it broke off.
			if part, err = turnFile(ctx, h, sess.NodeID, ask); err != nil || len(part.Data) == 0 || part.Size != first.Size || !part.Modified.Equal(first.Modified) {
				panic(http.ErrAbortHandler)
			}
		}
	})
}

// whichFiles tells which of the things an answer puts in code are files that the
// owner can have. Only the device knows, nobody goes by what they look like.
func whichFiles(h *Hub, w http.ResponseWriter, r *http.Request) {
	if !h.ownerWorkspace(r) {
		http.Error(w, say.T("请在本人网页取文件"), http.StatusForbidden)
		return
	}
	var ask struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<18)).Decode(&ask); err != nil || len(ask.Paths) == 0 || len(ask.Paths) > 200 {
		http.Error(w, say.T("请求格式无效"), http.StatusBadRequest)
		return
	}
	sess, err := h.store.GetSession(r.Context(), domain.SessionID(r.PathValue("id")))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	got, err := turnFile(r.Context(), h, sess.NodeID, protocol.TurnFileParams{SessionID: sess.ID, Among: ask.Paths})
	if err != nil {
		http.Error(w, whyNoFile(r.Context(), h, sess.NodeID, err), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"there": got.There})
}

func turnFile(ctx context.Context, h *Hub, node domain.NodeID, ask protocol.TurnFileParams) (out protocol.TurnFileResult, err error) {
	raw, err := h.nodes.callRPC(ctx, node, protocol.MethodTurnFile, ask, 20*time.Second)
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	return out, err
}

func whyNoFile(ctx context.Context, h *Hub, node domain.NodeID, err error) string {
	if errors.Is(err, errNodeOffline) {
		return say.T("文件在 %s 上，它现在不在线。等它连上后再取。", nameOfDevice(ctx, h, node))
	}
	var remote *protocol.WireError
	if errors.As(err, &remote) && remote.Ours { // in the device's words, without which call it was
		err = remote
	}
	return failureReason(ctx, h, err)
}
