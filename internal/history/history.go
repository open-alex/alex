// Package history finds what the owner typed into the coding tools on this
// device. Each tool keeps its records in its own format. Here they become one
// list by time, and which tool a sentence came from is not told to anybody.
package history

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxRow  = 1 << 20  // a longer row is a tool result or a pasted file
	maxShot = 32 << 20 // unless it is his own, with pictures in it
	maxKept = 4000     // bytes of one sentence; Around has the rest
	maxSaid = 20000
	alike   = 30 // characters with which several conversations begin
	several = 3
)

// Said is one thing the owner typed.
type Said struct {
	At     time.Time
	Text   string
	Talk   int // number of the conversation, from 1
	Dir    string
	talk   string
	path   string
	row    int
	source int
}

// Found is what a device has. Lines go from old to new.
type Found struct {
	Lines  []Said
	Talks  int
	Unsure int         // rows that do not say who wrote them
	Unread int         // conversations that could not be read
	From   time.Time   // with a limit reached, what is older was not looked at
	made   map[int]int // conversations begun with a form, and how many share it
}

// record is one row in the terms that all tools share.
type record struct {
	id, talk, dir, text string
	at                  time.Time
	owner, unsure, skip bool // skip: nothing in this file was typed by a person
	model               bool
	title               string // the row does nothing but name the conversation
	named               bool   // by the owner
}

type source struct {
	dir   func() string
	deep  bool // files are in folders by day
	one   bool // one file has the sentences of all conversations
	parse func(row []byte, all bool) (record, bool)
}

var sources = []source{
	{dir: func() string { return under("CLAUDE_CONFIG_DIR", ".claude", "projects") }, parse: claudeRow},
	{dir: func() string { return under("CODEX_HOME", ".codex", "sessions") }, deep: true, parse: codexRow},
	{dir: func() string { return under("", ".gemini", filepath.Join("antigravity-cli", "history.jsonl")) }, one: true, parse: agyRow},
}

func under(variable, folder, name string) string {
	if dir := os.Getenv(variable); dir != "" {
		return filepath.Join(dir, name)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, folder, name)
}

type file struct {
	path    string
	source  int
	changed time.Time
}

// files lists the conversations that changed since then, the latest first. The
// helpers of a conversation have folders of their own below it.
func files(since time.Time) (list []file, unread int) {
	for i, s := range sources {
		found, missed := filesUnder(i, s.dir(), since)
		list = append(list, found...)
		unread += missed
	}
	slices.SortFunc(list, func(a, b file) int { return b.changed.Compare(a.changed) })
	return list, unread
}

func filesUnder(i int, root string, since time.Time) (list []file, unread int) {
	s := sources[i]
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if s.one {
		if info, err := os.Stat(root); err == nil && info.Mode().IsRegular() && !info.ModTime().Before(since) {
			list = append(list, file{root, i, info.ModTime()})
		}
		return list, unread
	}
	_ = filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, path)
		switch {
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			unread++
			return fs.SkipDir
		case err != nil:
			return fs.SkipDir
		case e.IsDir() && !s.deep && strings.Count(rel, string(filepath.Separator)) > 0:
			return fs.SkipDir
		case e.IsDir() || !e.Type().IsRegular():
			return nil
		}
		if _, ok := RecordName(path); !ok || repeated(path) {
			return nil
		}
		if info, err := e.Info(); err == nil && !info.ModTime().Before(since) {
			list = append(list, file{path, i, info.ModTime()})
		}
		return nil
	})
	return list, unread
}

// Read goes through the latest conversations first until ctx ends.
func Read(ctx context.Context, since time.Time) Found {
	list, unread := files(since)
	out := Found{Unread: unread}
	type result struct {
		said   []Said
		ids    []string
		unsure int
		err    error
	}
	results := make([]result, len(list))
	reached := make([]bool, len(list))
	var next sync.Mutex
	at := 0
	var wg sync.WaitGroup
	for range min(8, runtime.NumCPU()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				next.Lock()
				i := at
				at++
				next.Unlock()
				if i >= len(list) || ctx.Err() != nil {
					return
				}
				r := &results[i]
				f := list[i]
				last := Said{}
				r.err = rows(ctx, f, false, func(n int, rec record) bool {
					switch {
					case rec.skip:
						r.said, r.ids, r.unsure = nil, nil, 0
						return false
					case rec.at.Before(since):
						return true
					case rec.unsure:
						r.unsure++
						return true
					case !rec.owner, rec.text == last.Text && rec.at.Sub(last.At).Abs() < 5*time.Second: // written down twice
						return true
					}
					last = Said{At: rec.at, Text: rec.text}
					text := Mask(cut(rec.text, maxKept+200)) // a long paste takes a while
					if len(text) > maxKept {
						text = strings.Clone(cut(text, maxKept)) + "…"
					}
					r.said = append(r.said, Said{At: rec.at, Text: text, Dir: rec.dir, talk: rec.talk, path: f.path, row: n, source: f.source})
					r.ids = append(r.ids, rec.id)
					return true
				})
				reached[i] = ctx.Err() == nil
			}
		}()
	}
	wg.Wait()
	if i := slices.Index(reached, false); i >= 0 {
		out.From = list[i].changed
	}
	// A conversation that was branched off or continued has its beginning again.
	seen := map[string]bool{}
	for i, r := range results {
		if r.err != nil && reached[i] {
			out.Unread++
		}
		out.Unsure += r.unsure
		for k, s := range r.said {
			same := s.Text + "\x00" + s.At.UTC().Format(time.RFC3339)
			if s.At.Before(out.From) || seen[same] || r.ids[k] != "" && seen[r.ids[k]] {
				continue
			}
			seen[same], seen[r.ids[k]] = true, true
			out.Lines = append(out.Lines, s)
		}
	}
	slices.SortStableFunc(out.Lines, func(a, b Said) int { return a.At.Compare(b.At) })
	if n := len(out.Lines) - maxSaid; n > 0 {
		out.Lines = out.Lines[n:]
		out.From = out.Lines[0].At
	}
	numbers := map[string]int{}
	for i := range out.Lines {
		s := &out.Lines[i]
		if numbers[s.talk] == 0 {
			numbers[s.talk] = len(numbers) + 1
		}
		s.Talk = numbers[s.talk]
	}
	out.Talks = len(numbers)
	out.made = forms(out.Lines)
	return out
}

// forms finds the conversations that begin with the same words as several others.
// A person does not type a long opening again and again. An agent that hands out
// work does, and so does a schedule.
func forms(lines []Said) map[int]int {
	begun, by := map[int]bool{}, map[string][]int{}
	for _, s := range lines {
		if begun[s.Talk] {
			continue
		}
		begun[s.Talk] = true
		if r := []rune(strings.Join(strings.Fields(s.Text), " ")); len(r) >= alike {
			by[string(r[:alike])] = append(by[string(r[:alike])], s.Talk)
		}
	}
	made := map[int]int{}
	for _, talks := range by {
		for _, talk := range talks {
			if len(talks) >= several {
				made[talk] = len(talks)
			}
		}
	}
	return made
}

// Dirs counts the conversations in each directory. What was said in them is not
// looked at.
func Dirs(ctx context.Context, since time.Time) map[string]int {
	out := map[string]int{}
	list, _ := files(since)
	for _, f := range list {
		if ctx.Err() != nil {
			break
		}
		if sources[f.source].one {
			continue
		}
		_ = rows(ctx, f, false, func(_ int, r record) bool {
			if r.title != "" {
				return true
			}
			if !r.skip && r.dir != "" {
				out[r.dir]++
			}
			return false
		})
	}
	return out
}

func cut(s string, n int) string {
	for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:min(n, len(s))]
}

// rows goes through a file without ever holding more of it than one row.
func rows(ctx context.Context, f file, all bool, each func(int, record) bool) error {
	in, err := OpenRecord(f.path)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	var talk, dir string
	rd := bufio.NewReaderSize(in, 256<<10)
	var long []byte
	for n := 1; ctx.Err() == nil; n++ {
		row, err := rd.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			long = append(long[:0], row...)
			most := maxRow
			if (bytes.Contains(long, []byte(`"role":"user"`)) || bytes.Contains(long, []byte(`"user_message"`))) && !bytes.Contains(long, []byte(`"tool_use_id"`)) {
				most = maxShot
			}
			for errors.Is(err, bufio.ErrBufferFull) {
				if row, err = rd.ReadSlice('\n'); len(long) <= most {
					long = append(long, row...)
				}
			}
			if row = long; len(long) > most {
				row = nil
			}
		}
		rec, ok := sources[f.source].parse(bytes.TrimSpace(row), all)
		// A conversation that was branched off has the first row of the other one too.
		if ok && (!rec.skip || talk == "") {
			if !sources[f.source].one {
				talk, dir = cmp.Or(talk, rec.talk), cmp.Or(rec.dir, dir)
				rec.talk, rec.dir = cmp.Or(talk, f.path), dir
			}
			if (rec.skip || rec.text != "" || rec.unsure || rec.title != "") && !each(n, rec) {
				return nil
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}
