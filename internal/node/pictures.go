package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/open-alex/alex/internal/browser"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	maxPicture   = 32 << 20
	mostPictures = 20 // of one step
	picturesStay = 30 * 24 * time.Hour
)

var (
	pictureTypes = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "image/gif": ".gif"}
	pictureID    = regexp.MustCompile(`^[0-9a-f]{32}\.(png|jpg|webp|gif)$`)
)

func (d *Daemon) picturesOf(sid domain.SessionID) string {
	return filepath.Join(d.cfg.NodeDir, "pictures", sanitizeRefSegment(string(sid)))
}

// keepPictures puts aside what a step looked at. The file may be written anew by the
// next screenshot, or lie where the owner has opened nothing. What cannot be kept is
// left out: the step itself went well.
func (d *Daemon) keepPictures(sid domain.SessionID, cwd string, seen []protocol.Picture) (kept []domain.Picture) {
	for _, p := range seen[:min(len(seen), mostPictures)] {
		data, name := p.Data, ""
		if p.Path != "" {
			path := inHome(p.Path)
			if !filepath.IsAbs(path) {
				path = filepath.Join(cwd, path)
			}
			data, name = readPicture(path), filepath.Base(path)
		}
		ext := pictureTypes[http.DetectContentType(data)]
		if ext == "" || len(data) > maxPicture {
			continue
		}
		sum := sha256.Sum256(data)
		id := hex.EncodeToString(sum[:16]) + ext
		dir := d.picturesOf(sid)
		if os.MkdirAll(dir, 0o700) != nil || os.WriteFile(filepath.Join(dir, id), data, 0o600) != nil {
			continue
		}
		kept = append(kept, domain.Picture{ID: id, Name: name})
	}
	return kept
}

func readPicture(path string) []byte {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // else a pipe waits for whoever writes to it
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > maxPicture {
		return nil
	}
	data, _ := io.ReadAll(io.LimitReader(f, maxPicture+1))
	return data
}

func (d *Daemon) keptPicture(sid domain.SessionID, id string) (string, error) {
	path := filepath.Join(d.picturesOf(sid), id)
	if pictureID.MatchString(id) {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", staysError{say.Errorf("这张图设备上已经没有了，只保留 30 天")}
}

// dropOldPictures runs beside the daemon and looks once a day, for old browsers as well.
func dropOldPictures(ctx context.Context, dir string) {
	for {
		found, _ := filepath.Glob(filepath.Join(dir, "pictures", "*", "*"))
		for _, path := range found {
			if info, err := os.Lstat(path); err == nil && time.Since(info.ModTime()) > picturesStay {
				_ = os.Remove(path)
				_ = os.Remove(filepath.Dir(path)) // stays as long as anything is in it
			}
		}
		browser.DropOld(dir)
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}
