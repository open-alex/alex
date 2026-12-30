package adapter

import (
	"encoding/base64"
	"strings"

	"github.com/open-alex/alex/internal/protocol"
)

// maxLine is the longest line an executor may write. A picture comes inside one, in
// base64, and Claude Code writes it twice. A longer line ends the turn.
const maxLine = 64 << 20

// apartPictures takes the pictures out of what a tool gave back. In text they are
// of no use to anyone, and would leave no room for the words next to them.
func apartPictures(content []any) (rest []any, pictures []protocol.Picture) {
	for _, item := range content {
		m, _ := item.(map[string]any)
		coded := ""
		switch m["type"] {
		case "image": // MCP has it right there, Claude in its source
			coded, _ = m["data"].(string)
			if source, ok := m["source"].(map[string]any); ok {
				coded, _ = source["data"].(string)
			}
		case "inputImage":
			url, _ := m["imageUrl"].(string)
			if head, data, ok := strings.Cut(url, ","); ok && strings.HasPrefix(head, "data:image/") && strings.HasSuffix(head, ";base64") {
				coded = data
			}
		}
		if coded == "" {
			rest = append(rest, item)
		} else if data, err := base64.StdEncoding.DecodeString(coded); err == nil {
			pictures = append(pictures, protocol.Picture{Data: data})
		}
	}
	return rest, pictures
}
