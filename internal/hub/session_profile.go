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

	"github.com/open-alex/alex/internal/store"
)

// Save provenance, never a second copy of conversation text. Drafts are
// derived from active, unrecalled owner messages and never used by dispatch.
const profileSourceKey = "profile-source:"
const profileAutoKey = "profile-authorized-statements-since"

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
}

var profileNames = regexp.MustCompile(`^(?:以后|今后)?(?:请|你可以|请你)?(?:叫我|称呼我为?|我叫|我的名字是|我的昵称是|我的称呼是)[ ：:]*([\p{Han}a-zA-Z·][\p{Han}a-zA-Z.· _-]{0,24})$`)
var profileUnsafe = regexp.MustCompile("(?i)(密码|口令|隐私|不要记|别记|忘记|密钥|令牌|身份证|银行卡|手机号|住址|账号|验证码|转述|示例|举例|假设|例如|token|secret|passw|api.?key|https?://|[0-9]{6}|[<>@\x60{}\\[\\]“”「」\\x22])")
var sentenceBreak = regexp.MustCompile(`[。！？；!?;\n]+`)

func extractProfile(text string) []profileFact {
	if len(text) > 2048 || strings.ContainsAny(text, "?？") || profileUnsafe.MatchString(text) || store.RedactAndBoundPreview(text, len(text)) != text {
		return nil
	}
	var out []profileFact
	for _, part := range sentenceBreak.Split(text, -1) {
		part = strings.TrimSpace(part)
		if part == "" || utf8.RuneCountInString(part) > 120 || strings.Contains(part, "不要保存") {
			continue
		}
		f := profileFact{Text: part}
		first, _, _ := strings.Cut(strings.ReplaceAll(part, "，", ","), ",")
		if names := profileNames.FindStringSubmatch(strings.TrimSpace(first)); len(names) > 1 {
			f.Field = "name"
			f.Text = strings.TrimSpace(names[1])
		} else {
			for _, prefix := range []string{"我负责", "我是做", "我的岗位是", "我的角色是", "我是一名", "我是一个", "我的职业为", "我目前负责", "我平时负责", "我的技术栈是", "我擅长", "我希望以后", "我的工作是", "我的职业是", "我主要做", "我从事", "我常用", "我主要用", "我平时用", "我习惯", "我偏好", "我喜欢", "我不喜欢", "我的偏好是", "我希望你以后", "以后请", "以后回复", "以后回答", "以后都", "请始终", "请默认", "请优先", "默认用", "默认使用", "请用中文", "先说结论", "先给结论"} {
				if strings.HasPrefix(part, prefix) {
					f.Field = "preferences"
					if strings.HasPrefix(part, "以后回复") || strings.HasPrefix(part, "以后回答") || strings.HasPrefix(part, "先说结论") || strings.HasPrefix(part, "先给结论") {
						f.Field = "style"
					}
					break
				}
			}
		}
		if f.Field != "" {
			out = append(out, f)
		}
	}
	return out
}

func (h *Hub) profileDraft(ctx context.Context, manual bool) (sessionDraft, error) {
	out := sessionDraft{Facts: []profileFact{}}
	since, e := h.store.GetSystemState(ctx, profileAutoKey)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return out, e
	}
	out.Enabled = since != ""
	if !manual && !out.Enabled {
		return out, nil
	}
	if manual {
		since = ""
	}
	ag, _, e := h.EnsureDefaults(ctx)
	if e != nil {
		return out, e
	}
	binding := feishuOwnerBinding(h.GetFeishuConfig(ctx))
	// A channel string alone never qualifies as proof of identity. Web messages
	// from before provenance was recorded are available only for manual review.
	rows, e := h.store.Reader().QueryContext(ctx, `SELECT m.thread_id,m.content,m.created_at
 FROM messages m JOIN threads t ON t.id=m.thread_id JOIN chats c ON c.id=t.chat_id
 LEFT JOIN system_state s ON s.key=?||m.id
 WHERE t.agent_id=? AND t.persona_id=? AND c.trust_domain='owner'
 AND m.direction='inbound' AND m.sender_type='user' AND m.truncated=0 AND m.recalled=0
 AND m.attachments_json='[]' AND length(m.content)<=2048 AND m.created_at>=?
 AND ((m.sender_id='web' AND c.channel='web' AND c.external_chat_id='main' AND (s.value='web' OR (? AND s.value IS NULL AND m.rowid<=(SELECT CAST(value AS INTEGER) FROM system_state WHERE key='profile-message-boundary'))))
 OR (m.sender_id='feishu' AND c.channel='feishu' AND s.value=? AND ?<>''))
 ORDER BY m.rowid DESC LIMIT 500`, profileSourceKey, ag.ID, ag.DefaultPersonaID, since, manual, binding, binding)
	if e != nil {
		return out, e
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]int{}
	for rows.Next() {
		var thread, body, stamp string
		if e := rows.Scan(&thread, &body, &stamp); e != nil {
			return out, e
		}
		out.Scanned++
		for _, f := range extractProfile(body) {
			k := f.Field + "\n" + f.Text
			if i, ok := seen[k]; ok {
				out.Facts[i].Count++
				continue
			}
			if len(out.Facts) >= 40 {
				continue
			}
			f.Thread = thread
			f.At = stamp
			f.Count = 1
			seen[k] = len(out.Facts)
			out.Facts = append(out.Facts, f)
		}
	}
	return out, rows.Err()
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
			http.Error(w, "请明确选择是否自动生成", 400)
			return
		}
		value := ""
		if *q.Enabled {
			old, e := h.store.GetSystemState(ctx, profileAutoKey)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				http.Error(w, "无法读取画像选项", 500)
				return
			}
			value = old
			if value == "" {
				value = time.Now().UTC().Format(time.RFC3339Nano)
			}
		}
		if h.store.SetSystemState(ctx, profileAutoKey, value) != nil {
			http.Error(w, "无法保存画像选项", 500)
			return
		}
		if _, err := h.syncProfileLocked(ctx); err != nil {
			http.Error(w, "更新个人档案失败", 500)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	result, e := h.profileDraft(ctx, r.Method == http.MethodPost)
	if e != nil {
		http.Error(w, "无法读取本人会话", 500)
		return
	}
	writeJSON(w, 200, result)
}
