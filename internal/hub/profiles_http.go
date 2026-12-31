package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

type profileView struct {
	domain.ProfileContent
	ID          string               `json:"id"`
	Enabled     bool                 `json:"enabled"`
	Revision    int64                `json:"revision"`
	UpdatedAt   time.Time            `json:"updated_at"`
	StyleWith   []domain.ProfileItem `json:"style_with"`
	SourcesWith []domain.ProfileItem `json:"sources_with"`
	Bot         *profileBotView      `json:"bot,omitempty"`
}

// profileBotView never carries the key, nor the name it is kept under.
type profileBotView struct {
	AppID string `json:"app_id"`
	Brand string `json:"brand"`
	// State is off, waiting for the main bot, connecting, connected or failed.
	State   string `json:"state"`
	Problem string `json:"problem,omitempty"`
	// Nameless is why it does not know whether it was mentioned in a group.
	Nameless string `json:"nameless,omitempty"`
	// Stranger tells that it does not take the owner for himself in a private
	// chat, since the main bot is not set up to say who he is.
	Stranger bool `json:"stranger,omitempty"`
}

func viewProfiles(ctx context.Context, h *Hub) ([]profileView, error) {
	list, err := h.store.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	stranger := feishuOwnerBinding(h.GetFeishuConfig(ctx)) == ""
	h.feishuMgr.mu.Lock()
	defer h.feishuMgr.mu.Unlock()
	out := []profileView{}
	for _, p := range list {
		v := profileView{ProfileContent: p.ProfileContent, ID: p.ID, Enabled: p.Enabled, Revision: p.Revision, UpdatedAt: p.UpdatedAt,
			StyleWith: []domain.ProfileItem{}, SourcesWith: []domain.ProfileItem{}}
		for _, other := range list {
			if other.ID != p.ID && other.PersonaID == p.PersonaID {
				v.StyleWith = append(v.StyleWith, domain.ProfileItem{ID: other.ID, Name: other.Name})
			}
			if other.ID != p.ID && other.AgentID == p.AgentID {
				v.SourcesWith = append(v.SourcesWith, domain.ProfileItem{ID: other.ID, Name: other.Name})
			}
		}
		if p.Bot.AppID != "" {
			v.Bot = &profileBotView{AppID: p.Bot.AppID, Brand: p.Bot.Brand, State: "waiting", Stranger: stranger}
			if !p.Enabled {
				v.Bot.State = "off"
			} else if b := h.feishuMgr.bots[feishuOwnerBinding(feishu.BotConfig(p))]; b != nil {
				v.Bot.State, v.Bot.Problem, v.Bot.Nameless = b.state, b.problem, h.feishuMgr.nameless[b.scope]
			}
		}
		out = append(out, v)
	}
	return out, nil
}

var errTooLong = say.Errorf("文字太长了，请精简后再保存")

// checkProfile accepts what the owner picks from the lists he has. Something
// picked before that is gone by now may stay: the page tells him, and taking it
// away behind his back would hide what the profile was made for.
func checkProfile(ctx context.Context, h *Hub, id string, in *store.ProfileSave) error {
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n == 0 || n > 32 {
		return say.Errorf("名字要写，最多 32 个字")
	}
	if len(in.Solves)+len(in.NotFor)+len(in.Style) > maxProfileBytes {
		return errTooLong
	}
	if in.WaitMinutes < 1 || in.WaitMinutes > 24*60 {
		return say.Errorf("等待时间要在 1 分钟到 24 小时之间")
	}
	var before domain.Profile
	var err error
	if id != "" {
		if before, err = h.store.GetProfile(ctx, id); err != nil {
			return err
		}
	}
	there, err := profileChoices(ctx, h)
	if err != nil {
		return err
	}
	toolKey := func(t domain.ProfileTool) string { return t.Service + "\x00" + t.Tool + "\x00" + t.Digest }
	if err = checkPicks(in.Tools, before.Tools, there.Tools, toolKey, func(t domain.ProfileTool) string { return t.Service + " · " + t.Tool }); err != nil {
		return err
	}
	self := func(s string) string { return s }
	if err = checkPicks(in.Skills, before.Skills, there.Skills, self, self); err != nil {
		return err
	}
	itemKey, itemName := func(i domain.ProfileItem) string { return i.ID + "\x00" + i.Digest }, func(i domain.ProfileItem) string { return i.Name }
	for _, l := range [][3][]domain.ProfileItem{{in.Repos, before.Repos, there.Repos}, {in.Docs, before.Docs, there.Docs}, {in.Devices, before.Devices, there.Devices}} {
		if err = checkPicks(l[0], l[1], l[2], itemKey, itemName); err != nil {
			return err
		}
	}
	return nil
}

func checkPicks[T any](picked, before, there []T, key, name func(T) string) error {
	known := map[string]bool{}
	for _, one := range slices.Concat(before, there) {
		known[key(one)] = true
	}
	for _, one := range picked {
		if !known[key(one)] {
			return say.Errorf("「%s」变过或不在了，请刷新后重新选", name(one))
		}
		delete(known, key(one)) // nothing twice
	}
	return nil
}

// profileChoices is everything there is to pick from today.
func profileChoices(ctx context.Context, h *Hub) (domain.ProfileContent, error) {
	var c domain.ProfileContent
	services, err := h.connections(ctx)
	if err != nil {
		return c, err
	}
	for name, s := range services.Items {
		for _, t := range s.Tools {
			if s.Allowed[t.Name] {
				c.Tools = append(c.Tools, domain.ProfileTool{Service: name, Tool: t.Name, Digest: t.Digest})
			}
		}
	}
	library, err := h.skillLibrary(ctx)
	if err != nil {
		return c, err
	}
	for _, s := range library.Items {
		c.Skills = append(c.Skills, s.Name)
	}
	repos, err := h.repoState(ctx)
	if err != nil {
		return c, err
	}
	for _, g := range repos.groups() {
		c.Repos = append(c.Repos, domain.ProfileItem{ID: g.ID, Name: g.Name})
	}
	ag, _, err := h.EnsureDefaults(ctx)
	if err != nil {
		return c, err
	}
	if idx := h.gateway.sag2(); idx != nil {
		docs, err := idx.Inventory(ctx, string(ag.ID))
		if err != nil {
			return c, err
		}
		for _, d := range docs {
			if d.Status == "active" && d.Kind != "archive" {
				c.Docs = append(c.Docs, domain.ProfileItem{ID: d.ID, Name: d.Title, Digest: d.Digest})
			}
		}
	}
	nodes, err := h.store.ListNodes(ctx)
	for _, n := range nodes {
		c.Devices = append(c.Devices, domain.ProfileItem{ID: string(n.ID), Name: n.Name})
	}
	return c, err
}

// answerPage writes what came of a request of the owner's page. gone is for what
// it was about and what is not there any more.
func answerPage(w http.ResponseWriter, out any, err error, gone string) {
	var bad *json.SyntaxError
	var tooBig *http.MaxBytesError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, out)
	case errors.Is(err, sql.ErrNoRows):
		http.Error(w, gone, http.StatusNotFound)
	case errors.Is(err, store.ErrProfileChanged):
		http.Error(w, err.Error(), http.StatusConflict)
	case say.Ours(err):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.As(err, &tooBig):
		http.Error(w, errTooLong.Error(), http.StatusBadRequest)
	case errors.As(err, &bad):
		http.Error(w, "invalid json", http.StatusBadRequest)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func profileRoutes(h *Hub, mux *http.ServeMux) {
	// Whatever a request did, the answer is the list as it is now.
	handle := func(pattern string, do func(r *http.Request, id string) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if !h.ownerBrowserRequest(r) {
				http.Error(w, say.T(profilesAreHis), http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
			out, err := do(r, r.PathValue("id"))
			if err == nil && out == nil {
				out, err = viewProfiles(r.Context(), h)
				h.bus.Publish("profile.updated", map[string]any{"profile_id": r.PathValue("id")})
			}
			answerPage(w, out, err, say.T("这份 profile 或这一版不在了，请刷新"))
		})
	}
	handle("GET /api/v1/profiles", func(r *http.Request, _ string) (any, error) {
		return viewProfiles(r.Context(), h)
	})
	handle("POST /api/v1/profiles", func(r *http.Request, _ string) (any, error) {
		var in store.ProfileSave
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		if err := checkProfile(r.Context(), h, "", &in); err != nil {
			return nil, err
		}
		p, err := h.store.CreateProfile(r.Context(), in)
		if err != nil {
			return nil, err
		}
		h.bus.Publish("profile.updated", map[string]any{"profile_id": p.ID})
		return map[string]string{"id": p.ID}, nil
	})
	handle("PUT /api/v1/profiles/{id}", func(r *http.Request, id string) (any, error) {
		var in store.ProfileSave
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		if err := checkProfile(r.Context(), h, id, &in); err != nil {
			return nil, err
		}
		_, err := h.store.SaveProfile(r.Context(), id, in)
		return nil, err
	})
	handle("GET /api/v1/profiles/{id}/versions", func(r *http.Request, id string) (any, error) {
		return h.store.ProfileVersions(r.Context(), id)
	})
	handle("POST /api/v1/profiles/{id}/return", func(r *http.Request, id string) (any, error) {
		var in struct{ Base, Revision int64 }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		_, err := h.store.ReturnProfile(r.Context(), id, in.Base, in.Revision)
		return nil, err
	})
	// Switching on what is on already connects a bot that had failed once more.
	handle("PUT /api/v1/profiles/{id}/enabled", func(r *http.Request, id string) (any, error) {
		var on bool
		if err := json.NewDecoder(r.Body).Decode(&on); err != nil {
			return nil, err
		}
		if err := h.store.SetProfileEnabled(r.Context(), id, on); err != nil {
			return nil, err
		}
		return nil, profilesChanged(r.Context(), h)
	})
	handle("DELETE /api/v1/profiles/{id}", func(r *http.Request, id string) (any, error) {
		if err := h.store.DeleteProfile(r.Context(), id); err != nil {
			return nil, err
		}
		return nil, profilesChanged(r.Context(), h)
	})
	handle("POST /api/v1/profiles/{id}/bot", func(r *http.Request, id string) (any, error) {
		p, err := h.store.GetProfile(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if h.vault == nil {
			return nil, feishu.ErrNoKey
		}
		return startRegistration(r.Context(), h, p.Name, h.GetFeishuConfig(r.Context()).Brand, id, "")
	})
	// It keeps the key of the bot once Feishu has given one.
	handle("POST /api/v1/profiles/{id}/bot/{scan}", func(r *http.Request, id string) (any, error) {
		return pollProfileBot(r.Context(), h, id, r.PathValue("scan"))
	})
}
