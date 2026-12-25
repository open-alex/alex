package hub

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/say"
)

// How Alex looks to the owner: empty for the letter, one of the drawings the page
// has, or a picture as a data URL. It is a few kilobytes and goes with the
// database into every backup.
const faceKey = "alex-face"

var drawnFaces = []string{"spark", "orbit", "leaf", "wave", "peak"}

type alexLook struct {
	Name string `json:"name"`
	Face string `json:"face"`
}

func lookOf(ctx context.Context, h *Hub) (alexLook, error) {
	p, err := h.readSettings()
	face, e := h.store.GetSystemState(ctx, faceKey)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return alexLook{Name: p.Assistant, Face: face}, errors.Join(err, e)
}

// lookHandler takes the name of a drawing, a small square picture, or nothing to
// go back to the letter. The page has cut the picture already.
func (h *Hub) lookHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		face := ""
		if err == nil && strings.HasPrefix(r.Header.Get("Content-Type"), "image/") {
			face, err = plainPicture(raw)
		} else if face = strings.TrimSpace(string(raw)); err == nil && face != "" && !slices.Contains(drawnFaces, face) {
			err = errNoPicture
		}
		if err != nil {
			http.Error(w, errNoPicture.Error(), http.StatusBadRequest)
			return
		}
		if err = h.store.SetSystemState(ctx, faceKey, face); err != nil {
			http.Error(w, say.T("设置保存失败"), http.StatusInternalServerError)
			return
		}
		h.bus.Publish("look.updated", map[string]any{})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	look, err := lookOf(ctx, h)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, look)
}

var errNoPicture = say.Errorf("这张图片用不了，请换一张 PNG 或 JPEG")

// plainPicture draws the picture anew, so nothing that came along with it stays.
func plainPicture(raw []byte) (string, error) {
	size, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || size.Width != size.Height || size.Width < 32 || size.Width > 512 {
		return "", errNoPicture
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", errNoPicture
	}
	var out bytes.Buffer
	if err = jpeg.Encode(&out, img, &jpeg.Options{Quality: 88}); err != nil {
		return "", err
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

// nameOnCard is what the owner calls Alex, for cards in his own private chat.
func nameOnCard(ctx context.Context, h *Hub, target FeishuReplyTarget) string {
	if target.Restricted || target.ChatType != "p2p" {
		return ""
	}
	p, err := h.readSettings()
	if err != nil || p.binding == "" || p.binding != feishuOwnerBinding(h.GetFeishuConfig(ctx)) {
		return ""
	}
	return p.Assistant
}
