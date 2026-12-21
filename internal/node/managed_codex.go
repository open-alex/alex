package node

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/pelletier/go-toml/v2"
)

// Keep the host subscription and selected provider, never its MCP servers,
// plugins, hooks, additional directories or global instructions.
func codexConnection(source string) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(source, "config.toml"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var config map[string]any
	if toml.Unmarshal(raw, &config) != nil {
		return nil, fmt.Errorf("无法解析本机 Codex 连接配置")
	}
	out := map[string]any{"check_for_update_on_startup": false}
	for _, k := range []string{"model", "model_provider", "forced_login_method", "forced_chatgpt_workspace_id", "chatgpt_base_url", "openai_base_url", "cli_auth_credentials_store"} {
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
		return errors.New("托管目录无效")
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm()&0077 != 0 {
		return errors.New("托管目录权限过宽")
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

func (d *Daemon) managedCodex(p protocol.DispatchCommandParams, cwd string, env []string) ([]string, *protocol.WorkspaceGrant, error) {
	if d.grant == nil || p.Harness != domain.HarnessCodex || p.SessionID == "" || p.SkillDigest != protocol.SkillDigest(p.Skills) {
		return nil, nil, errors.New("节点无法核对托管能力版本")
	}
	base, err := filepath.EvalSymlinks(d.cfg.NodeDir)
	if err != nil {
		return nil, nil, err
	}
	base, err = filepath.Abs(base)
	if err != nil {
		return nil, nil, err
	}
	home := filepath.Join(base, "managed", domain.ComputeHash(string(p.SessionID), p.SkillDigest))
	root := filepath.Join(home, "codex")
	if err = managedDir(root); err != nil {
		return nil, nil, err
	}
	for _, dir := range []string{home, root} {
		for _, name := range []string{"AGENTS.md", "AGENTS.override.md", ".agents", "hooks.json", "plugins"} {
			file := filepath.Join(dir, name)
			if _, e := os.Lstat(file); !errors.Is(e, os.ErrNotExist) {
				return nil, nil, errors.New("托管环境包含未授权的配置")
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
				return nil, nil, fmt.Errorf("目录存在未纳管的配置 %s，请先核对项目范围", name)
			}
		}
	}
	source := os.Getenv("CODEX_HOME")
	if source == "" {
		host, e := os.UserHomeDir()
		if e != nil {
			return nil, nil, e
		}
		source = filepath.Join(host, ".codex")
	}
	if !filepath.IsAbs(source) {
		return nil, nil, errors.New("本机 Codex 登录目录无效")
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
			return nil, nil, errors.New("托管登录来源已变化，请重新建立会话")
		}
	}
	if _, e := os.Stat(auth); e != nil {
		if _, existsErr := os.Lstat(target); existsErr == nil {
			return nil, nil, errors.New("本机登录已失效，请重新登录")
		}
	}
	grant := *d.grant
	grant.ReadOnly = slices.Clone(grant.ReadOnly)
	skills := filepath.Join(root, "skills")
	if err = managedDir(skills); err != nil {
		return nil, nil, err
	}
	names := map[string]bool{}
	size := 0
	for _, s := range p.Skills {
		size += len(s.Markdown())
		if !s.Valid() || names[s.Name] || size > 128<<10 {
			return nil, nil, errors.New("技能清单无效或超过上限")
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
			return nil, nil, errors.New("技能文件核对失败")
		}
		grant.ReadOnly = append(grant.ReadOnly, file)
	}
	entries, err := os.ReadDir(skills)
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range entries {
		if entry.Name() != ".system" && !names[entry.Name()] {
			return nil, nil, errors.New("托管环境含未登记技能")
		}
	}
	clean := make([]string, 0, len(env))
	for _, pair := range env {
		key, _, _ := strings.Cut(pair, "=")
		if key == "HOME" || strings.HasPrefix(key, "XDG_") || strings.HasPrefix(key, "CODEX_") || strings.HasPrefix(key, "CLAUDE_") {
			continue
		}
		clean = append(clean, pair)
	}
	clean = append(clean, "HOME="+home, "CODEX_HOME="+root, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_DATA_HOME="+filepath.Join(home, ".local/share"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"))
	return clean, &grant, nil
}
