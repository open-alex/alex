//go:build !darwin

package desktop

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

var errNotHere = errors.New("the screen of this system cannot be shown yet")

func StandAlone() error { return errNotHere }

func Serve(io.Reader, io.Writer) error { return errNotHere }

func Ask(string) error { return errNotHere }

func Allowed() (Allowance, error) { return Allowance{}, errNotHere }

func Allow(string) error { return errNotHere }

// Here tells a system with a desktop that is not supported from one that has none.
func Here() Standing {
	for _, sign := range []string{"/tmp/.X11-unix/X*", "/run/user/*/wayland-*"} {
		if found, _ := filepath.Glob(sign); len(found) > 0 {
			return Standing{State: Unsupported}
		}
	}
	if os.PathSeparator == '\\' {
		return Standing{State: Unsupported}
	}
	return Standing{State: NoScreen}
}
