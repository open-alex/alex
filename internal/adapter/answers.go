package adapter

import (
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// Stuck is the state of a CLI that is installed and starts, but never gets anywhere.
const Stuck = "stuck"

// StartLimit is how long a CLI may take to print its version. Usually that is a
// fraction of a second; right after an update macOS checks the file first.
const StartLimit = 6 * time.Second

// Answers reports whether a CLI still gets as far as printing its version. Only
// silence counts against it: one that fails has started, and its turns say why.
func Answers(ctx context.Context, binPath string, limit time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, "--version")
	StopWithTree(ctx, cmd)
	return cmd.Run() == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// Binary is the program behind an adapter, empty when it needs none.
func Binary(ad protocol.HarnessAdapter) string {
	switch a := ad.(type) {
	case *ClaudeAdapter:
		return a.BinaryPath
	case *CodexAdapter:
		return a.BinaryPath
	case *AgyAdapter:
		return a.BinaryPath
	case *PiAdapter:
		return a.BinaryPath
	}
	return ""
}
