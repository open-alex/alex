package node

import (
	"os"

	"golang.org/x/sys/unix"
)

// rename never takes the place of something else.
func rename(from, to string) error {
	if err := unix.RenamexNp(from, to, unix.RENAME_EXCL); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
