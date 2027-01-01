package protocol

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Tools give these names to files that hold a credential. Code and notes about
// credentials are called other things, and nothing gets a refused file committed.
var (
	credentialFile = regexp.MustCompile(`^(\.env.*|.*\.(env|pem|key|p12|pfx|ppk|kdbx)|credentials(\.json|\.csv)?|client_secret.*\.json|id_(rsa|dsa|ecdsa|ed25519))$`)
	sampleEnv      = regexp.MustCompile(`^((.*[._-])?(example|sample|template)\.env|\.env(\..+)?\.(example|sample|template))$`)
)

// Private tells by its name whether a file may hold a credential or is an executor's
// own setting. It is neither committed nor sent to the owner without his word.
func Private(path string) bool {
	file := strings.ToLower(filepath.Base(path))
	return credentialFile.MatchString(file) && !sampleEnv.MatchString(file) || file == ".gitmodules" || strings.HasPrefix(path, ".codex/") || strings.HasPrefix(path, ".claude/")
}
