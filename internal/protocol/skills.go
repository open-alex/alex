package protocol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/open-alex/alex/internal/domain"
)

// A portable skill contains instructions only. Never unpack scripts, copy
// caller-selected paths or allow a manifest to change native permissions.
type Skill struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Files       map[string]string `json:"files,omitempty"`
	Content     string            `json:"content"`
}

var skillName = regexp.MustCompile("^[a-z0-9]+(-[a-z0-9]+)*$")

func (s Skill) Valid() bool {
	_, err := CheckSkillFiles(s.Files)
	return err == nil && ValidSkillName(s.Name) && len(s.Description) <= 1024 && strings.TrimSpace(s.Description) != "" && !strings.ContainsAny(s.Description, "\r\n\x00") && len(s.Content) <= 32768 && strings.TrimSpace(s.Content) != "" && !strings.ContainsRune(s.Content, 0)
}
func (s Skill) Markdown() string {
	desc, _ := json.Marshal(s.Description)
	return fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s\n", s.Name, desc, strings.TrimSpace(s.Content))
}
func SkillDigest(skills []Skill) string {
	parts := []string{"alex-managed-v1"}
	for _, s := range skills {
		parts = append(parts, s.Markdown())
		if len(s.Files) > 0 {
			encoded, _ := json.Marshal(s.Files)
			parts = append(parts, string(encoded))
		}
	}
	return domain.ComputeHash(parts...)
}
