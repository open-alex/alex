package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
)

// What the owner says about himself goes into his profile only after he has
// switched that on, and only in his own words. Which words those are is up to the
// model. The record of the request is the source, so recalling the sentence or
// switching this off takes them out again.
const profileAutoKey = "profile-authorized-statements-since"
const updateProfile = "update_profile"

type profileFact struct {
	Field  string `json:"field"`
	Text   string `json:"text"`
	Thread string `json:"thread"`
	Count  int    `json:"count"`
	At     string `json:"at"`
}
type sessionDraft struct {
	Enabled bool          `json:"enabled"`
	Scanned int           `json:"scanned"`
	Facts   []profileFact `json:"facts"`
	// Every line that ever came from here. A generated line that did not was
	// found by an earlier version, and nothing vouches for it any more.
	known map[string]bool
}

// profileUnsafe keeps secrets, contact details and markup out of a text that is
// sent along with every conversation.
var profileUnsafe = regexp.MustCompile("(?i)(密码|口令|密钥|令牌|身份证|银行卡|手机号|住址|验证码|token|secret|passw|api.?key|https?://|[0-9]{6}|[<>@\x60{}\\[\\]\\r\\n])")

func profileFacts(w store.ProfileWords, thread domain.ThreadID) []profileFact {
	var out []profileFact
	if w.Name != "" {
		out = append(out, profileFact{Field: "name", Text: w.Name})
	}
	for _, text := range w.Preferences {
		out = append(out, profileFact{Field: "preferences", Text: text})
	}
	for i := range out {
		out[i].Thread, out[i].At, out[i].Count = string(thread), w.At, 1
	}
	return out
}

func (h *Hub) profileDraft(ctx context.Context, manual bool) (sessionDraft, error) {
	out := sessionDraft{Facts: []profileFact{}, known: map[string]bool{}}
	since, e := h.store.GetSystemState(ctx, profileAutoKey)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return out, e
	}
	out.Enabled = since != ""
	said, e := h.store.SaidAboutOwner(ctx, updateProfile)
	if e != nil {
		return out, e
	}
	seen := map[string]int{}
	for _, s := range said {
		facts := profileFacts(s.Words, s.Thread)
		for _, f := range facts {
			out.known[lineID(f.Text)] = true
		}
		if s.Recalled || !manual && (!out.Enabled || s.Words.At < since) {
			continue
		}
		// A group, or an account that is no longer the owner's.
		if th, err := h.store.GetThread(ctx, s.Thread); err != nil || !h.localProfileAllowed(ctx, th) {
			continue
		}
		out.Scanned++
		for _, f := range facts {
			k := f.Field + "\n" + f.Text
			if i, ok := seen[k]; ok {
				out.Facts[i].Count++
			} else if len(out.Facts) < 40 {
				seen[k] = len(out.Facts)
				out.Facts = append(out.Facts, f)
			}
		}
	}
	return out, nil
}

// updateProfile puts what the owner just said about himself into his profile. It
// takes his own words only, so nothing the model read elsewhere gets in, and it
// never touches a line he wrote or removed himself.
func (c *ownerCall) updateProfile(ctx context.Context) (store.OwnerRequest, error) {
	var none store.OwnerRequest
	h, words := c.h, store.ProfileWords{Name: strings.TrimSpace(c.q.Name), At: c.h.now().UTC().Format(time.RFC3339Nano)}
	for _, text := range c.q.Preferences {
		if text = strings.TrimSpace(text); text != "" {
			words.Preferences = append(words.Preferences, text)
		}
	}
	facts := profileFacts(words, c.th.ID)
	if len(facts) == 0 || len(facts) > 8 {
		return none, say.Errorf("请用 name 或 preferences 写明要记什么，一次最多 8 条")
	}
	for _, f := range facts {
		if n := utf8.RuneCountInString(f.Text); n > 120 || f.Field == "name" && n > 24 {
			return none, say.Errorf("称呼最多 24 个字，每条偏好最多 120 个字")
		}
		if profileUnsafe.MatchString(f.Text) || store.RedactAndBoundPreview(f.Text, len(f.Text)) != f.Text {
			return none, say.Errorf("里面像是有密码、联系方式、链接或特殊符号，没有写进档案")
		}
		if said, err := h.store.OwnerSaid(ctx, c.th.ID, f.Text); err != nil {
			return none, err
		} else if !said {
			return none, say.Errorf("本人在这条对话里没有说过「%s」。要照抄原话里的片段，不要改写", plainLabel(f.Text, 60))
		}
	}
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	p, err := h.syncProfileLocked(ctx)
	if err != nil {
		return none, err
	}
	draft, err := h.profileDraft(ctx, false)
	if err != nil {
		return none, err
	}
	if !draft.Enabled {
		return none, say.Errorf("本人没有打开「同时整理 Alex 本人对话」，所以没有写进档案。请如实告诉本人：可以在「设置 → 个人档案」自己填，或者在那里打开这个开关再说一次")
	}
	job, err := h.nativeState(ctx)
	if err != nil {
		return none, err
	}
	draft.Facts = append(facts, draft.Facts...)
	changed := p.mergeFindings(job, draft, h.now())
	var kept, refused []string
	for _, f := range facts {
		switch {
		case f.Field == "name" && p.Name == f.Text:
			kept = append(kept, say.T("称呼「%s」", f.Text))
		case f.Field == "name":
			refused = append(refused, say.T("称呼"))
		case findLine(strings.Split(p.Preferences, "\n"), lineID(f.Text)) >= 0:
			kept = append(kept, say.T("「%s」", f.Text))
		default:
			refused = append(refused, say.T("「%s」", f.Text))
		}
	}
	page := say.T("[个人档案](/settings)")
	left := ""
	if len(refused) > 0 {
		left = say.T("%s没有写进档案，那一项是你手填或删过的，或者已经写满，请到%s里改。", strings.Join(refused, say.T("、")), page)
	}
	if len(kept) == 0 {
		return none, errors.New(left)
	}
	if changed {
		if err := h.writeSettings(p); err != nil {
			return none, err
		}
	}
	receipt := say.T("已照你的原话记进个人档案：%s。修改或删除在%s。%s", strings.Join(kept, say.T("、")), page, left)
	if c.turn.Entry != entryFeishu && !p.Web {
		receipt += say.T("网页现在没有共用档案，要在对话里生效，请在[使用范围](/settings?section=scope)打开「在本人网页共用档案」。")
	}
	return store.OwnerRequest{Profile: &words, Receipt: receipt}, nil
}

func (h *Hub) sessionProfileHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet, http.MethodPost:
	case http.MethodPut:
		var q struct {
			Enabled *bool `json:"enabled"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&q) != nil || q.Enabled == nil {
			http.Error(w, say.T("请明确选择是否自动生成"), 400)
			return
		}
		value := ""
		if *q.Enabled {
			old, e := h.store.GetSystemState(ctx, profileAutoKey)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				http.Error(w, say.T("无法读取画像选项"), 500)
				return
			}
			value = old
			if value == "" {
				value = h.now().UTC().Format(time.RFC3339Nano)
			}
		}
		if h.store.SetSystemState(ctx, profileAutoKey, value) != nil {
			http.Error(w, say.T("无法保存画像选项"), 500)
			return
		}
		if _, err := h.syncProfileLocked(ctx); err != nil {
			http.Error(w, say.T("更新个人档案失败"), 500)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	result, e := h.profileDraft(ctx, r.Method == http.MethodPost)
	if e != nil {
		http.Error(w, say.T("无法读取本人会话"), 500)
		return
	}
	writeJSON(w, 200, result)
}
