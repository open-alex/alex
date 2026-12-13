package hostinfo

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"sync"

	"github.com/open-alex/alex/internal/domain"
)

// ProcessIdentity is frozen on startup. A later rename must not change the
// identity reported by a still-running Hub or a reconnecting Node.
type ProcessIdentity struct{ ID, Revision, Digest string }

// Process returns empty evidence on an unreadable executable or missing build metadata.
func Process() ProcessIdentity { return runningProcess() }

var runningProcess = sync.OnceValue(func() (p ProcessIdentity) {
	p = ProcessIdentity{ID: domain.NewID()}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				p.Revision = setting.Value
			}
		}
	}
	p.Digest = processDigest()
	return p
})

func imageDigest(file *os.File) string {
	before, statErr := file.Stat()
	sum := sha256.New()
	n, err := io.Copy(sum, file)
	after, afterErr := file.Stat()
	if closeErr := file.Close(); statErr != nil || err != nil || afterErr != nil || closeErr != nil || n != before.Size() || n != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return ""
	}
	return fmt.Sprintf("%x", sum.Sum(nil))
}
