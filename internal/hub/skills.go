package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/store"
	"gopkg.in/yaml.v3"
)

const libraryKey = "managed-skills-v1"

type skillItem struct {
	protocol.Skill
	Revision int              `json:"revision"`
	History  []protocol.Skill `json:"history,omitempty"`
	Scope    string           `json:"scope,omitempty"`
	Enabled  bool             `json:"enabled"`
}
type skillLibrary struct {
	Revision int         `json:"revision"`
	Items    []skillItem `json:"items"`
}

func (h *Hub) skillLibrary(ctx context.Context) (skillLibrary, error) {
	v := skillLibrary{Items: []skillItem{}}
	raw, err := h.store.GetSystemState(ctx, libraryKey)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	err = json.Unmarshal([]byte(raw), &v)
	return v, err
}
func (v skillLibrary) active() []protocol.Skill { return v.forScope("") }
func (v skillLibrary) forScope(scope string) []protocol.Skill {
	var list []protocol.Skill
	for _, s := range v.Items {
		if s.Enabled && (scope == "" || s.Scope == "" || s.Scope == scope) {
			list = append(list, s.Skill)
		}
	}
	return list
}
func parseSkill(raw string) (protocol.Skill, error) {
	var s protocol.Skill
	text := strings.ReplaceAll(strings.TrimSpace(raw), "\r\n", "\n")
	metadata, body, ok := strings.Cut(strings.TrimPrefix(text, "---\n"), "\n---\n")
	var info struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(metadata))
	decoder.KnownFields(true)
	if !ok || !strings.HasPrefix(text, "---\n") || decoder.Decode(&info) != nil {
		return s, say.Errorf("需要包含 name 和 description 的 SKILL.md，暂不接受附加执行配置")
	}
	s = protocol.Skill{Name: info.Name, Description: strings.TrimSpace(info.Description), Content: strings.TrimSpace(body)}
	if !s.Valid() || store.RedactAndBoundPreview(text, len(text)) != text {
		return protocol.Skill{}, say.Errorf("请核对技能名、描述及正文，移除凭据。正文上限为 32 KiB")
	}
	return s, nil
}
func (h *Hub) skillSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v, err := h.skillLibrary(ctx)
	if err != nil {
		http.Error(w, say.T("技能库不可用"), 500)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var in struct {
			Action, Markdown, Name string
			Files                  map[string]string
			Scope                  string
			Version                int
			Revision               int
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil {
			http.Error(w, say.T("技能参数无效"), 400)
			return
		}
		if in.Revision != v.Revision {
			http.Error(w, say.T("技能库已更新，请刷新后重新确认"), http.StatusConflict)
			return
		}
		if in.Scope != "" && in.Scope != "web" && in.Scope != "feishu" {
			http.Error(w, say.T("无效授权范围"), 400)
			return
		}
		if in.Files == nil {
			in.Files = map[string]string{}
		}
		in.Files["SKILL.md"] = in.Markdown
		if in.Action == "import" {
			s, e := inspectSkill(in.Files)
			if e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			for _, x := range v.Items {
				if x.Name == s.Name {
					http.Error(w, say.T("技能已存在，请改名或明确替换"), http.StatusConflict)
					return
				}
			}
			v.Items = append(v.Items, skillItem{Skill: s, Revision: 1})
			sort.Slice(v.Items, func(i, j int) bool { return v.Items[i].Name < v.Items[j].Name })
		} else {
			found := false
			for i, s := range v.Items {
				if s.Name != in.Name {
					continue
				}
				found = true
				switch in.Action {
				case "enable", "disable":
					v.Items[i].Enabled = in.Action == "enable"
					v.Items[i].Scope = in.Scope
				case "rollback":
					if in.Version < 1 || in.Version > len(s.History) {
						http.Error(w, say.T("找不到历史版本"), 400)
						return
					}
					v.Items[i] = skillItem{Skill: s.History[in.Version-1], Revision: s.Revision + 1, History: append(s.History, s.Skill)}
				case "replace":
					next, e := inspectSkill(in.Files)
					if e != nil || next.Name != s.Name {
						http.Error(w, say.T("替换时请保留原名称并核对内容"), 400)
						return
					}
					v.Items[i] = skillItem{Skill: next, Revision: s.Revision + 1, History: append(s.History, s.Skill)}
				default:
					http.Error(w, say.T("未知操作"), 400)
					return
				}
				break
			}
			if !found {
				http.Error(w, say.T("找不到技能"), http.StatusNotFound)
				return
			}
		}
		total := 0
		for _, s := range v.active() {
			extra, _ := protocol.CheckSkillFiles(s.Files)
			total += len(s.Markdown()) + extra
		}
		if total > protocol.MaxBundleBytes || len(v.Items) > 100 {
			http.Error(w, say.T("技能库最多 100 项，启用的技能合计不得超过 1 MiB"), 400)
			return
		}
		v.Revision++
		b, e := json.Marshal(v)
		if len(b) > 16<<20 {
			http.Error(w, say.T("历史版本总量超过 16 MiB，请导出后整理"), http.StatusRequestEntityTooLarge)
			return
		}
		if e != nil || h.store.SetSystemState(ctx, libraryKey, string(b)) != nil {
			http.Error(w, say.T("未能保存技能库"), 500)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		http.Error(w, say.T("读取设备失败"), 500)
		return
	}
	type support struct {
		Receipt json.RawMessage `json:"receipt,omitempty"`
		ID      domain.NodeID   `json:"id"`
		Name    string          `json:"name"`
		Managed bool            `json:"managed"`
		Online  bool            `json:"online"`
	}
	states := []support{}
	for _, n := range nodes {
		raw, _ := h.store.GetSystemState(ctx, "node-environment:"+string(n.ID))
		states = append(states, support{json.RawMessage(raw), n.ID, n.Name, h.nodes.managedVersion(n.ID) >= 2, h.nodes.IsOnline(n.ID)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"library": v, "nodes": states, "digest": protocol.SkillDigest(v.active())})
}

// chosenSkills is what one turn gets of the skills the owner has enabled. A
// device under a workspace grant lays them out in a home of their own, any
// other one is told their text along with the owner's instructions.
type chosenSkills struct {
	list   []protocol.Skill
	digest string // set even without skills if the device has to set a home up
	text   string
	aside  string // what the owner is told about the ones that stay behind
}

// Beyond this the device itself refuses to put skills into a prompt.
const maxSkillText = 128 << 10

func (h *Hub) selectSkills(ctx context.Context, n domain.NodeID, harness domain.HarnessKind, by string, owner bool, scope string) (c chosenSkills, err error) {
	var skills []protocol.Skill
	if owner {
		library, e := h.skillLibrary(ctx)
		if e != nil {
			return c, e
		}
		skills = library.forScope(scope)
	}
	granted := h.nodes.managedCodex(n) && slices.Contains([]domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC, domain.HarnessPi}, harness) &&
		(by == "" || !unrestricted(ctx, h, n, harness))
	if granted && h.nodes.managedVersion(n) < 2 {
		return c, say.Errorf("这台设备还不能隔离运行助手，请更新设备上的 Alex 后再发一次")
	}
	var needFiles, tooLong []string
	size := 0
	for _, s := range skills {
		files := granted && harness == domain.HarnessCodex
		if len(s.Files) > 0 && !files {
			needFiles = append(needFiles, s.Name)
			continue
		}
		if size+len(s.Markdown()) > maxSkillText && !files {
			tooLong = append(tooLong, s.Name)
			continue
		}
		size += len(s.Markdown())
		switch {
		case granted:
			c.list = append(c.list, s)
		default:
			c.text += "\n\n[已授权的操作规程]\n" + s.Markdown()
		}
	}
	if len(needFiles) > 0 {
		c.aside = say.T("这一轮没有带上技能 %s：它带着资源文件，只有限定了工作区的设备上的 Codex 能用。其他照常。", strings.Join(needFiles, "、"))
	}
	if len(tooLong) > 0 {
		c.aside = strings.TrimSpace(c.aside + "\n" + say.T("这一轮没有带上技能 %s：启用的技能加起来太长了。其他照常。", strings.Join(tooLong, "、")))
	}
	if granted {
		c.digest = protocol.SkillDigest(c.list)
	}
	return c, nil
}

// unrestricted tells whether the owner has said on a device that its grant does not
// hold this executor while it works for him. It goes by his own settings there, as on
// a device without a grant, and not in a home that is set up for it.
func unrestricted(ctx context.Context, h *Hub, id domain.NodeID, harness domain.HarnessKind) bool {
	n, err := h.store.GetNode(ctx, id)
	return err == nil && slices.ContainsFunc(n.Harnesses, func(on domain.NodeHarness) bool { return on.Harness == harness && isUnrestricted(on) })
}

func isUnrestricted(on domain.NodeHarness) bool { return on.Capabilities["unrestricted"] == true }

// anyUnrestricted tells whether there is a device at all where that is so. What
// cannot be read counts as such.
func anyUnrestricted(ctx context.Context, h *Hub) bool {
	all, err := h.store.ListNodes(ctx)
	return err != nil || slices.ContainsFunc(all, func(n domain.Node) bool { return slices.ContainsFunc(n.Harnesses, isUnrestricted) })
}

// managed tells whether a session ran in a home that a device had set up for it.
func managed(ctx context.Context, h *Hub, id domain.SessionID) bool {
	receipt, err := h.store.GetSystemState(ctx, "environment:"+string(id))
	return err == nil && receipt != ""
}

// tellAside puts what a session does without into its conversation, once. It
// returns the words if they are new.
func tellAside(ctx context.Context, h *Hub, th domain.Thread, sid domain.SessionID, aside string) (string, error) {
	key := "skills-aside:" + string(sid)
	told, err := h.store.GetSystemState(ctx, key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if told == aside {
		return "", nil
	}
	if aside != "" {
		if _, err := h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SessionID: sid,
			SenderType: "system", SenderID: "hub", Direction: "internal", Content: aside}); err != nil {
			return "", err
		}
	}
	return aside, h.store.SetSystemState(ctx, key, aside)
}
