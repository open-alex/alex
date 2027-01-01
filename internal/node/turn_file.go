package node

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	fileChunk   = 2 << 20
	maxTurnFile = 64 << 20
)

// turn_dirs holds where a session worked, its own directory first. The Hub is
// not asked for it: what a device hands out is for the device to decide.
const dirsSchema = `
CREATE TABLE IF NOT EXISTS turn_dirs (
	session_id TEXT PRIMARY KEY,
	dirs TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS copied_from (
	copy TEXT PRIMARY KEY,
	repo TEXT NOT NULL,
	gone INTEGER NOT NULL DEFAULT 0
);`

func (j *Journal) recordDirs(ctx context.Context, sid domain.SessionID, dirs []string) error {
	raw, _ := json.Marshal(dirs)
	_, err := j.db.ExecContext(ctx, `INSERT INTO turn_dirs(session_id, dirs) VALUES(?, ?) ON CONFLICT(session_id) DO UPDATE SET dirs=excluded.dirs`, string(sid), string(raw))
	return err
}

func (j *Journal) recordCopy(ctx context.Context, own protocol.OwnCopy) error {
	real, _ := filepath.EvalSymlinks(own.Dir) // whoever works there may call it that
	_, err := j.db.ExecContext(ctx, `INSERT INTO copied_from(copy, repo) VALUES(?1, ?3), (?2, ?3) ON CONFLICT(copy) DO UPDATE SET repo=excluded.repo`, own.Dir, cmp.Or(real, own.Dir), own.Of)
	return err
}

// putBack is where a file of a copy is once that is gone: at the same place in what
// it was a copy of. Whether the owner may have it from there is decided as ever.
func (j *Journal) putBack(ctx context.Context, name string) string {
	for at := filepath.Clean(name); !isDir(at); at = filepath.Dir(at) {
		var repo string
		if j.db.QueryRowContext(ctx, `SELECT repo FROM copied_from WHERE copy=?`, at).Scan(&repo) == nil {
			rel, _ := filepath.Rel(at, name)
			return filepath.Join(repo, rel)
		}
	}
	return name
}

// age is how long ago a file was written, or nothing if that was when a copy was put
// back: it is as old as the answer that shows it then, whatever its time says.
func (j *Journal) age(ctx context.Context, written time.Time) time.Duration {
	at, back := written.UnixMilli(), 0
	if err := j.db.QueryRowContext(ctx, `SELECT count(*) FROM copied_from WHERE ? BETWEEN gone-300000 AND gone`, at).Scan(&back); err != nil || back > 0 {
		return 0
	}
	return time.Since(written)
}

func (j *Journal) dirs(ctx context.Context, sid domain.SessionID) (dirs []string) {
	var raw string
	if j.db.QueryRowContext(ctx, `SELECT dirs FROM turn_dirs WHERE session_id=?`, string(sid)).Scan(&raw) == nil {
		_ = json.Unmarshal([]byte(raw), &dirs)
	}
	return dirs
}

// staysError is why a file is not for this way, now or later.
type staysError struct{ error }

func (e staysError) Unwrap() error { return e.error }

func (d *Daemon) serveTurnFile(ctx context.Context, c *websocket.Conn, msg protocol.WireMessage) {
	var p protocol.TurnFileParams
	reply := protocol.WireMessage{ID: msg.ID}
	if err := json.Unmarshal(msg.Params, &p); err != nil || p.Path == "" && len(p.Among) == 0 || p.Offset < 0 {
		reply.Error = &protocol.WireError{Code: -32602, Message: "path required"}
	} else if res, err := d.turnFile(ctx, p); err != nil {
		code := -32003
		if errors.As(err, new(staysError)) {
			code = protocol.CodeStays
		}
		reply.Error = wireError(code, err)
	} else {
		reply.Result, _ = json.Marshal(res)
	}
	_ = d.writeWire(ctx, c, reply)
}

func (d *Daemon) turnFile(ctx context.Context, p protocol.TurnFileParams) (protocol.TurnFileResult, error) {
	var out protocol.TurnFileResult
	if len(p.Among) > 0 {
		for _, name := range p.Among {
			path, err := d.fileForOwner(ctx, p, name)
			if err != nil {
				continue
			}
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() <= maxTurnFile {
				out.There = append(out.There, name)
			}
		}
		return out, nil
	}
	path, err := d.fileForOwner(ctx, p, p.Path)
	if err != nil {
		return out, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // else a pipe waits for whoever writes to it
	if err != nil {
		return out, directoryError(err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return out, directoryError(err)
	}
	// Something else may have been put there between the look and the opening.
	if again, err := d.fileForOwner(ctx, p, p.Path); err != nil {
		return out, err
	} else if now, err := os.Lstat(again); err != nil || !os.SameFile(info, now) {
		return out, say.Errorf("这个文件正在变，请过一会儿再取")
	}
	switch {
	case info.IsDir():
		return out, staysError{say.Errorf("这是一个目录，不是文件")}
	case !info.Mode().IsRegular():
		return out, staysError{say.Errorf("这不是可以取的文件")}
	case info.Size() > maxTurnFile:
		return out, staysError{say.Errorf("文件有 %d MB，超过 %d MB 的不能从这里取，请到设备上拿", info.Size()>>20, int64(maxTurnFile>>20))}
	}
	out = protocol.TurnFileResult{Name: filepath.Base(path), Size: info.Size(), Modified: info.ModTime(), Age: d.journal.age(ctx, info.ModTime())}
	if p.Have == out.Version() {
		return out, nil
	}
	out.Data, err = io.ReadAll(io.NewSectionReader(f, p.Offset, fileChunk))
	return out, err
}

// Executors point into a file as report.md:12 or report.md#L12.
var fileLine = regexp.MustCompile(`(:\d+){1,2}$|#L\d+(-L?\d+)?$`)

// fileForOwner finds a file an answer names. It has to be where that session
// worked, or in a directory the owner opened on this device. Links that lead out
// of there, anything hidden below it and Alex's own data stay here: that is where
// keys and settings live. Where he opened the whole device, his page also gets what
// an answer of that session shows him from elsewhere, be it in /tmp.
func (d *Daemon) fileForOwner(ctx context.Context, p protocol.TurnFileParams, name string) (string, error) {
	sid, said := p.SessionID, name
	if id, ok := strings.CutPrefix(name, protocol.PicturePath); ok {
		return d.keptPicture(sid, id)
	}
	dirs := d.journal.dirs(ctx, sid)
	name = inHome(name)
	if !filepath.IsAbs(name) {
		if len(dirs) == 0 {
			return "", staysError{say.Errorf("这台设备没有记下那一轮在哪个目录里做，请到设备上找这个文件")}
		}
		name = filepath.Join(dirs[0], name)
	}
	name = d.journal.putBack(ctx, name)
	path, err := filepath.EvalSymlinks(name)
	if errors.Is(err, os.ErrNotExist) {
		path, err = filepath.EvalSymlinks(fileLine.ReplaceAllString(name, ""))
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", directoryError(err)
	}
	opened, _ := projectRoots(d.cfg.NodeDir)
	found := path
	if err != nil { // what is not there is refused the same way, or it could be asked for
		dir, _ := filepath.EvalSymlinks(filepath.Dir(name))
		found = filepath.Join(dir, filepath.Base(name))
	}
	alex := inside(d.alexHome(), found)
	for _, root := range append(dirs, opened...) {
		if real, err := filepath.EvalSymlinks(root); err == nil {
			root = real
		}
		rel := inside(root, found)
		if root == "/" || rel == "" || rel != "." && strings.Contains("/"+rel, "/.") {
			continue
		}
		// Alex's own data is no place to take from, but a directory it made there for a turn is.
		if at := inside(d.cfg.NodeDir, root); alex != "" && (at == "" || at == ".") {
			continue
		}
		if err != nil {
			return "", say.Errorf("设备上没有这个文件，可能已经改名或删掉了")
		}
		return path, nil
	}
	if p.OnPage && alex == "" && slices.Contains(opened, everything) && (!strings.Contains(found, "/.") || isMedia(path)) && d.journal.shows(ctx, sid, said) {
		if err != nil {
			return "", say.Errorf("设备上没有这个文件，可能已经改名或删掉了")
		}
		return path, nil
	}
	return "", staysError{say.Errorf("这个文件不在允许取用的目录里，请到设备上拿")}
}

// isMedia goes by what is in a file. Keys and settings lie hidden, and are none of these.
func isMedia(path string) bool {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return false
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	kind, _, _ := strings.Cut(http.DetectContentType(head[:n]), "/")
	return kind == "image" || kind == "video" || kind == "audio" || bytes.HasPrefix(head, []byte("%PDF-"))
}

var percentCoded = regexp.MustCompile(`(%[0-9A-Fa-f]{2})+`)

// shows tells whether an answer of that session links to a file or has its path in code.
// The device goes by what it heard the executor say itself, not by what the Hub makes of it.
func (j *Journal) shows(ctx context.Context, sid domain.SessionID, name string) bool {
	rows, err := j.db.QueryContext(ctx, `SELECT coalesce(json_extract(payload_json,'$.text'),'') FROM outbound_events WHERE session_id=? AND event_type=?`, string(sid), protocol.EventAssistantMessage)
	if err != nil {
		return false
	}
	defer func() { _ = rows.Close() }()
	q := regexp.QuoteMeta(name)
	at := `(?:(?:file|sandbox):(?://(?:localhost)?)?)?` + q
	shown, err := regexp.Compile("\\]\\(" + at + "[ )]|<" + at + ">|`" + q + "`|(?m:^[ \\t]*" + q + "[ \\t]*$)")
	if err != nil {
		return false
	}
	for rows.Next() {
		var text string
		if rows.Scan(&text) != nil {
			return false
		}
		if shown.MatchString(text) || shown.MatchString(percentCoded.ReplaceAllStringFunc(text, func(s string) string {
			plain, _ := url.PathUnescape(s)
			return plain
		})) {
			return true
		}
	}
	return false
}

// inside is the way from a directory to something in it, or "" if it is elsewhere.
// It goes by the directories themselves: many a disk takes a name in any case.
func inside(dir, path string) string {
	want, err := os.Stat(dir)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	for at := path; ; at = filepath.Dir(at) {
		if here, err := os.Stat(at); err == nil && os.SameFile(want, here) {
			rel, _ := filepath.Rel(at, path)
			return rel
		}
		if at == filepath.Dir(at) {
			return ""
		}
	}
}
