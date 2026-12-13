package driver

import (
	"os/exec"
	"strings"
	"time"
)

const (
	// Only the diagnostic prefix is retained. All subsequent output must still be consumed.
	stderrLimit = 64 << 10
	// Bound the wait for an inherited stderr descriptor after the CLI exits.
	pipeCloseGrace = 2 * time.Second
)

type stderrCapture struct {
	prefix strings.Builder
}

// os/exec owns the copy loop, and Wait joins it before the caller reads the prefix.
func captureStderr(cmd *exec.Cmd) *stderrCapture {
	dst := new(stderrCapture)
	cmd.Stderr = dst
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = pipeCloseGrace
	}
	return dst
}

func (c *stderrCapture) Write(p []byte) (int, error) {
	if left := stderrLimit - c.prefix.Len(); left > 0 {
		if _, err := c.prefix.Write(p[:min(left, len(p))]); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (c *stderrCapture) text() string {
	return strings.TrimSpace(strings.ToValidUTF8(c.prefix.String(), "�"))
}
