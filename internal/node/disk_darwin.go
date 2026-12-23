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

// born is when a file was made, or zero where that is not known.
func born(name string) time.Time {
	if info, err := os.Lstat(name); err == nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			return time.Unix(st.Birthtimespec.Unix())
		}
	}
	return time.Time{}
}
