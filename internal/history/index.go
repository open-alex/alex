package history

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

const (
	maxIndexed = 5000 // of one tool, the latest first
	maxTitle   = 80   // characters
)

var kinds = []string{"cc", "codex", "agy"} // in the order of sources

// Index lists the conversations that the owner led in the coding tools himself.
// Helpers and what a program started are left out, and so is what he archived.
func Index(ctx context.Context) protocol.DeviceSessions {
	out := protocol.DeviceSessions{Sessions: []protocol.DeviceSession{}, Sources: []protocol.SessionSource{}}
	add := func(kind string, list []protocol.DeviceSession, err error) {
		latest := map[string]protocol.DeviceSession{}
		for _, s := range list {
			if old, ok := latest[s.ID]; s.ID != "" && (!ok || s.Updated.After(old.Updated)) {
				latest[s.ID] = s
			}
		}
		list = list[:0]
		for _, s := range latest {
			s.Source, s.Title = kind, heading(s.Title)
			list = append(list, s)
		}
		slices.SortFunc(list, func(a, b protocol.DeviceSession) int {
			return cmp.Or(b.Updated.Compare(a.Updated), cmp.Compare(a.ID, b.ID))
		})
		row := protocol.SessionSource{Source: kind}
		switch {
		case ctx.Err() != nil:
			row.Problem = say.T("记录太多，没有在时限内看完")
		case err != nil && say.Ours(err):
			row.Problem = err.Error()
		case err != nil:
			row.Problem = say.T("有的记录读不出来")
		case len(list) > maxIndexed:
			row.Problem = say.T("只登记最近的 %d 条", maxIndexed)
		}
		list = list[:min(len(list), maxIndexed)]
		row.Count = len(list)
		out.Sources = append(out.Sources, row)
		out.Sessions = append(out.Sessions, list...)
	}
	// The small ones come first, so that a long history does not use up their time.
	list, err := opencode(ctx)
	add("opencode", list, err)
	list, err = cursor(ctx)
	add("cursor", list, err)
	byKind, errs := recorded(ctx)
	for i, kind := range kinds {
		add(kind, byKind[i], errs[i])
	}
	return out
}

// heading makes a title fit to leave the device: one short line without keys.
func heading(text string) string {
	text = strings.Join(strings.Fields(Mask(cut(text, maxKept))), " ")
	if r := []rune(text); len(r) > maxTitle {
		return string(r[:maxTitle-1]) + "…"
	}
	return text
}

// A name that just gives the creation time tells less than the first question.
func defaultTitle(title string) bool {
	stamp, ok := strings.CutPrefix(title, "New session - ")
	if !ok {
		return false
	}
	_, err := time.Parse(time.RFC3339, stamp)
	return err == nil
}

// recorded goes through the files that Read knows too.
func recorded(ctx context.Context) (byKind [][]protocol.DeviceSession, errs []error) {
	list, _ := files(time.Time{})
	byKind, errs = make([][]protocol.DeviceSession, len(sources)), make([]error, len(sources))
	for i, s := range sources {
		// A tool that was never used here is no problem. A folder that is closed is.
		if _, err := os.Stat(s.dir()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs[i] = err
		} else if _, err := os.ReadDir(s.dir()); err != nil && !s.one && !errors.Is(err, fs.ErrNotExist) {
			errs[i] = err
		}
	}
	names := codexNames()
	var mu sync.Mutex
	var wg sync.WaitGroup
	todo := make(chan file)
	for range min(8, runtime.NumCPU()) {
		wg.Go(func() {
			for f := range todo {
				var found []protocol.DeviceSession
				var err error
				if sources[f.source].one {
					found, err = typedAt(ctx, f)
				} else {
					found, err = ledIn(ctx, f, names)
				}
				mu.Lock()
				byKind[f.source] = append(byKind[f.source], found...)
				if err != nil && !errors.Is(err, fs.ErrNotExist) {
					errs[f.source] = err
				}
				mu.Unlock()
			}
		})
	}
	for _, f := range list {
		if ctx.Err() != nil {
			break
		}
		todo <- f
	}
	close(todo)
	wg.Wait()
	app, err := antigravityApp(ctx)
	byKind[2], errs[2] = append(byKind[2], app...), errors.Join(errs[2], err)
	return byKind, errs
}

// ledIn reads a file that has one conversation, and finds none if he did not lead it.
func ledIn(ctx context.Context, f file, names map[string]string) ([]protocol.DeviceSession, error) {
	s := protocol.DeviceSession{Updated: f.changed}
	var first, title string
	named, his := false, false
	err := rows(ctx, f, false, func(_ int, r record) bool {
		switch {
		case r.skip:
			his = false
			return false
		case r.title != "":
			if r.named || !named {
				title, named = r.title, r.named
			}
			return true
		case !his && (r.owner || r.unsure):
			if spokenText(cut(r.text, maxKept)) == "" {
				return true
			}
			s.Dir = r.dir
			his, s.ID, first, s.Started = true, r.talk, strings.Clone(cut(r.text, maxKept)), r.at
		}
		return kinds[f.source] != "codex" || !his // its name is in another file
	})
	if err != nil || !his {
		return nil, err
	}
	if kinds[f.source] == "cc" { // one that was branched off begins with rows of the other
		s.ID = strings.TrimSuffix(filepath.Base(f.path), ".jsonl")
	}
	s.Title = cmp.Or(title, names[s.ID], first)
	if !named && defaultTitle(s.Title) {
		s.Title = first
	}
	return []protocol.DeviceSession{s}, nil
}

// codexNames are the titles that Codex shows. The last one counts.
func codexNames() map[string]string {
	names := map[string]string{}
	in, err := os.Open(under("CODEX_HOME", ".codex", "session_index.jsonl"))
	if err != nil {
		return names
	}
	defer func() { _ = in.Close() }()
	for lines := bufio.NewScanner(in); lines.Scan(); {
		var row struct {
			ID   string
			Name string `json:"thread_name"`
		}
		if json.Unmarshal(lines.Bytes(), &row) == nil && row.Name != "" {
			names[row.ID] = row.Name
		}
	}
	return names
}

// typedAt groups what was typed at the prompt of Antigravity. Conversations that
// a program began are not in that file.
func typedAt(ctx context.Context, f file) ([]protocol.DeviceSession, error) {
	at := map[string]int{}
	var out []protocol.DeviceSession
	err := rows(ctx, f, false, func(_ int, r record) bool {
		if r.talk == "-" || strings.ContainsAny(r.talk, `/\`) { // not every row says which one it was
			return true
		}
		i, ok := at[r.talk]
		if !ok {
			if spokenText(cut(r.text, maxKept)) == "" {
				return true
			}
			i = len(out)
			at[r.talk] = i
			out = append(out, protocol.DeviceSession{ID: r.talk, Title: r.text, Started: r.at, Dir: r.dir})
		}
		out[i].Updated = r.at
		return true
	})
	if err != nil {
		return out, err
	}
	// Its own titles are better, but it goes without them too.
	_ = query(ctx, filepath.Join(filepath.Dir(f.path), "conversation_summaries.db"), `SELECT conversation_id,title FROM conversation_summaries WHERE title<>''`, func(scan func(...any) error) error {
		var id, title string
		if err := scan(&id, &title); err != nil {
			return err
		}
		if i, ok := at[id]; ok && !defaultTitle(title) {
			out[i].Title = title
		}
		return nil
	})
	return out, nil
}

// antigravityApp lists what was said in the window of Antigravity. The list there
// has those of the command line as well, with their source.
func antigravityApp(ctx context.Context) (out []protocol.DeviceSession, err error) {
	root := under("", ".gemini", "antigravity")
	listed := map[string]bool{}
	err = query(ctx, filepath.Join(root, "conversation_summaries.db"), `SELECT conversation_id,COALESCE(NULLIF(title,''),preview),CAST(last_modified_time AS TEXT),
 nesting_depth=0 AND parent_conversation_id='' AND source<>'CORTEX_TRAJECTORY_SOURCE_CLI',workspace_uris FROM conversation_summaries`, func(scan func(...any) error) error {
		var s protocol.DeviceSession
		var at, folders string
		var his bool
		if err := scan(&s.ID, &s.Title, &at, &his, &folders); err != nil {
			return err
		}
		listed[s.ID] = true
		if !his || s.Title == "" {
			return nil
		}
		if t, err := time.Parse("2006-01-02 15:04:05.999999999-07:00", at); err == nil && t.Year() > 1970 {
			s.Updated = t
		}
		var open []string
		if json.Unmarshal([]byte(folders), &open) == nil && len(open) > 0 {
			if u, err := url.Parse(open[0]); err == nil && u.Scheme == "file" {
				s.Dir = u.Path
			}
		}
		out = append(out, s)
		return nil
	})
	if err != nil {
		return out, err
	}
	// The files themselves do not tell in plain text who led them.
	unknown := map[string]bool{}
	files, _ := os.ReadDir(filepath.Join(root, "conversations"))
	for _, f := range files {
		if id, kind, _ := strings.Cut(f.Name(), "."); (kind == "db" || kind == "pb") && !listed[id] {
			unknown[id] = true
		}
	}
	if len(unknown) > 0 {
		err = say.Errorf("窗口版有 %d 段对话不在它自己的目录里，看不出标题，没有登记", len(unknown))
	}
	return out, err
}

func opencodeFile() string {
	return under("XDG_DATA_HOME", filepath.Join(".local", "share"), filepath.Join("opencode", "opencode.db"))
}

func opencode(ctx context.Context) (out []protocol.DeviceSession, err error) {
	err = query(ctx, opencodeFile(), `SELECT id,title,time_created,time_updated,directory FROM session WHERE COALESCE(parent_id,'')='' AND time_archived IS NULL`, func(scan func(...any) error) error {
		var s protocol.DeviceSession
		var started, updated int64 // milliseconds
		if err := scan(&s.ID, &s.Title, &started, &updated, &s.Dir); err != nil {
			return err
		}
		s.Started, s.Updated = time.UnixMilli(started), time.UnixMilli(updated)
		if defaultTitle(s.Title) {
			// Keep the original if the message tables are unavailable or empty.
			_ = opencodeWords(ctx, s.ID, true, func(_ bool, _ time.Time, text string) { s.Title = text })
		}
		out = append(out, s)
		return nil
	})
	return out, err
}

// cursor lists the transcripts of Cursor. They have no times and no title. Helpers
// are in a folder of their own below the conversation.
func cursor(ctx context.Context) (out []protocol.DeviceSession, err error) {
	root := under("", ".cursor", "projects")
	if _, e := os.ReadDir(root); e != nil && !errors.Is(e, fs.ErrNotExist) {
		return nil, e
	}
	dirs := map[string]string{}
	for _, form := range []string{"*/agent-transcripts/*/*.jsonl", "*/agent-transcripts/*.jsonl"} {
		paths, _ := filepath.Glob(filepath.Join(root, form))
		for _, path := range paths {
			id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
			if dir := filepath.Base(filepath.Dir(path)); dir != "agent-transcripts" && dir != id {
				continue
			}
			info, e := os.Stat(path)
			first := ""
			if e == nil {
				first, e = cursorAsked(ctx, path)
			}
			if e != nil {
				err = errors.Join(err, e)
			} else if first != "" {
				project, _, _ := strings.Cut(strings.TrimPrefix(path, root+string(filepath.Separator)), string(filepath.Separator))
				dir, known := dirs[project]
				if !known {
					dir = cursorDir(project)
					dirs[project] = dir
				}
				out = append(out, protocol.DeviceSession{ID: id, Title: first, Updated: info.ModTime(), Dir: dir})
			}
		}
	}
	return out, err
}

// cursorDir finds the directory that Cursor named a project after. Whatever is no
// letter or digit became a dash there, so it takes a look at which ones there are.
func cursorDir(project string) string {
	plain := func(s string) string {
		return strings.Trim(strings.Map(func(r rune) rune {
			if r < 128 && (r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
				return r
			}
			return '-'
		}, s), "-")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	if project == plain(home) {
		return home
	}
	var below func(dir, rest string) string
	below = func(dir, rest string) string {
		list, _ := os.ReadDir(dir)
		for _, e := range list {
			name := plain(e.Name())
			if name == "" || !e.IsDir() {
				continue
			}
			if name == rest {
				return filepath.Join(dir, e.Name())
			}
			if left, ok := strings.CutPrefix(rest, name+"-"); ok {
				if found := below(filepath.Join(dir, e.Name()), left); found != "" {
					return found
				}
			}
		}
		return ""
	}
	if rest, ok := strings.CutPrefix(project, plain(home)+"-"); ok {
		return below(home, rest)
	}
	return ""
}

// cursorAsked is the first thing that was asked. Cursor puts it in tags, next to
// what it adds itself.
func cursorAsked(ctx context.Context, path string) (string, error) {
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, 16<<20)
	for lines.Scan() && ctx.Err() == nil {
		if !bytes.Contains(lines.Bytes(), []byte(`"user"`)) {
			continue
		}
		var row cursorRow
		if json.Unmarshal(lines.Bytes(), &row) != nil || row.Role != "user" {
			continue
		}
		if text := spokenText(row.text()); text != "" {
			return text, nil
		}
	}
	return "", cmp.Or(lines.Err(), ctx.Err())
}

// query reads another program's database and never writes to it. A device without
// it has nothing to tell.
func query(ctx context.Context, path, text string, each func(scan func(...any) error) error, args ...any) error {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	open := func(options string) (*sql.DB, *sql.Rows, error) {
		db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String()+"?mode=ro&_pragma=busy_timeout(3000)"+options)
		if err != nil {
			return nil, nil, err
		}
		found, err := db.QueryContext(ctx, text, args...)
		if err != nil {
			_ = db.Close()
		}
		return db, found, err
	}
	db, found, err := open("")
	if err != nil {
		// Left behind by a program that has ended, it lacks a file that reading alone
		// may not make. Nothing is waiting to be written then.
		if info, e := os.Stat(path + "-wal"); e == nil && info.Size() > 0 {
			return err
		}
		if db, found, err = open("&immutable=1"); err != nil {
			return err
		}
	}
	defer func() { _ = db.Close() }()
	defer func() { _ = found.Close() }()
	for found.Next() {
		if err = each(found.Scan); err != nil {
			return err
		}
	}
	return found.Err()
}
