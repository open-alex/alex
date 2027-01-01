package node

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/say"
)

// toTrash puts a directory where the system of this device keeps what was thrown
// away, and tells its place there. It stays on its disk, so it is done at once.
func toTrash(path string) (string, error) {
	trash, err := trashOf(path)
	if err != nil {
		return "", say.Errorf("没能移进废纸篓，什么都没动：%s", reasonOf(err))
	}
	into, now := trash, time.Now()
	if runtime.GOOS != "darwin" {
		into = filepath.Join(trash, "files")
	}
	for n := range 20 {
		name := filepath.Base(path)
		if n > 0 {
			name = fmt.Sprintf("%s %s", name, now.Add(time.Duration(n-1)*time.Second).Format("2006-01-02 15.04.05"))
		}
		to := filepath.Join(into, name)
		if _, err = os.Lstat(to); err == nil { // it is there already, from before
			continue
		}
		note := ""
		if runtime.GOOS != "darwin" {
			note = filepath.Join(trash, "info", name+".trashinfo")
			text := "[Trash Info]\nPath=" + (&url.URL{Path: path}).EscapedPath() + "\nDeletionDate=" + now.Format("2006-01-02T15:04:05") + "\n"
			if err = os.WriteFile(note, []byte(text), 0o600); err != nil {
				break
			}
		}
		if err = os.Rename(path, to); err == nil {
			return to, nil
		}
		if note != "" {
			_ = os.Remove(note)
		}
		if !errors.Is(err, os.ErrExist) {
			break
		}
	}
	if err == nil {
		err = os.ErrExist
	}
	return "", say.Errorf("没能移进废纸篓，什么都没动：%s", reasonOf(err))
}

// trashOf is the trash at home, or on another disk the one of that disk.
func trashOf(path string) (string, error) {
	home := ownHome()
	disk, err := diskOf(path)
	if err != nil {
		return "", err
	}
	trash, own := filepath.Join(home, ".Trash"), fmt.Sprint(os.Getuid())
	if runtime.GOOS != "darwin" {
		trash = filepath.Join(home, ".local", "share", "Trash")
	}
	if at, err := diskOf(home); err != nil || at != disk {
		top := path
		for {
			up := filepath.Dir(top)
			if at, err := diskOf(up); err != nil || at != disk || up == top {
				break
			}
			top = up
		}
		if trash = filepath.Join(top, ".Trash-"+own); runtime.GOOS == "darwin" {
			trash = filepath.Join(top, ".Trashes", own)
		}
	}
	dirs := []string{trash}
	if runtime.GOOS != "darwin" {
		dirs = []string{filepath.Join(trash, "files"), filepath.Join(trash, "info")}
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	return trash, nil
}

func diskOf(path string) (uint64, error) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.ErrUnsupported
	}
	return uint64(sys.Dev), nil // #nosec G115 -- only compared
}
