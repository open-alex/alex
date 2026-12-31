package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// Immutable revisions live in the Hub DB, outside the searchable knowledge tree.
// Serializing publication with settingsMu also protects the stale-editor check.
const instructionPrefix = "owner-instructions:"
const assistantPrefix = "assistant-description:"
const instructionMaxBytes = 16 << 10

type instructionVersion struct {
	Revision    int    `json:"revision"`
	Markdown    string `json:"markdown"`
	On          bool   `json:"on"`
	PublishedAt string `json:"published_at"`
}

// storedInstruction is a version as it is kept. The page and Feishu had a switch each
// once, and either of them counts.
type storedInstruction struct {
	instructionVersion
	Web        bool   `json:"web"`
	Feishu     bool   `json:"feishu"`
	OwnerScope string `json:"owner_scope,omitempty"`
}

func readInstruction(raw string) (v storedInstruction, err error) {
	err = json.Unmarshal([]byte(raw), &v)
	v.On = v.Web || v.Feishu
	return v, err
}

func (h *Hub) latestInstructions(ctx context.Context) (storedInstruction, error) {
	return h.latestDocument(ctx, instructionPrefix)
}

// Only these two application-owned prefixes are passed by callers.
func (h *Hub) latestDocument(ctx context.Context, prefix string) (storedInstruction, error) {
	var raw string
	err := h.store.Reader().QueryRowContext(ctx, "SELECT value FROM system_state WHERE key GLOB ? ORDER BY key DESC LIMIT 1", prefix+"*").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return storedInstruction{}, nil
	}
	if err != nil {
		return storedInstruction{}, err
	}
	return readInstruction(raw)
}

// The assistant description is shared. Never infer its presence from a
// heading in somebody's private instructions or a skill.
func (h *Hub) assistantDescription(ctx context.Context) (string, error) {
	v, err := h.latestDocument(ctx, assistantPrefix)
	if err != nil || !v.On {
		return "", err
	}
	return strings.TrimSpace(v.Markdown), nil
}

// beginning is what a session is told at its start.
type beginning struct {
	skills chosenSkills
	style  string
	texts  []string // the second is how it began in Feishu before he had his extensions there too
}

// beginningOf works out how a session begins now, for him as his says.
func beginningOf(ctx context.Context, h *Hub, ag domain.Agent, per domain.Persona, node domain.NodeID, harness domain.HarnessKind, mode domain.PermissionMode, by string, his bool, dirs ...string) (b beginning, err error) {
	his = his && ag.Name == h.cfg.DefaultAgent
	mainAssistant := per.ID == ag.DefaultPersonaID || store.ProfileVoice(per)
	if b.skills, err = h.selectSkills(ctx, node, harness, mode, by, his && mainAssistant, dirs...); err != nil {
		return b, err
	}
	rules, links, err := hisSetup(ctx, h, his, his && mainAssistant)
	if err != nil {
		return b, err
	}
	digest := ""
	if b.skills.digest != "" {
		digest = "\n\n[Alex 托管技能版本] " + b.skills.digest
	}
	setup := ag.SystemPrompt
	b.style = personaStyle(per)
	if ag.Name == h.cfg.DefaultAgent {
		identity, e := h.assistantDescription(ctx)
		if e != nil {
			return b, e
		}
		if identity != "" {
			if setup == defaultAgentPrompt {
				setup = ""
			}
			if builtIn(per) {
				b.style = assistantRules
			}
			setup += "\n\n[Alex 的身份]\n" + identity
		}
	}
	setup += rules + b.skills.text
	b.texts = []string{setup + links + digest, setup + digest}
	return b, nil
}

// was is which of these texts a session began with, and -1 if it was none of them.
func (b beginning) was(sess domain.Session, per domain.Persona) int {
	return slices.IndexFunc(b.texts, func(text string) bool { return sameInstructions(sess.PrefixHash, sess.ToolsHash, text, per) })
}

// asItBegan finds how a session began among what it would get today, and -1 if that is
// something else now. What he said has all that is his. A step of Alex's own may do without,
// and a turn of an account that is not his any more has to.
func asItBegan(ctx context.Context, h *Hub, ag domain.Agent, per domain.Persona, sess domain.Session, by string) (b beginning, as int) {
	said := worksFor(ctx, h, sess).Name == theOwner
	for _, his := range []bool{false, true} {
		if his && lostOwner(ctx, h, sess.ID) || !his && said {
			continue
		}
		b, err := beginningOf(ctx, h, ag, per, sess.NodeID, sess.Harness, sess.PermissionMode, by, his, turnDirs(false, sess.CWD, sess.ScopeRoots)...)
		if as = b.was(sess, per); err == nil && as >= 0 {
			return b, as
		}
	}
	return b, -1
}

// hisSetup is what every session of the owner's is told at its start, apart from his
// skills: his instructions, and which state of what he connected holds. It is built from
// what the connector proved and nothing a sentence says.
func hisSetup(ctx context.Context, h *Hub, instructed, extended bool) (rules, links string, err error) {
	if instructed {
		v, err := h.latestInstructions(ctx)
		if err != nil {
			return "", "", say.Errorf("没读到你的全局指令，请到网页设置里看一眼（%w）", err)
		}
		if v.On && v.Markdown != "" {
			rules = "\n\n[本人全局指令]\n" + v.Markdown
		}
	}
	if !extended {
		return rules, "", nil
	}
	services, err := h.connections(ctx)
	if err != nil {
		return "", "", err
	}
	expr, err := h.expressions(ctx)
	if err != nil {
		return "", "", err
	}
	if services.Revision != 0 || expr.Revision != 0 {
		links = fmt.Sprintf("\n[Alex 本人扩展修订] %d/%d", services.Revision, expr.Revision)
	}
	return rules, links, nil
}

func (h *Hub) instructionSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	prefix := instructionPrefix
	switch r.URL.Query().Get("scope") {
	case "assistant":
		prefix = assistantPrefix
		if r.Method == http.MethodPut && !byHisHand(h, r) {
			http.Error(w, say.T(ownerOnly), http.StatusForbidden)
			return
		}
	case "":
	default:
		http.Error(w, say.T("指令格式无效"), http.StatusBadRequest)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		var input instructionVersion
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, say.T("指令格式无效"), http.StatusBadRequest)
			return
		}
		input.Markdown = strings.TrimSpace(input.Markdown)
		if len(input.Markdown) > instructionMaxBytes || strings.ContainsRune(input.Markdown, 0) || store.RedactAndBoundPreview(input.Markdown, instructionMaxBytes) != input.Markdown {
			http.Error(w, say.T("请移除凭据或无效字符，并将指令限制在 16 KiB 以内"), http.StatusBadRequest)
			return
		}
		if input.Markdown == "" && input.On {
			http.Error(w, say.T("请填写指令，或者关掉「对我生效」"), http.StatusBadRequest)
			return
		}
		current, err := h.latestDocument(ctx, prefix)
		if err != nil {
			http.Error(w, say.T("无法确认当前版本"), http.StatusInternalServerError)
			return
		}
		if input.Revision != current.Revision {
			http.Error(w, say.T("其他窗口已发布新版，请刷新后重新比较"), http.StatusConflict)
			return
		}
		next := storedInstruction{instructionVersion: input, Web: input.On, Feishu: input.On}
		if input.On && prefix == instructionPrefix {
			next.OwnerScope = feishuOwnerBinding(h.GetFeishuConfig(ctx))
		}
		next.PublishedAt = h.now().UTC().Format(time.RFC3339)
		next.Revision++
		data, err := json.Marshal(next)
		if err == nil {
			_, err = h.store.Writer().ExecContext(ctx, "INSERT INTO system_state(key,value) VALUES(?,?)", fmt.Sprintf("%s%020d", prefix, next.Revision), string(data))
		}
		if err != nil {
			http.Error(w, say.T("指令未发布，请重新加载"), http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rows, err := h.store.Reader().QueryContext(ctx, "SELECT value FROM system_state WHERE key GLOB ? ORDER BY key DESC", prefix+"*")
	if err != nil {
		http.Error(w, say.T("无法读取指令"), http.StatusInternalServerError)
		return
	}
	defer func() { _ = rows.Close() }()
	history := []instructionVersion{}
	for rows.Next() {
		var raw string
		err := rows.Scan(&raw)
		v, e := readInstruction(raw)
		if err != nil || e != nil {
			http.Error(w, say.T("指令版本损坏"), http.StatusInternalServerError)
			return
		}
		history = append(history, v.instructionVersion)
	}
	if rows.Err() != nil {
		http.Error(w, say.T("无法读取版本记录"), http.StatusInternalServerError)
		return
	}
	writeJSON(w, 200, map[string]any{"versions": history})
}
