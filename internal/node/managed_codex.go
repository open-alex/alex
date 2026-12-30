package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"

	"github.com/pelletier/go-toml/v2"
)

// Keep the host subscription and selected provider, never its MCP servers,
// plugins, hooks, additional directories or global instructions.
func codexConnection(source string) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(source, "config.toml"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var config map[string]any
	if toml.Unmarshal(raw, &config) != nil {
		return nil, say.Errorf("无法解析本机 Codex 连接配置")
	}
	// Codex also brings in the apps and plugins of the ChatGPT account unless told
	// not to, and has goals and a sleep of its own. What the owner asks for then ends
	// up there, and Alex never hears of it. A Codex that does not know a name skips it.
	out := map[string]any{"check_for_update_on_startup": false, "features": map[string]any{"apps": false, "plugins": false, "remote_plugin": false, "goals": false, "sleep_tool": false}}
	for _, k := range []string{"model", "model_provider", "forced_login_method", "forced_chatgpt_workspace_id", "chatgpt_base_url", "openai_base_url", "cli_auth_credentials_store", "service_tier"} {
		if v, ok := config[k].(string); ok {
			out[k] = v
		}
	}
	providers, _ := config["model_providers"].(map[string]any)
	id, _ := out["model_provider"].(string)
	if item, ok := providers[id].(map[string]any); ok && id != "" {
		provider := map[string]any{}
		for _, key := range []string{"name", "base_url", "wire_api", "env_key", "env_key_instructions", "requires_openai_auth", "supports_websockets", "stream_max_retries", "request_max_retries", "stream_idle_timeout_ms", "auth"} {
			if value, exists := item[key]; exists {
				provider[key] = value
			}
		}
		out["model_providers"] = map[string]any{id: provider}
	}
	return toml.Marshal(out)
}

func managedDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	actual, err := filepath.EvalSymlinks(path)
	if err != nil || actual != path || strings.ContainsAny(path, "*?[]\r\n") {
		return say.Errorf("托管目录无效")
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm()&0077 != 0 {
		return say.Errorf("托管目录权限过宽")
	}
	return nil
}

func managedFile(name string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(name), ".managed-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(content)
	if err = errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), name)
}

// gitIdentity is the name and address that the owner's commits in dir carry. A managed
// executor has another HOME, where git finds neither and makes them up out of the
// account and the name of the computer.
func gitIdentity(ctx context.Context, dir string) string {
	who := ""
	for i, value := range gitUser(ctx, dir) {
		if value != "" {
			who += "\t" + []string{"name", "email"}[i] + ` = "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + "\"\n"
		}
	}
	if who == "" {
		return ""
	}
	return "[user]\n" + who
}

func (d *Daemon) managedCodex(ctx context.Context, p protocol.DispatchCommandParams, cwd string, env []string) ([]string, *protocol.WorkspaceGrant, error) {
	if d.grant == nil || p.Harness != domain.HarnessCodex || p.SessionID == "" || p.SkillDigest != protocol.SkillDigest(p.Skills) {
		return nil, nil, say.Errorf("设备无法核对托管能力版本")
	}
	home, root, err := managedState(d.cfg.NodeDir, p.SessionID, p.SkillDigest, p.Harness)
	if err != nil {
		return nil, nil, err
	}
	if err = managedDir(root); err != nil {
		return nil, nil, err
	}
	for _, dir := range []string{home, root} {
		// Codex may have left a cache of plugins from when they were not yet off.
		for _, name := range []string{"AGENTS.md", "AGENTS.override.md", ".agents", "hooks.json"} {
			file := filepath.Join(dir, name)
			if _, e := os.Lstat(file); !errors.Is(e, os.ErrNotExist) {
				return nil, nil, say.Errorf("托管环境包含未授权的配置")
			}
		}
	}
	// An unbound chat must never discover project instructions by accident.
	{
		blocked := []string{".agents/skills", ".codex/config.toml", ".codex/skills", ".codex/hooks.json"}
		if p.CWD == "." {
			blocked = append(blocked, "AGENTS.md", "AGENTS.override.md")
		}
		for _, name := range blocked {
			if _, e := os.Lstat(filepath.Join(cwd, name)); !errors.Is(e, os.ErrNotExist) {
				return nil, nil, say.Errorf("目录存在未纳管的配置 %s，请先核对项目范围", name)
			}
		}
	}
	source, err := natives[p.Harness].own()
	if err != nil {
		return nil, nil, err
	}
	if !filepath.IsAbs(source) {
		return nil, nil, say.Errorf("本机 Codex 登录目录无效")
	}
	config, err := codexConnection(source)
	if err != nil {
		return nil, nil, err
	}
	if err = managedFile(filepath.Join(root, "config.toml"), config); err != nil {
		return nil, nil, err
	}
	// Reference a single node-local login file. No credential bytes are read,
	// logged, copied into a skill or transmitted over the wire by Alex.
	auth := filepath.Join(source, "auth.json")
	target := filepath.Join(root, "auth.json")
	if st, e := os.Stat(auth); e == nil && st.Mode().IsRegular() {
		if old, e := os.Readlink(target); errors.Is(e, os.ErrNotExist) {
			if e = os.Symlink(auth, target); e != nil {
				return nil, nil, e
			}
		} else if e != nil || old != auth {
			return nil, nil, say.Errorf("托管登录来源已变化，请重新建立会话")
		}
	}
	if _, e := os.Stat(auth); e != nil {
		if _, existsErr := os.Lstat(target); existsErr == nil {
			return nil, nil, say.Errorf("本机登录已失效，请重新登录")
		}
	}
	grant := *d.grant
	grant.ReadOnly = slices.Clone(grant.ReadOnly)
	if who := gitIdentity(ctx, cwd); who != "" {
		grant.GitConfig = filepath.Join(root, "gitconfig")
		if err = managedFile(grant.GitConfig, []byte(who)); err != nil {
			return nil, nil, err
		}
		grant.ReadOnly = append(grant.ReadOnly, grant.GitConfig)
	}
	skills := filepath.Join(root, "skills")
	if err = managedDir(skills); err != nil {
		return nil, nil, err
	}
	names := map[string]bool{}
	size := 0
	for _, s := range p.Skills {
		extra, _ := protocol.CheckSkillFiles(s.Files)
		size += len(s.Markdown()) + extra
		if !s.Valid() || names[s.Name] || size > protocol.MaxBundleBytes {
			return nil, nil, say.Errorf("技能清单无效或超过上限")
		}
		names[s.Name] = true
		dir := filepath.Join(skills, s.Name)
		if err = managedDir(dir); err != nil {
			return nil, nil, err
		}
		file := filepath.Join(dir, "SKILL.md")
		if err = managedFile(file, []byte(s.Markdown())); err != nil {
			return nil, nil, err
		}
		raw, e := os.ReadFile(file)
		if e != nil || string(raw) != s.Markdown() {
			return nil, nil, say.Errorf("技能文件核对失败")
		}
		grant.ReadOnly = append(grant.ReadOnly, file)
		for rel, value := range s.Files {
			dest := filepath.Join(dir, filepath.FromSlash(rel))
			if err = managedDir(filepath.Dir(dest)); err != nil {
				return nil, nil, err
			}
			if err = managedFile(dest, []byte(value)); err != nil {
				return nil, nil, err
			}
			read, e := os.ReadFile(dest)
			if e != nil || string(read) != value {
				return nil, nil, say.Errorf("技能资源核对失败")
			}
			grant.ReadOnly = append(grant.ReadOnly, dest)
		}
	}
	entries, err := os.ReadDir(skills)
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range entries {
		if entry.Name() != ".system" && !names[entry.Name()] {
			return nil, nil, say.Errorf("托管环境含未登记技能")
		}
	}
	clean := make([]string, 0, len(env))
	for _, pair := range env {
		key, _, _ := strings.Cut(pair, "=")
		if key == "HOME" || strings.HasPrefix(key, "XDG_") || strings.HasPrefix(key, "CODEX_") || strings.HasPrefix(key, "CLAUDE_") || slices.Contains(buildDirs, key) {
			continue
		}
		clean = append(clean, pair)
	}
	clean = append(clean, "HOME="+home, "CODEX_HOME="+root, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_DATA_HOME="+filepath.Join(home, ".local/share"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"))
	return clean, &grant, nil
}

// Restricted Claude accepts system context from a private file. Pi's fallback
// is text-only. Neither adapter should discover the user's skills or hooks.
func (d *Daemon) managedText(p *protocol.DispatchCommandParams, env []string) ([]string, error) {
	if d.grant == nil || p.SkillDigest != protocol.SkillDigest(p.Skills) || p.SessionID == "" {
		return nil, say.Errorf("托管配置不匹配")
	}
	home, state, err := managedState(d.cfg.NodeDir, p.SessionID, p.SkillDigest, p.Harness)
	if err != nil {
		return nil, err
	}
	if err = managedDir(state); err != nil {
		return nil, err
	}
	var login []string
	switch p.Harness {
	case domain.HarnessCC:
		login = []string{".credentials.json"}
	case domain.HarnessPi:
		login = []string{"auth.json", "models.json"}
	default:
		return nil, say.Errorf("当前执行器不支持受管能力")
	}
	from, err := natives[p.Harness].own()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(from) {
		return nil, say.Errorf("登录来源必须是绝对目录")
	}
	for _, f := range login {
		src, dest := filepath.Join(from, f), filepath.Join(state, f)
		if st, e := os.Stat(src); e == nil && st.Mode().IsRegular() {
			if prev, e := os.Readlink(dest); errors.Is(e, os.ErrNotExist) {
				if err = os.Symlink(src, dest); err != nil {
					return nil, err
				}
			} else if e != nil || prev != src {
				return nil, say.Errorf("登录来源不匹配")
			}
		}
	}
	var clean []string
	for _, pair := range env {
		k, _, _ := strings.Cut(pair, "=")
		if k == "HOME" || strings.HasPrefix(k, "XDG_") || strings.HasPrefix(k, "CODEX_") || strings.HasPrefix(k, "CLAUDE_") || k == "PI_CODING_AGENT_DIR" || slices.Contains(buildDirs, k) {
			continue
		}
		clean = append(clean, pair)
	}
	clean = append(clean, "HOME="+home, natives[p.Harness].variable+"="+state, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"))
	if p.Harness == domain.HarnessCC {
		clean = append(clean, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+from)
	}
	text, err := skillInstructions(p.Skills)
	if err != nil {
		return nil, err
	}
	p.PrefixBlock += text
	return clean, nil
}

// A bounded round uses the very same text-only representation as a managed
// Claude turn. Scripts and paths that would require file access stay out.
func skillInstructions(skills []protocol.Skill) (string, error) {
	var instructions strings.Builder
	names := map[string]bool{}
	for _, skill := range skills {
		text, ok := skill.Instructions()
		if !ok || names[skill.Name] {
			return "", say.Errorf("技能清单无效或超过上限")
		}
		names[skill.Name] = true
		instructions.WriteString(text)
		if instructions.Len() > protocol.MaxSkillText {
			return "", say.Errorf("操作规程超过执行器上下文限制")
		}
	}
	return instructions.String(), nil
}
