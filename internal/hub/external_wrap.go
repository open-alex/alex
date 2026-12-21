package hub

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

var externalDataTagRe = regexp.MustCompile(`(?i)<\s*(/?)\s*external_data\b`)

// WrapExternalData encloses untrusted external IM text inside a random-nonce
// <external_data> envelope and neutralizes any forged opening/closing tags inside content.
func WrapExternalData(source, coverage, content string) (wrapped, nonce string) {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	nonce = hex.EncodeToString(b)
	safe := externalDataTagRe.ReplaceAllStringFunc(content, func(match string) string {
		return "&lt;" + strings.TrimPrefix(match, "<")
	})
	safe = strings.ReplaceAll(safe, "</external_data>", "&lt;/external_data&gt;")
	wrapped = fmt.Sprintf(
		"<external_data nonce=%q source=%q coverage=%q trust_origin=\"external\">\n%s\n</external_data>",
		nonce, source, coverage, safe,
	)
	return wrapped, nonce
}
