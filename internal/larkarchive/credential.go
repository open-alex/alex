package larkarchive

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The device allowlist selects the reader. The Hub never supplies a token,
// path, environment variable or gateway address. A file must be a private
// regular sibling of the allowlist. Do not follow a replaced symlink.
func readerToken(dir string, s Config) (string, error) {
	if (s.TokenEnv == "") == (s.TokenFile == "") {
		return "", ErrSource
	}
	token := ""
	if s.TokenFile == "" {
		token = os.Getenv(s.TokenEnv)
	} else {
		if !filepath.IsLocal(s.TokenFile) || filepath.Base(s.TokenFile) != s.TokenFile || !strings.HasSuffix(s.TokenFile, ".token") {
			return "", ErrSource
		}
		path := filepath.Join(dir, s.TokenFile)
		info, e := os.Lstat(path)
		if e != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			return "", ErrSource
		}
		file, e := os.Open(path)
		if e != nil {
			return "", ErrSource
		}
		defer func() { _ = file.Close() }()
		opened, e := file.Stat()
		if e != nil || !os.SameFile(info, opened) || opened.Mode().Perm() != 0600 {
			return "", ErrSource
		}
		raw, e := io.ReadAll(io.LimitReader(file, 4097))
		if e != nil || len(raw) > 4096 {
			return "", ErrSource
		}
		token = strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	}
	if token == "" || len(token) > 4096 || strings.IndexFunc(token, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
		return "", ErrSource
	}
	return token, nil
}

// Unknown additions require review even if their names end in ".read".
func readScope(scope string) bool {
	switch scope {
	case "chats.read", "messages.read", "people.read", "org.read", "calendar.read", "okr.read", "meetings.read", "search.read", "tasks.read", "docs.read", "approvals.read", "mail.read":
		return true
	}
	return false
}
