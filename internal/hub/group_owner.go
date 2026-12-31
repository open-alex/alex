package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
)

// asksWait is how long a question from a group waits for the owner. After that
// nobody there expects an answer to it.
const asksWait = 7 * 24 * time.Hour

var errAskSettled = say.Errorf("这一问已经处理过了，请刷新")

// groupAskView is a question from a group that is up to the owner. It is for his
// page alone. What else reads a ProgressItem, such as the models of his own
// conversations, gets no word of it.
type groupAskView struct {
	ID       string              `json:"id"`
	State    domain.AskState     `json:"state"`
	Group    string              `json:"group,omitempty"`
	By       string              `json:"by"`                // what the bot is called
	Profile  string              `json:"profile,omitempty"` // which says what it may talk about; the main bot has none
	Question string              `json:"question"`
	Why      string              `json:"why,omitempty"`
	Draft    string              `json:"draft,omitempty"`
	Found    []domain.AskFinding `json:"found,omitempty"`
}

// asksOnPage lists what the bots leave to the owner.
func asksOnPage(ctx context.Context, h *Hub) (list []ProgressItem, err error) {
	asks, err := h.store.AsksForOwner(ctx, h.now().Add(-asksWait))
	if err != nil || len(asks) == 0 {
		return nil, err
	}
	groups, err := h.store.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	named, err := botNames(ctx, h)
	if err != nil {
		return nil, err
	}
	for _, a := range asks {
		v := groupAskView{ID: a.ID, State: a.State, By: named(""), Question: a.Question, Why: a.Why, Draft: a.Draft, Found: a.Found}
		if i := slices.IndexFunc(groups, func(g domain.Group) bool { return g.Bot == a.Bot && g.ChatID == a.ChatID }); i >= 0 {
			v.Group, v.By, v.Profile = groups[i].Name, named(groups[i].ProfileID), groups[i].ProfileID
		}
		it := ProgressItem{Phase: "group_ask", Since: a.EndedAt, GroupAsk: &v,
			Title: say.T("「%s」在群里有一问等你看", v.By), Detail: say.T("它没有把握，草稿没有发出去")}
		if a.State == domain.AskFailed {
			it.Title, it.Detail = say.T("「%s」在群里有一问没答上", v.By), say.T("群里只听到现在答不了")
			if a.Unasked {
				it.Detail = say.T("没有人 @ 它，它没有在群里说话")
			}
		}
		list = append(list, it)
	}
	return list, nil
}

// botNames tells what the bot of a profile is called, and with "" the main one.
func botNames(ctx context.Context, h *Hub) (func(profile string) string, error) {
	profiles, err := h.store.ListProfiles(ctx)
	if err != nil {
		return nil, err
	}
	main := cmp.Or(strings.TrimSpace(h.GetFeishuConfig(ctx).DisplayName), "Alex")
	return func(id string) string {
		for _, p := range profiles {
			if p.ID == id {
				return p.Name
			}
		}
		if id == "" {
			return main
		}
		return say.T("删掉的 profile")
	}, nil
}

// settle has the owner decide about a question. do is what he decided, and does
// nothing twice if he presses the button on two devices.
func (d *groupDesk) settle(ctx context.Context, h *Hub, id string, from []domain.AskState, do func(a *domain.GroupAsk) error) error {
	d.his.Lock()
	defer d.his.Unlock()
	a, err := h.store.GetAsk(ctx, id)
	if err != nil {
		return err
	}
	if !slices.Contains(from, a.State) {
		return errAskSettled
	}
	if err = do(&a); err != nil {
		return err
	}
	a.Why, a.Draft, a.Found = "", "", nil
	moved, err := h.store.MoveAsk(ctx, a, from...)
	if err == nil && !moved {
		err = errAskSettled
	}
	h.bus.Publish("group.updated", map[string]any{"chat_id": a.ChatID})
	return err
}

var forTheOwner = []domain.AskState{domain.AskUnsure, domain.AskFailed}

// answerAsk posts what the owner wants said to a question.
func answerAsk(ctx context.Context, h *Hub, id, text string) error {
	return h.groups.settle(ctx, h, id, forTheOwner, func(a *domain.GroupAsk) error {
		known, err := ownPlaces(ctx, h, "")
		if err != nil {
			return err
		}
		at := whereAsked(*a)
		words, err := decide.Draft{Room: at.Room(), Text: strings.TrimSpace(text)}.ByOwner(known)
		if err != nil {
			return err
		}
		post, err := postAsBot(ctx, h, h.botClient(ctx, a.Bot), at, words, "", fmt.Sprint(a.ID, "-owner-", domain.ComputeHash(text)), a.Voice)
		if err != nil {
			return say.Errorf("没有发到群里：%w", err)
		}
		a.State, a.Posted, a.EndedAt = domain.AskAnswered, string(post), h.now()
		if a.ThreadID != "" {
			if _, err = h.store.AppendMessage(ctx, domain.Message{ThreadID: a.ThreadID, ChatID: chatOf(ctx, h, a.ThreadID), SessionID: a.SessionID,
				SenderType: "assistant", SenderID: "alex", Direction: "outbound", Content: words.In(at.Room())}); err != nil {
				feishu.Log("群 %s 里本人的回答没存进对话: %v", a.ChatID, err)
			}
			h.bus.Publish("thread.updated", map[string]any{"thread_id": a.ThreadID})
		}
		markAsk(ctx, h, *a, feishu.ReactionDone)
		return nil
	})
}

// dropAsk is for a question that the owner wants no answer to.
func dropAsk(ctx context.Context, h *Hub, id string) error {
	return h.groups.settle(ctx, h, id, forTheOwner, func(a *domain.GroupAsk) error {
		a.State, a.EndedAt = domain.AskSettled, h.now()
		return nil
	})
}

// retryAsk has a question that could not be answered worked on once more. A
// device would answer to the number of an old try with what came of that.
func retryAsk(ctx context.Context, h *Hub, id string) error {
	err := h.groups.settle(ctx, h, id, []domain.AskState{domain.AskFailed}, func(a *domain.GroupAsk) error {
		a.State, a.SessionID, a.StartedAt, a.EndedAt = domain.AskWaiting, "", h.now(), time.Time{}
		return nil
	})
	if err == nil {
		h.groups.nextAsk(ctx, h)
	}
	return err
}

const networksKey = "own_networks"

// ownNetworks are those the owner registered. An address of a business service is
// taken for a detail of the code, one of these gives away where his devices are.
func ownNetworks(ctx context.Context, h *Hub) (nets []netip.Prefix, err error) {
	raw, err := h.store.GetSystemState(ctx, networksKey)
	if errors.Is(err, sql.ErrNoRows) {
		return []netip.Prefix{}, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &nets)
	}
	return nets, err
}

func saveNetworks(ctx context.Context, h *Hub, list []string) error {
	nets := []netip.Prefix{}
	for _, text := range list {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		p, err := netip.ParsePrefix(text)
		if ip, e := netip.ParseAddr(text); e == nil {
			p, err = netip.PrefixFrom(ip, ip.BitLen()), nil
		}
		if err != nil || p.Bits() == 0 {
			return say.Errorf("「%s」不是网段，写成 192.168.1.0/24 这样", shorten(text, 60))
		}
		if p = p.Masked(); !slices.Contains(nets, p) {
			nets = append(nets, p)
		}
	}
	raw, err := json.Marshal(nets)
	if err != nil {
		return err
	}
	return h.store.SetSystemState(ctx, networksKey, string(raw))
}

func groupRoutes(h *Hub, mux *http.ServeMux) {
	handle := func(pattern string, do func(r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if !h.ownerBrowserRequest(r) {
				http.Error(w, say.T(groupsAreHis), http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
			out, err := do(r)
			answerPage(w, out, err, say.T("这一条不在了，请刷新"))
		})
	}
	handle("GET /api/v1/groups", func(r *http.Request) (any, error) {
		v, err := viewGroups(r.Context(), h)
		var bots []string
		for _, g := range v.Groups {
			if !slices.Contains(bots, g.bot) {
				bots = append(bots, g.bot)
			}
		}
		ctx := context.WithoutCancel(r.Context())
		h.groups.aside(func() { // the page is told if one is called something else now
			for _, bot := range bots {
				nameGroups(ctx, h, bot, time.Minute)
			}
		})
		return v, err
	})
	handle("POST /api/v1/groups/voice", func(r *http.Request) (any, error) {
		var q voiceChoice
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			return nil, err
		}
		if err := chooseVoice(r.Context(), h, q); err != nil {
			return nil, err
		}
		return viewGroups(r.Context(), h)
	})
	handle("POST /api/v1/groups/switch", func(r *http.Request) (any, error) {
		var in struct {
			Profile string `json:"profile_id"`
			Chat    string `json:"chat_id"`
			Open    bool   `json:"open"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		if err := switchGroups(r.Context(), h, in.Open, func(g groupView) bool { return g.Profile == in.Profile && g.Chat == in.Chat }); err != nil {
			return nil, err
		}
		return viewGroups(r.Context(), h)
	})
	handle("POST /api/v1/groups/unasked", func(r *http.Request) (any, error) {
		var in struct {
			Profile string `json:"profile_id"`
			Chat    string `json:"chat_id"`
			On      bool   `json:"on"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		if err := switchUnasked(r.Context(), h, in.Profile, in.Chat, in.On); err != nil {
			return nil, err
		}
		return viewGroups(r.Context(), h)
	})
	handle("POST /api/v1/groups/close-all", func(r *http.Request) (any, error) {
		if err := switchGroups(r.Context(), h, false, func(g groupView) bool { return g.Open }); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return viewGroups(r.Context(), h)
	})
	ok := map[string]bool{"ok": true}
	// What he decided goes on although he closes the page.
	handle("POST /api/v1/groups/asks/{id}/answer", func(r *http.Request) (any, error) {
		var in struct{ Text string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		return ok, answerAsk(context.WithoutCancel(r.Context()), h, r.PathValue("id"), in.Text)
	})
	handle("POST /api/v1/groups/asks/{id}/dismiss", func(r *http.Request) (any, error) {
		return ok, dropAsk(context.WithoutCancel(r.Context()), h, r.PathValue("id"))
	})
	handle("POST /api/v1/groups/asks/{id}/retry", func(r *http.Request) (any, error) {
		return ok, retryAsk(context.WithoutCancel(r.Context()), h, r.PathValue("id"))
	})
	handle("PUT /api/v1/groups/networks", func(r *http.Request) (any, error) {
		var in []string
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			return nil, err
		}
		if err := saveNetworks(r.Context(), h, in); err != nil {
			return nil, err
		}
		return ownNetworks(r.Context(), h)
	})
}
