package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
)

// claudeManaged is where the settings are that a company puts on its devices. The owner cannot change them.
var claudeManaged = map[string]string{"darwin": "/Library/Application Support/ClaudeCode", "linux": "/etc/claude-code"}[runtime.GOOS]

// claudeOff tells why Claude asks although the turn was to go by itself, where its settings are the reason: TierOff
// with the files that say so, one a line, the ones of a company first. It is empty where they are not. Claude names
// the settings as the reason for auto, but not the file, and for full access it says nothing at all.
func claudeOff(asked domain.PermissionMode, offBy any, env []string, cwd string) string {
	key := map[domain.PermissionMode]string{domain.PermAuto: "disableAutoMode", domain.PermBypass: "disableBypassPermissionsMode"}[asked]
	if key == "" {
		return ""
	}
	files := claudeSettingsWith(key, env, cwd)
	if len(files) == 0 && (asked != domain.PermAuto || offBy != "auto_mode_settings") {
		return ""
	}
	return strings.Join(append([]string{protocol.TierOff}, files...), "\n")
}

func claudeSettingsWith(key string, env []string, cwd string) (found []string) {
	get := func(name string) string {
		for _, pair := range slices.Backward(env) {
			if value, ok := strings.CutPrefix(pair, name+"="); ok {
				return value
			}
		}
		return ""
	}
	home, config := get("HOME"), get("CLAUDE_CONFIG_DIR")
	if config == "" && home != "" {
		config = filepath.Join(home, ".claude")
	}
	var files []string
	if claudeManaged != "" {
		files = append(files, filepath.Join(claudeManaged, "managed-settings.json"))
		more, _ := filepath.Glob(filepath.Join(claudeManaged, "managed-settings.d", "*.json"))
		files = append(files, more...)
	}
	if config != "" {
		files = append(files, filepath.Join(config, "remote-settings.json"), filepath.Join(config, "settings.json"))
	}
	for dir := cwd; filepath.IsAbs(dir); dir = filepath.Dir(dir) {
		files = append(files, filepath.Join(dir, ".claude", "settings.json"), filepath.Join(dir, ".claude", "settings.local.json"))
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil || dir == filepath.Dir(dir) || dir == home {
			break
		}
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var set map[string]any
		if json.Unmarshal(data, &set) != nil {
			continue
		}
		rules, _ := set["permissions"].(map[string]any)
		if set[key] != "disable" && rules[key] != "disable" {
			continue
		}
		if rest, ok := strings.CutPrefix(file, home+"/"); ok && home != "" {
			file = "~/" + rest
		}
		if !slices.Contains(found, file) {
			found = append(found, file)
		}
	}
	return found
}
