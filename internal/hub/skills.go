package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"net/http"
	"path"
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
	Plugin    string        `json:"plugin,omitempty"`
	LocalNode domain.NodeID `json:"local_node,omitempty"`
	CanRead   bool          `json:"can_read_as_text,omitempty"` // response only
	// Older authorizations covered native files only. Only a fresh approval
	// may pass their contents to a text-only model as part of its input.
	ReadAsText bool `json:"read_as_text,omitempty"`
	protocol.Skill
	Revision int              `json:"revision"`
	History  []protocol.Skill `json:"history,omitempty"`
	Enabled  bool             `json:"enabled"`
}

func (s skillItem) referencesRoot() bool {
	if s.Plugin == "" {
		return false
	}
	root := "/node/plugins/" + s.Plugin
	if strings.Contains(s.Description, root) || strings.Contains(s.Content, root) {
		return true
	}
	for _, text := range s.Files {
		if strings.Contains(text, root) {
			return true
		}
	}
	return false
}
func (s skillItem) enabledOn(node domain.NodeID) bool {
	return s.Enabled && (s.LocalNode == "" || s.LocalNode == node)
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
	// Old installations expanded the path without recording its device.
	var installed map[string]domain.NodeID
	for i, item := range v.Items {
		if item.LocalNode != "" || !item.referencesRoot() {
			continue
		}
		if installed == nil {
			installed = map[string]domain.NodeID{}
			var markets marketState
			data, e := h.store.GetSystemState(ctx, marketKey)
			if e == nil && json.Unmarshal([]byte(data), &markets) == nil {
				for _, p := range markets.Installed {
					installed[p.Package.Key] = p.Node
				}
			}
		}
		if id := installed[item.Plugin]; id != "" {
			v.Items[i].LocalNode = id
		} else {
			v.Items[i].Enabled = false
		}
	}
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
		// The executor receives only the reconstructed name, description and body.
		License      string    `yaml:"license"`
		AllowedTools yaml.Node `yaml:"allowed-tools"`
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
			ReadAsText             bool `json:"read_as_text"`
			Files                  map[string]string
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
				if s.Plugin != "" && in.Action != "enable" && in.Action != "disable" {
					http.Error(w, say.T("请在插件市场更新或卸载此技能"), http.StatusConflict)
					return
				}
				switch in.Action {
				case "enable", "disable":
					v.Items[i].Enabled = in.Action == "enable"
					text, portable := s.Instructions()
					v.Items[i].ReadAsText = v.Items[i].Enabled && in.ReadAsText && len(s.Files) > 0 && portable && len(text) <= protocol.MaxSkillText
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
		Files   bool            `json:"files,omitempty"`
		Text    bool            `json:"text,omitempty"`
		Receipt json.RawMessage `json:"receipt,omitempty"`
		ID      domain.NodeID   `json:"id"`
		Name    string          `json:"name"`
		Managed bool            `json:"managed"`
		Online  bool            `json:"online"`
	}
	states := []support{}
	for _, n := range nodes {
		raw, _ := h.store.GetSystemState(ctx, "node-environment:"+string(n.ID))
		version := h.nodes.managedVersion(n.ID)
		info := support{Receipt: json.RawMessage(raw), ID: n.ID, Name: n.Name, Managed: version >= 2, Online: h.nodes.IsOnline(n.ID)}
		info.Files = info.Managed && IsHarnessReady(n, domain.HarnessCodex)
		info.Text = version >= protocol.ManagedTextResources && (IsHarnessReady(n, domain.HarnessPi) || IsHarnessReady(n, domain.HarnessCC) && !unrestricted(ctx, h, n.ID, domain.HarnessCC, domain.PermPlan))
		states = append(states, info)
	}
	for i, s := range v.Items {
		if len(s.Files) > 0 {
			text, ok := s.Instructions()
			v.Items[i].CanRead = ok && len(text) <= protocol.MaxSkillText
		}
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

func (h *Hub) selectSkills(ctx context.Context, n domain.NodeID, harness domain.HarnessKind, mode domain.PermissionMode, by string, owner bool, dirs ...string) (c chosenSkills, err error) {
	var skills []skillItem
	if owner {
		library, e := h.skillLibrary(ctx)
		if e != nil {
			return c, e
		}
		skills = library.Items
	}
	granted := h.nodes.managedCodex(n) && slices.Contains([]domain.HarnessKind{domain.HarnessCodex, domain.HarnessCC, domain.HarnessPi}, harness) &&
		!openedHere(ctx, h, n, harness, mode, by, dirs) && (by == "" || !unrestricted(ctx, h, n, harness, mode))
	if granted && h.nodes.managedVersion(n) < 2 {
		return c, say.Errorf("这台设备还不能隔离运行助手，请更新设备上的 Alex 后再发一次")
	}
	files := granted && harness == domain.HarnessCodex
	textResources := granted && h.nodes.managedVersion(n) >= protocol.ManagedTextResources
	var needFiles, tooLong []string
	size := 0
	for _, item := range skills {
		if !item.enabledOn(n) {
			continue
		}
		s := item.Skill
		if !files {
			text, ok := s.Instructions()
			if !ok || len(s.Files) > 0 && (!textResources || !item.ReadAsText) {
				needFiles = append(needFiles, s.Name)
				continue
			}
			if size+len(text) > protocol.MaxSkillText {
				tooLong = append(tooLong, s.Name)
				continue
			}
			size += len(text)
			if !granted {
				c.text += text
				continue
			}
		}
		c.list = append(c.list, s)
	}
	if len(needFiles) > 0 {
		c.aside = say.T("这一轮没有带上技能 %s：它带着资源文件，当前设备或授权不支持这种资源。其他照常。", strings.Join(needFiles, "、"))
	}
	if len(tooLong) > 0 {
		c.aside = strings.TrimSpace(c.aside + "\n" + say.T("这一轮没有带上技能 %s：启用的技能加起来太长了。其他照常。", strings.Join(tooLong, "、")))
	}
	if granted {
		c.digest = protocol.SkillDigest(c.list)
	}
	return c, nil
}

// openedHere tells whether a turn stays in directories the owner has opened on a
// limited device. There it goes as on a device without a grant, whoever passed
// the words on, so nothing sets up a home for it: the device holds a turn that
// has one, see the node's unheld, which also looks at where the names lead.
func openedHere(ctx context.Context, h *Hub, id domain.NodeID, harness domain.HarnessKind, mode domain.PermissionMode, by string, dirs []string) bool {
	if len(dirs) == 0 || mode == domain.PermBypass || by == protocol.ByOutsider {
		return false
	}
	n, err := h.store.GetNode(ctx, id)
	if err != nil {
		return false
	}
	var roots []string
	for _, on := range n.Harnesses {
		if listed, ok := on.Capabilities["open_roots"].([]any); on.Harness == harness && ok {
			for _, root := range listed {
				if dir, ok := root.(string); ok {
					roots = append(roots, dir)
				}
			}
		}
	}
	return !slices.ContainsFunc(dirs, func(dir string) bool {
		return !path.IsAbs(dir) || path.Clean(dir) != dir || !protocol.IsWithinScopeRoots(dir, roots)
	})
}

// turnDirs is where a turn works, for openedHere. A bounded step and a turn with one
// tool stay under the grant wherever they are.
func turnDirs(apart bool, cwd string, scopes []string) []string {
	if apart {
		return nil
	}
	return append([]string{cwd}, scopes...)
}

// unrestricted tells whether the owner has said on a device that its grant does not
// hold this executor while it works for him in this tier. It goes by his own settings
// there, as on a device without a grant, and not in a home that is set up for it.
func unrestricted(ctx context.Context, h *Hub, id domain.NodeID, harness domain.HarnessKind, mode domain.PermissionMode) bool {
	n, err := h.store.GetNode(ctx, id)
	return err == nil && slices.ContainsFunc(n.Harnesses, func(on domain.NodeHarness) bool {
		return on.Harness == harness && (isUnrestricted(on) && mode != domain.PermBypass || fullHere(on) && mode == domain.PermBypass)
	})
}

func isUnrestricted(on domain.NodeHarness) bool { return on.Capabilities["unrestricted"] == true }

// anyUnrestricted tells whether there is a device at all where that is so. What
// cannot be read counts as such.
func anyUnrestricted(ctx context.Context, h *Hub) bool {
	all, err := h.store.ListNodes(ctx)
	return err != nil || slices.ContainsFunc(all, func(n domain.Node) bool {
		return slices.ContainsFunc(n.Harnesses, func(on domain.NodeHarness) bool { return isUnrestricted(on) || fullHere(on) })
	})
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
