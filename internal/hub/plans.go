package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
	"github.com/open-alex/alex/internal/webui"
)

func (c *builtinCall) Plan(ctx context.Context) (any, error) {
	h, th := c.g.hub, c.th
	if h == nil || th.ID == "" || !h.localProfileAllowed(ctx, th) {
		return nil, errors.New("private owner conversation required")
	}
	if by := worksFor(ctx, h, c.sess); by.Name != theOwner && by.Name != itself {
		return nil, errors.New("owner required")
	}
	var q struct {
		ID, Title, Content, Format, Fallback string
		Guide                                bool
		Version                              int
	}
	if err := json.Unmarshal(c.args, &q); err != nil {
		return nil, err
	}
	q.Title = strings.TrimSpace(q.Title)
	if q.Guide {
		if q.ID != "" || q.Title != "" || q.Content != "" || q.Fallback != "" || q.Version != 0 || q.Format != "" {
			return nil, errors.New("pass guide=true alone")
		}
		return planAuthoringGuide(), nil
	}
	if q.Content == "" && q.Title == "" && q.Fallback == "" && q.Format == "" {
		if q.ID == "" {
			list, err := h.store.PlansIn(ctx, th.ID)
			return map[string]any{"plans": list}, err
		}
		p, err := h.store.Plan(ctx, q.ID, q.Version, th.ID, h.now())
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": p.ID, "title": p.Title, "latest": p.Latest, "version": p.Version, "content": p.Content, "format": p.Format, "untrusted_comments": p.Notes, "trust_origin": "external"}, nil
	}
	creating := q.ID == "" && planText(q.Title, 120) && q.Version == 0
	revising := q.ID != "" && q.Version > 0
	if !planText(q.Content, 200000) || (!creating && !revising) {
		return nil, errors.New("send title and content to create, id, version and content to revise")
	}
	format, body, warning, err := planBody(q.Format, q.Content, q.Fallback)
	if err != nil {
		return nil, err
	}
	turn, _ := h.store.SpokenTurn(ctx, c.sess.ID)
	p, err := h.store.SavePlan(ctx, th.ID, q.ID, q.Title, body, format, q.Version, turn.Message, h.now())
	if errors.Is(err, store.ErrPlanConflict) {
		return nil, say.Errorf("方案已更新，请先读取最新版本")
	}
	if err != nil {
		return nil, err
	}
	title := shorten(inOneLine(p.Title), longestProduct)
	result, err := h.store.ResultFor(ctx, store.NamedResult{Title: title}, th.ID, turn.Message, title, h.now())
	if err != nil {
		return nil, err
	}
	path := "/plans/" + p.ID
	err = h.store.SaveProduct(ctx, store.Product{
		ID: domain.NewID("prd"), Thread: th.ID, Mission: th.MissionID, Session: c.sess.ID,
		Message: turn.Message, At: h.now(), Result: result, Kind: "page", URL: path,
		Title: title, Note: say.T("第 %d 版 · 仅本人可管理分享", p.Latest), State: "ready",
	}, "")
	if err != nil {
		return nil, err
	}
	h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	h.bus.Publish("results.updated", map[string]any{})
	return map[string]any{"id": p.ID, "version": p.Latest, "url": planBase(h) + path, "result_id": result, "private": true, "format": format, "warning": warning}, nil
}

// Use the configured web domain even when the owner opened the local Hub.
func planBase(h *Hub) string {
	if h.cfg.PrivateWeb != nil {
		return h.cfg.PrivateWeb.origin
	}
	return strings.TrimRight(webBase(h), "/")
}

func planResponse(w http.ResponseWriter, r *http.Request, out any, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		http.NotFound(w, r)
	case errors.Is(err, store.ErrPlanLimit):
		http.Error(w, "review limit reached", http.StatusTooManyRequests)
	case err != nil:
		http.Error(w, "plan unavailable", http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusOK, out)
	}
}

func planHeaders(w http.ResponseWriter) {
	hd := w.Header()
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("X-Robots-Tag", "noindex, nofollow")
	hd.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self' 'unsafe-inline'; img-src data:; font-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
}

func planRoutes(h *Hub, mux *http.ServeMux) {
	visitor := func(w http.ResponseWriter, r *http.Request) { visitPlan(h, w, r) }
	mux.HandleFunc("GET /api/v1/plan-review", visitor)
	mux.HandleFunc("POST /api/v1/plan-review", visitor)
	mux.HandleFunc("GET /plans/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !h.ownerWorkspace(r) {
			http.Error(w, "owner required", http.StatusForbidden)
			return
		}
		planHeaders(w)
		webui.Review(w, r, "index.html")
	})
	mux.HandleFunc("GET /api/v1/plans/{id}", func(w http.ResponseWriter, r *http.Request) { ownerPlan(h, w, r) })
	mux.HandleFunc("POST /api/v1/plans/{id}", func(w http.ResponseWriter, r *http.Request) { ownerPlan(h, w, r) })
}

func ownerPlan(h *Hub, w http.ResponseWriter, r *http.Request) {
	planHeaders(w)
	if !h.ownerWorkspace(r) {
		http.Error(w, "owner required", http.StatusForbidden)
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	if r.Method == http.MethodGet {
		v, _ := strconv.Atoi(r.URL.Query().Get("version"))
		page, err := h.store.Plan(ctx, id, v, "", h.now())
		servePlanBody(w, r, page, err)
		return
	}
	var q struct {
		Action, Link, Note, Body, Quote string
		Anchor                          int
		Version, Days                   int
		Writable, Resolved              bool
	}
	if r.Header.Get("X-Alex-Web") != "1" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&q) != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	var err error
	out := map[string]any{}
	switch q.Action {
	case "share":
		if q.Version < 1 || q.Days < 1 || q.Days > 30 {
			http.Error(w, "invalid version or duration", 400)
			return
		}
		token, e := randomPrefixedToken("review_")
		if e != nil {
			planResponse(w, r, nil, e)
			return
		}
		link := store.PlanLink{ID: domain.NewID("link"), Version: q.Version, Writable: q.Writable, Expires: h.now().Add(time.Duration(q.Days) * 24 * time.Hour).Unix()}
		err = h.store.SharePlan(ctx, id, store.HashToken(token), link)
		out["url"] = planBase(h) + "/review/#" + token
		out["link"] = link
	case "revoke":
		err = h.store.RevokePlan(ctx, id, q.Link)
	case "resolve":
		err = h.store.ResolvePlanNote(ctx, id, q.Note, q.Resolved)
	case "comment":
		if !planText(q.Body, 2000) || q.Version < 1 || len(q.Quote) > 2400 || q.Anchor < 0 || q.Anchor > 1000000 {
			http.Error(w, "invalid comment", 400)
			return
		}
		err = h.store.AddPlanNote(ctx, "", id, store.PlanNote{Version: q.Version, Body: strings.TrimSpace(q.Body), Quote: q.Quote, Anchor: q.Anchor}, h.now())
	case "reply":
		if !planText(q.Body, 2000) || q.Note == "" {
			http.Error(w, "invalid reply", 400)
			return
		}
		err = h.store.AddPlanNote(ctx, "", id, store.PlanNote{Parent: q.Note, Body: strings.TrimSpace(q.Body)}, h.now())
	default:
		http.Error(w, "invalid action", 400)
		return
	}
	planResponse(w, r, out, err)
}

var reviewAsset = regexp.MustCompile(`^/review/(assets/[A-Za-z0-9_.-]+\.(js|css))$`)
var reviewToken = regexp.MustCompile(`^review_[a-f0-9]{48}$`)

func planText(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && utf8.RuneCountInString(s) <= limit
}

// Only a literal route can reach the visitor handler without a login.
// Never grant a session or use the SPA fallback to serve reader assets.
func servePlanVisitor(h *Hub, w http.ResponseWriter, r *http.Request, next http.Handler) bool {
	path := r.URL.Path
	asset := reviewAsset.FindStringSubmatch(path)
	if r.URL.RawPath != "" || (path != "/review/" && path != "/api/v1/plan-review" && asset == nil) {
		return false
	}
	planHeaders(w)
	if gate := h.cfg.PrivateWeb; gate != nil && !directWeb(r) && !gate.secure(r) {
		http.Error(w, "invalid origin", http.StatusForbidden)
		return true
	}
	if path == "/api/v1/plan-review" {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return true
		}
		if atTheDoor(h, w, r) {
			next.ServeHTTP(w, r)
		}
		return true
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return true
	}
	name := "index.html"
	if asset != nil {
		name = asset[1]
	}
	webui.Review(w, r, name)
	return true
}

// The fragment is sent only in a header, never in URLs, access logs or referrers.
func visitPlan(h *Hub, w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get("X-Alex-Review")
	if !reviewToken.MatchString(token) {
		http.NotFound(w, r)
		return
	}
	digest := store.HashToken(token)
	switch r.Method {
	case http.MethodGet:
		page, err := h.store.VisitPlan(r.Context(), digest, h.now())
		servePlanBody(w, r, page, err)
	case http.MethodPost:
		origin := "https://" + r.Host
		if directWeb(r) && r.TLS == nil {
			origin = "http://" + r.Host
		}
		if r.Header.Get("Origin") != origin {
			http.Error(w, "invalid origin", http.StatusForbidden)
			return
		}
		var q struct {
			Author, Body, Parent, Quote string
			Anchor                      int
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&q) != nil || !planText(q.Author, 32) || !planText(q.Body, 2000) || len(q.Parent) > 80 || len(q.Quote) > 2400 || q.Anchor < 0 || q.Anchor > 1000000 {
			http.Error(w, "invalid comment", 400)
			return
		}
		if q.Parent != "" {
			q.Quote = ""
			q.Anchor = 0
		}
		err := h.store.AddPlanNote(r.Context(), digest, "", store.PlanNote{Parent: q.Parent, Author: strings.TrimSpace(q.Author), Body: strings.TrimSpace(q.Body), Quote: q.Quote, Anchor: q.Anchor}, h.now())
		planResponse(w, r, map[string]bool{"ok": err == nil}, err)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}
