package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/store"
	"gopkg.in/yaml.v3"
)

const libraryKey = "managed-skills-v1"

type skillItem struct {
	protocol.Skill
	Revision int  `json:"revision"`
	Enabled  bool `json:"enabled"`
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
func (v skillLibrary) active() []protocol.Skill {
	var list []protocol.Skill
	for _, s := range v.Items {
		if s.Enabled {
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
		return s, errors.New("需要包含 name 和 description 的 SKILL.md，暂不接受附加执行配置")
	}
	s = protocol.Skill{Name: info.Name, Description: strings.TrimSpace(info.Description), Content: strings.TrimSpace(body)}
	if !s.Valid() || store.RedactAndBoundPreview(text, len(text)) != text {
		return protocol.Skill{}, errors.New("请核对技能名、描述及正文，移除凭据。正文上限为 32 KiB")
	}
	return s, nil
}
func (h *Hub) skillSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v, err := h.skillLibrary(ctx)
	if err != nil {
		http.Error(w, "技能库不可用", 500)
		return
	}
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		var in struct {
			Action, Markdown, Name string
			Revision               int
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil {
			http.Error(w, "技能参数无效", 400)
			return
		}
		if in.Revision != v.Revision {
			http.Error(w, "技能库已更新，请刷新后重新确认", http.StatusConflict)
			return
		}
		if in.Action == "import" {
			s, e := parseSkill(in.Markdown)
			if e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			for _, x := range v.Items {
				if x.Name == s.Name {
					http.Error(w, "技能已存在，请改名或明确替换", http.StatusConflict)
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
				case "replace":
					next, e := parseSkill(in.Markdown)
					if e != nil || next.Name != s.Name {
						http.Error(w, "替换时请保留原名称并核对内容", 400)
						return
					}
					v.Items[i] = skillItem{Skill: next, Revision: s.Revision + 1}
				default:
					http.Error(w, "未知操作", 400)
					return
				}
				break
			}
			if !found {
				http.Error(w, "找不到技能", http.StatusNotFound)
				return
			}
		}
		total := 0
		for _, s := range v.active() {
			total += len(s.Markdown())
		}
		if total > 128<<10 || len(v.Items) > 100 {
			http.Error(w, "技能库最多 100 项，启用的技能合计不得超过 128 KiB", 400)
			return
		}
		v.Revision++
		b, e := json.Marshal(v)
		if e != nil || h.store.SetSystemState(ctx, libraryKey, string(b)) != nil {
			http.Error(w, "未能保存技能库", 500)
			return
		}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	nodes, err := h.store.ListNodes(ctx)
	if err != nil {
		http.Error(w, "读取节点失败", 500)
		return
	}
	type support struct {
		Name    string `json:"name"`
		Managed bool   `json:"managed"`
		Online  bool   `json:"online"`
	}
	states := []support{}
	for _, n := range nodes {
		states = append(states, support{n.Name, h.nodes.managedCodex(n.ID), h.nodes.IsOnline(n.ID)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"library": v, "nodes": states, "digest": protocol.SkillDigest(v.active())})
}

func (h *Hub) selectSkills(ctx context.Context, n domain.NodeID, harness domain.HarnessKind, owner bool) ([]protocol.Skill, string, error) {
	if harness != domain.HarnessCodex {
		return nil, "", nil
	}
	var skills []protocol.Skill
	if owner {
		library, e := h.skillLibrary(ctx)
		if e != nil {
			return nil, "", e
		}
		skills = library.active()
	}
	if !h.nodes.managedCodex(n) {
		if len(skills) > 0 {
			return nil, "", fmt.Errorf("此节点尚未支持受管 Codex 技能，请升级并配置独立工作区")
		}
		return nil, "", nil
	}
	return skills, protocol.SkillDigest(skills), nil
}
