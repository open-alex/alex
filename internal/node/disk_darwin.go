package node

import (
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// rename never takes the place of something else.
func rename(from, to string) error {
	if err := unix.RenamexNp(from, to, unix.RENAME_EXCL); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// changedAt is when a file or what is said of it was last changed.
func changedAt(info os.FileInfo) time.Time {
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(s.Ctimespec.Unix())
	}
	return time.Now()
}
