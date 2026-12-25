package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/say"
)

const keptProfiles = 5

func (h *Hub) profileVersions() string {
	return filepath.Join(filepath.Dir(h.profilePath()), "versions")
}

// keepProfile puts the profile aside that is about to be replaced.
func keepProfile(h *Hub) error {
	raw, err := os.ReadFile(h.profilePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	dir := h.profileVersions()
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, strconv.FormatInt(h.now().UnixNano(), 10)+".md"), raw, 0o600); err != nil {
		return err
	}
	kept := keptBefore(dir)
	for _, id := range kept[min(keptProfiles, len(kept)):] {
		err = errors.Join(err, os.Remove(filepath.Join(dir, id+".md")))
	}
	return err
}

// keptBefore lists them, the latest first.
func keptBefore(dir string) (ids []string) {
	files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	for _, f := range files {
		ids = append(ids, strings.TrimSuffix(filepath.Base(f), ".md"))
	}
	slices.Sort(ids)
	slices.Reverse(ids)
	return ids
}

type keptProfile struct {
	ID      string           `json:"id"`
	At      time.Time        `json:"at"`
	Profile personalSettings `json:"profile"`
}

// profileVersionsHandler shows earlier profiles and goes back to one. Who may see
// the profile is not part of a version. The caller holds settingsMu.
func (h *Hub) profileVersionsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	kept := []keptProfile{}
	for _, id := range keptBefore(h.profileVersions()) {
		nano, err := strconv.ParseInt(id, 10, 64)
		p, e := readProfile(filepath.Join(h.profileVersions(), id+".md"))
		if err == nil && e == nil {
			kept = append(kept, keptProfile{id, time.Unix(0, nano), p})
		}
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, kept)
		return
	}
	var q struct {
		ID       string `json:"id"`
		Revision string `json:"revision"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&q) != nil {
		http.Error(w, say.T("请求无效"), http.StatusBadRequest)
		return
	}
	now, err := h.readSettings()
	i := slices.IndexFunc(kept, func(k keptProfile) bool { return k.ID == q.ID })
	if err != nil || i < 0 || now.Revision != q.Revision {
		http.Error(w, say.T("设置已在其他位置更新，请刷新后再保存"), http.StatusConflict)
		return
	}
	p, old := now, kept[i].Profile
	p.Name, p.Assistant, p.Preferences, p.Style = old.Name, old.Assistant, old.Preferences, old.Style
	p.Focus, p.Tools, p.Projects = old.Focus, old.Tools, old.Projects
	p.retainManualEdits(now)
	if profileLoses(now, p) {
		err = noteForgotten(r.Context(), h)
	}
	if err = errors.Join(err, h.writeSettings(p)); err != nil {
		http.Error(w, say.T("保存失败，请检查档案目录"), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, p)
}
