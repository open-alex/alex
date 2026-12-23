package protocol

import (
	"io/fs"
	"strings"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/say"
)

type SkillSourceQuery struct {
	Source   string `json:"source,omitempty"`
	Skill    string `json:"skill,omitempty"`
	Revision string `json:"revision,omitempty"`
}

type SkillSource struct {
	Source   string            `json:"source"`
	Skill    string            `json:"skill"`
	Revision string            `json:"revision"`
	Files    map[string]string `json:"files,omitempty"`
}

const MethodSkillSource = "node.skill_source"
const MaxSkillBytes = 256 << 10
const MaxBundleBytes = 1 << 20

func ValidSkillName(n string) bool { return len(n) <= 64 && skillName.MatchString(n) }
func ValidSkillFile(n string) bool {
	if len(n) > 200 || !fs.ValidPath(n) || strings.ContainsAny(n, "\\:*?[]\n\r\x00") {
		return false
	}
	lower := strings.ToLower(n)
	if strings.HasSuffix(lower, ".key") || strings.HasSuffix(lower, ".pem") || strings.HasSuffix(lower, ".p12") || strings.Contains(lower, "credentials") || strings.HasSuffix(lower, "auth.json") {
		return false
	}
	parts := strings.Split(n, "/")
	if len(parts) < 2 || len(parts) > 7 {
		return false
	}
	switch parts[0] {
	case "references", "scripts", "assets", "templates":
	default:
		return false
	}
	for _, part := range parts {
		if strings.HasPrefix(part, ".") || strings.TrimSpace(part) != part {
			return false
		}
	}
	return true
}
func CheckSkillFiles(files map[string]string) (int, error) {
	if len(files) > 64 {
		return 0, say.Errorf("技能资源文件数超过 64")
	}
	seen := map[string]bool{}
	total := 0
	for name, value := range files {
		k := strings.ToLower(name)
		total += len(value) + len(name)
		if !ValidSkillFile(name) || !utf8.ValidString(value) || strings.ContainsRune(value, 0) || seen[k] || total > MaxSkillBytes {
			return 0, say.Errorf("技能文件无效、重名或超出 256 KiB")
		}
		seen[k] = true
	}
	return total, nil
}
