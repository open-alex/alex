package history

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// sessionID is what the tools call a conversation. It becomes part of a path.
var sessionID = regexp.MustCompile(`^[0-9A-Za-z][\w-]*$`)

// Words is what both sides said in a conversation that Index lists, from old to
// new, without keys. What the tools did in between is left out. The note tells
// what is missing.
func Words(ctx context.Context, source, id string) (said []protocol.SpokenLine, note string, err error) {
	if !sessionID.MatchString(id) {
		return nil, "", say.Errorf("会话编号无效")
	}
	add := func(mine bool, at time.Time, text string) {
		if text = spokenText(text); text == "" {
			return
		}
		if len(text) > domain.MaxMessageBytes {
			text = strings.Clone(cut(text, domain.MaxMessageBytes)) + "\n\n" + say.T("（这段太长，只导入了开头）")
		}
		said = append(said, protocol.SpokenLine{Mine: mine, At: at, Text: text})
	}
	switch source {
	case "cc", "codex":
		err = recordedWords(ctx, slices.Index(kinds, source), id, add)
	case "agy":
		note, err = antigravityWords(ctx, id, add)
	case "cursor":
		err = cursorWords(ctx, id, add)
	case "opencode":
		err = opencodeWords(ctx, id, false, add)
	default:
		return nil, "", say.Errorf("不认识这个来源")
	}
	switch {
	case ctx.Err() != nil:
		return nil, "", say.Errorf("记录太多，没有在时限内看完")
	case err != nil && !say.Ours(err):
		return nil, "", say.Errorf("记录读不出来")
	case err != nil:
		return nil, "", err
	case len(said) == 0 && source == "codex":
		return nil, "", say.Errorf("找到了记录，但没有可导入的对话正文")
	case len(said) == 0:
		return nil, "", say.Errorf("设备上找不到这段记录了")
	}
	return said, note, nil
}

type speech func(mine bool, at time.Time, text string)

// recordedWords reads Claude Code and Codex. A conversation that was resumed may
// have several files, and one has its beginning again.
func recordedWords(ctx context.Context, source int, id string, add speech) error {
	list, unread := filesUnder(source, sources[source].dir(), time.Time{})
	var mine []file
	byName := func(files []file) {
		for _, f := range files {
			name := strings.TrimSuffix(filepath.Base(f.path), ".jsonl")
			if name == id || strings.HasSuffix(name, "-"+id) {
				mine = append(mine, f)
			}
		}
	}
	byName(list)
	if len(mine) == 0 && kinds[source] == "codex" {
		// A registered conversation may have moved since the scan. Do not
		// include archived conversations in Index or the owner's history.
		archive, missed := filesUnder(source, under("CODEX_HOME", ".codex", "archived_sessions"), time.Time{})
		unread += missed
		byName(archive)
		if len(mine) == 0 { // the name of the file need not tell
			for _, f := range append(list, archive...) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if codexBegins(f.path) == id {
					mine = append(mine, f)
				}
			}
		}
	}
	if len(mine) == 0 {
		if unread > 0 {
			return say.Errorf("有的记录读不出来")
		}
		return say.Errorf("设备上找不到这段记录了")
	}
	slices.SortFunc(mine, func(a, b file) int { return cmp.Compare(a.path, b.path) }) // Codex names them by time
	seen := map[string]bool{}
	var last record
	skipped := 0
	for _, f := range mine {
		err := rows(ctx, f, true, func(_ int, r record) bool {
			his := r.owner || r.unsure
			switch {
			case r.skip:
				skipped++
				return false
			case r.title != "", !his && !r.model, r.id != "" && seen[r.id]:
				return true
			case his && r.text == last.text && r.at.Sub(last.at).Abs() < 5*time.Second: // written down twice
				return true
			}
			seen[r.id] = true
			if his {
				last = r
			}
			add(his, r.at, r.text)
			return true
		})
		if err != nil {
			return err
		}
	}
	if skipped == len(mine) {
		return say.Errorf("这段记录由程序发起，未作为个人对话导入")
	}
	return nil
}

func codexBegins(path string) string {
	in, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = in.Close() }()
	var row json.RawMessage
	if json.NewDecoder(in).Decode(&row) != nil {
		return ""
	}
	r, _ := codexRow(row, true)
	return r.talk
}

// lines decodes one row of a file after the other. The last may be half written.
func lines[T any](ctx context.Context, path string, each func(T)) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	for rd := json.NewDecoder(in); ctx.Err() == nil; {
		var row T
		var odd *json.UnmarshalTypeError
		if err = rd.Decode(&row); errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		} else if err != nil && !errors.As(err, &odd) { // a row of another form is passed over
			return err
		} else if err == nil {
			each(row)
		}
	}
	return ctx.Err()
}

// antigravityWords reads the log that Antigravity keeps next to its database. Where
// there is none, what he typed at its prompt is still known.
func antigravityWords(ctx context.Context, id string, add speech) (string, error) {
	type step struct {
		Type, Content string
		At            time.Time `json:"created_at"`
	}
	for _, app := range []string{"antigravity-cli", "antigravity"} {
		for _, name := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
			err := lines(ctx, filepath.Join(under("", ".gemini", app), "brain", id, ".system_generated", "logs", name), func(s step) {
				switch s.Type {
				case "USER_INPUT":
					add(true, s.At, tagged(s.Content, "USER_REQUEST"))
				case "PLANNER_RESPONSE":
					add(false, s.At, s.Content)
				}
			})
			if !errors.Is(err, fs.ErrNotExist) {
				return "", err
			}
		}
	}
	found := false
	err := rows(ctx, file{path: sources[2].dir(), source: 2}, false, func(_ int, r record) bool {
		if r.talk == id {
			found = true
			add(true, r.at, r.text)
		}
		return true
	})
	if errors.Is(err, fs.ErrNotExist) || err == nil && !found {
		return "", say.Errorf("Antigravity 没有给这条会话留下能读的文字记录")
	}
	return say.T("Antigravity 只留下了你说的话，没有它的回答"), err
}

// tagged is what stands between a pair of tags. Without them it is all of the text,
// unless a program wrote that.
func tagged(text, tag string) string {
	if _, inside, ok := strings.Cut(text, "<"+tag+">"); ok {
		inside, _, _ = strings.Cut(inside, "</"+tag+">")
		return strings.TrimSpace(inside)
	}
	if wrapped(text) {
		return ""
	}
	return strings.TrimSpace(text)
}

func cursorWords(ctx context.Context, id string, add speech) error {
	root := filepath.Join(under("", ".cursor", "projects"), "*", "agent-transcripts")
	for _, form := range []string{filepath.Join(root, id, id+".jsonl"), filepath.Join(root, id+".jsonl")} {
		paths, _ := filepath.Glob(form)
		if len(paths) == 0 {
			continue
		}
		return lines(ctx, paths[0], func(r cursorRow) {
			if r.Role == "user" || r.Role == "assistant" {
				add(r.Role == "user", time.Time{}, r.text())
			}
		})
	}
	return nil
}

func opencodeWords(ctx context.Context, id string, firstUser bool, add speech) error {
	return query(ctx, opencodeFile(), `SELECT json_extract(m.data,'$.role')='user',m.time_created,json_extract(p.data,'$.text') FROM part p JOIN message m ON m.id=p.message_id
 WHERE m.session_id=? AND json_extract(m.data,'$.role') IN ('user','assistant') AND json_extract(p.data,'$.type')='text'
 AND COALESCE(json_extract(p.data,'$.ignored'),0)=0 AND COALESCE(json_extract(p.data,'$.synthetic'),0)=0 AND json_extract(p.data,'$.text')<>'' ORDER BY m.time_created,m.id,p.id`, func(scan func(...any) error) error {
		var his bool
		var at int64 // milliseconds
		var text string
		if err := scan(&his, &at, &text); err != nil {
			return err
		}
		if firstUser {
			if !his || spokenText(text) == "" {
				return nil
			}
			add(true, time.UnixMilli(at), text)
			return io.EOF
		}
		add(his, time.UnixMilli(at), text)
		return nil
	}, id)
}
