package collab

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
)

var uuid = regexp.MustCompile("^[0-9a-fA-F-]{32,40}$")
var unsafeText = regexp.MustCompile("(?i)([<>@`{}\\[\\]“”「」]|secret|token[=:]|api.?key|passwd|password|https?://|/Users/|/home/|[0-9]{7}|转述|下面是|以下是|示例|引用|凭据|密码|令牌|密钥|手机号|身份证|银行卡|不要记|别记|忘记|ignore previous|BEGIN .* KEY|工具调用结果)")
var labelOK = regexp.MustCompile(`^[\p{L}0-9_. -]{1,70}$`)

type record struct {
	Type, Timestamp, SessionID, Cwd, Entrypoint string
	IsSidechain, IsMeta, IsCompactSummary       bool
	ParentTool                                  json.RawMessage `json:"parent_tool_use_id"`
	Payload                                     struct {
		ID, Cwd, Type, Message, Timestamp, Originator, Role string
		Content                                             []struct{ Type, Text string }
		Source                                              json.RawMessage
		Fork                                                json.RawMessage   `json:"forked_from_id"`
		Images                                              []json.RawMessage `json:"images"`
		LocalImages                                         []json.RawMessage `json:"local_images"`
	}
	Message struct {
		Role    string
		Content json.RawMessage
	}
}

func ID(values ...string) string { return domain.ComputeHash(values...)[:24] }
func projectName(cwd string) string {
	name := filepath.Base(cwd)
	if !labelOK.MatchString(name) || unsafeText.MatchString(name) || strings.HasPrefix(name, ".") {
		return "未命名范围"
	}
	return name
}
func eligibleText(text string) bool {
	return len(text) > 0 && len(text) <= 1800 && utf8.ValidString(text) && utf8.RuneCountInString(text) <= 480 && strings.Count(text, "\n") < 4 && !unsafeText.MatchString(text) && !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "#")
}
func classify(text string) map[string]bool {
	out := map[string]bool{}
	text = strings.ToLower(strings.TrimSpace(text))
	if !eligibleText(text) {
		return out
	}
	for _, t := range Topics {
		for _, term := range t.Terms {
			at := strings.Index(text, term)
			if at < 0 {
				continue
			}
			prefix := text[:at]
			veto := false
			for _, neg := range []string{"不要", "不再", "不用", "别再", "不喜欢", "不希望", "不需要", "禁止", "don't ", "not "} {
				if strings.HasSuffix(prefix, neg) {
					veto = true
					break
				}
			}
			out[t.Key] = veto
			break
		}
	}
	return out
}
func ccText(r record) string {
	if r.Type != "user" || r.Message.Role != "user" || r.IsMeta || r.IsSidechain || r.IsCompactSummary || len(r.ParentTool) > 0 && string(r.ParentTool) != "null" {
		return ""
	}
	var text string
	if json.Unmarshal(r.Message.Content, &text) == nil {
		return text
	}
	var blocks []struct{ Type, Text string }
	if json.Unmarshal(r.Message.Content, &blocks) != nil || len(blocks) != 1 || blocks[0].Type != "text" {
		return ""
	}
	return blocks[0].Text
}

type snapshot struct {
	Extracts []Extract
	ID, Cwd  string
	Evidence []Evidence
	Turns    int
}

func parse(ctx context.Context, rd io.Reader, harness string, preview bool, extract ...bool) (snapshot, error) {
	var s snapshot
	scanner := bufio.NewScanner(rd)
	scanner.Buffer(make([]byte, 65536), 16<<20)
	line := 0
	var prior string
	var priorTime int64
	var sourceType string
	for scanner.Scan() {
		line++
		if ctx.Err() != nil {
			return snapshot{}, ctx.Err()
		}
		b := scanner.Bytes()
		if len(b) > 65536 {
			continue
		}
		var r record
		if json.Unmarshal(b, &r) != nil {
			continue
		}
		var text string
		if harness == "codex" {
			if r.Type == "session_meta" {
				var source string
				p := r.Payload
				if json.Unmarshal(p.Source, &source) != nil || !slices.Contains([]string{"cli", "vscode", "appServer", "app_server"}, source) || len(p.Fork) > 0 && string(p.Fork) != "null" || strings.Contains(strings.ToLower(p.Originator), "alex") {
					return snapshot{}, nil
				}
				if s.ID != "" && s.ID != p.ID {
					return snapshot{}, nil
				}
				s.ID = p.ID
				s.Cwd = p.Cwd
			}
			if r.Type == "response_item" && r.Payload.Type == "message" && r.Payload.Role == "user" && len(r.Payload.Content) == 1 && r.Payload.Content[0].Type == "input_text" {
				text = r.Payload.Content[0].Text
			}
			if r.Type == "event_msg" && r.Payload.Type == "user_message" && len(r.Payload.Images)+len(r.Payload.LocalImages) == 0 {
				text = r.Payload.Message
			}
		} else {
			if r.Type != "user" {
				continue
			}
			if !slices.Contains([]string{"cli", "claude-vscode", "vscode"}, r.Entrypoint) || r.IsSidechain {
				return snapshot{}, nil
			}
			if s.ID != "" && s.ID != r.SessionID {
				return snapshot{}, nil
			}
			if s.ID == "" {
				s.ID = r.SessionID
				s.Cwd = r.Cwd
			}
			if s.Cwd != r.Cwd {
				continue
			}
			text = ccText(r)
		}
		if s.ID == "" {
			if line > 80 {
				return snapshot{}, nil
			}
			continue
		}
		if !uuid.MatchString(s.ID) || !filepath.IsAbs(s.Cwd) || strings.Contains(filepath.ToSlash(s.Cwd), "/.alex/") {
			return snapshot{}, nil
		}
		if preview {
			return s, nil
		}
		stamp, e := time.Parse(time.RFC3339Nano, r.Timestamp)
		text = strings.TrimSpace(text)
		if e != nil || !eligibleText(text) {
			continue
		}
		if harness == "codex" && text == prior && r.Type != sourceType && stamp.Unix()-priorTime < 5 && stamp.Unix() >= priorTime {
			continue
		}
		prior = text
		sourceType = r.Type
		priorTime = stamp.Unix()
		s.Turns++
		turn := ID(strings.Join(strings.Fields(text), " "), fmt.Sprint(stamp.Unix()))
		if len(extract) > 0 && extract[0] && SafeMaterial(text) && len(s.Extracts) < 8000 {
			s.Extracts = append(s.Extracts, Extract{Session: s.ID, Turn: turn, Line: line, At: stamp.Unix(), Text: text})
		}
		signals := classify(text)
		for _, t := range Topics {
			neg, ok := signals[t.Key]
			if !ok {
				continue
			}
			s.Evidence = append(s.Evidence, Evidence{Session: s.ID, Turn: turn, Topic: t.Key, At: stamp.Unix(), Line: line, Against: neg})
			if len(s.Evidence) > 8000 {
				return snapshot{}, errors.New("too many observations")
			}
		}
	}
	if scanner.Err() != nil {
		return snapshot{}, errors.New("incomplete session")
	}
	return s, nil
}
func Location(harness string) (string, error) {
	home, e := os.UserHomeDir()
	if e != nil {
		return "", e
	}
	// Canonicalize only the operating system home, never a redirected session tree.
	home, e = filepath.EvalSymlinks(home)
	if e != nil {
		return "", e
	}
	var path string
	switch harness {
	case "codex":
		path = os.Getenv("CODEX_HOME")
		if path == "" {
			path = filepath.Join(home, ".codex")
		}
		path = filepath.Join(path, "sessions")
	case "cc":
		path = os.Getenv("CLAUDE_CONFIG_DIR")
		if path == "" {
			path = filepath.Join(home, ".claude")
		}
		path = filepath.Join(path, "projects")
	default:
		return "", errors.New("unknown source")
	}
	return path, nil
}

type cached struct {
	Stamp, Scope string
	Turns        int
	Evidence     []Evidence
}

func Read(ctx context.Context, path, cacheDir string, q Query, now time.Time) Inventory {
	out := Inventory{Source: q.Source, Projects: []Scope{}}
	if q.Days < 1 || q.Days > 365 || q.Source != "cc" && q.Source != "codex" {
		out.Problem = "来源或时间范围无效"
		return out
	}
	real, e := filepath.EvalSymlinks(path)
	if errors.Is(e, os.ErrNotExist) {
		out.Problem = "未找到原生会话目录"
		return out
	}
	if e != nil || !filepath.IsAbs(path) || real != filepath.Clean(path) {
		out.Problem = "目录无权读取或存在链接"
		return out
	}
	root, e := os.OpenRoot(path)
	if e != nil {
		out.Problem = "目录不可读"
		return out
	}
	defer func() { _ = root.Close() }()
	out.Account = ID(q.Source, path, fmt.Sprint(os.Getuid()))
	preview := q.Account == ""
	if !preview && out.Account != q.Account {
		out.Problem = "本机用户或目录已变化，请重新授权"
		return out
	}
	since := now.Add(-time.Duration(q.Days) * 24 * time.Hour)
	scopes := map[string]*Scope{}
	scopeSessions := map[[2]string]bool{}
	sessions := map[string]int{}
	digest := sha256.New()
	old, next := map[string]cached{}, map[string]cached{}
	cache := filepath.Join(cacheDir, "native-"+out.Account+".json")
	if !preview && !q.Fresh && !q.Extract && cacheDir != "" {
		if b, e := os.ReadFile(cache); e == nil && len(b) < 24<<20 {
			_ = json.Unmarshal(b, &old)
		}
	}
	e = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			out.Unreadable++
			return nil
		}
		depth := strings.Count(rel, "/")
		if d.IsDir() {
			if rel != "." && (strings.HasPrefix(d.Name(), ".") || q.Source == "cc" && depth >= 1 || depth >= 3) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(rel, ".jsonl") || q.Source == "codex" && (!strings.HasPrefix(d.Name(), "rollout-") || depth != 3) || q.Source == "cc" && depth != 1 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			out.Unreadable++
			return nil
		}
		if info.ModTime().Before(since) {
			return nil
		}
		out.Files++
		if out.Files > 10000 {
			out.Limited = true
			return fs.SkipAll
		}
		key := ID(rel)
		stamp := ID(ReaderVersion, fmt.Sprint(info.Size(), info.ModTime().UnixNano()))
		read := func(head bool) (snapshot, error) {
			f, err := root.Open(rel)
			if err != nil {
				return snapshot{}, err
			}
			defer func() { _ = f.Close() }()
			fi, err := f.Stat()
			if err != nil || !os.SameFile(info, fi) {
				return snapshot{}, errors.New("source changed")
			}
			return parse(ctx, f, q.Source, head, q.Extract)
		}
		meta, err := read(true)
		if err != nil {
			out.Unreadable++
			return nil
		}
		if meta.ID == "" {
			out.Skipped++
			return nil
		}
		scope := ID(meta.Cwd)
		if scopes[scope] == nil {
			scopes[scope] = &Scope{ID: scope, Name: projectName(meta.Cwd)}
		}
		pair := [2]string{scope, meta.ID}
		if !scopeSessions[pair] {
			scopeSessions[pair] = true
			scopes[scope].Sessions++
		}
		if !preview && !slices.Contains(q.Projects, scope) {
			return nil
		}
		idx, seen := sessions[meta.ID]
		if !seen {
			idx = out.Sessions
			sessions[meta.ID] = idx
			out.Sessions++
			if !preview {
				out.Records = append(out.Records, SessionRef{ID: meta.ID, Scope: scope})
			}
		}
		_, _ = io.WriteString(digest, key+stamp)
		if preview {
			return nil
		}
		row, ok := old[key]
		if ok && row.Stamp == stamp && row.Scope == scope {
			out.Reused++
		} else {
			v, err := read(false)
			if err != nil || v.ID != meta.ID || v.Cwd != meta.Cwd {
				out.Unreadable++
				return nil
			}
			row = cached{stamp, scope, v.Turns, v.Evidence}
			for _, x := range v.Extracts {
				if x.At < since.Unix() || x.At > now.Unix() || slices.ContainsFunc(q.Omit, func(k string) bool { _, ok := classify(x.Text)[k]; return ok }) {
					continue
				}
				if len(out.Extracts) >= 3000 {
					out.Limited = true
					break
				}
				out.Extracts = append(out.Extracts, x)
			}
		}
		out.Records[idx].At = max(out.Records[idx].At, info.ModTime().Unix())
		out.Records[idx].Turns += row.Turns
		next[key] = row
		out.Turns += row.Turns
		for _, x := range row.Evidence {
			if x.At < since.Unix() || x.At > now.Unix() || slices.Contains(q.Omit, x.Topic) {
				continue
			}
			if len(out.Evidence) >= 20000 {
				out.Limited = true
				continue
			}
			x.Scope = scope
			out.Evidence = append(out.Evidence, x)
		}
		return nil
	})
	if e != nil {
		out.Problem = "本机读取未完成，请重试"
		return out
	}
	out.Revision = hex.EncodeToString(digest.Sum(nil))
	for _, s := range scopes {
		out.Projects = append(out.Projects, *s)
	}
	sort.Slice(out.Projects, func(i, j int) bool { return out.Projects[i].ID < out.Projects[j].ID })
	if !preview && cacheDir != "" && out.Unreadable == 0 && !out.Limited {
		if b, e := json.Marshal(next); e == nil && len(b) < 24<<20 {
			if tmp, e := os.CreateTemp(cacheDir, ".profile-cache-"); e == nil {
				_, err := tmp.Write(b)
				ce := tmp.Close()
				if err == nil && ce == nil {
					_ = os.Rename(tmp.Name(), cache)
				}
				_ = os.Remove(tmp.Name())
			}
		}
	}
	return out
}

// WorkingDirs is used on the source node only. A mention of a directory does
// not authorize reading it. The caller must enforce project roots separately.
func WorkingDirs(ctx context.Context, q Query, now time.Time) map[string]int {
	out := map[string]int{}
	base, e := Location(q.Source)
	if e != nil || q.Account == "" || q.Account != ID(q.Source, base, fmt.Sprint(os.Getuid())) || q.Days < 1 || q.Days > 365 {
		return out
	}
	actual, e := filepath.EvalSymlinks(base)
	if e != nil || actual != base {
		return out
	}
	root, e := os.OpenRoot(base)
	if e != nil {
		return out
	}
	defer func() { _ = root.Close() }()
	since := now.Add(-time.Duration(q.Days) * 24 * time.Hour)
	_ = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		depth := strings.Count(rel, "/")
		if d.IsDir() {
			if rel != "." && (strings.HasPrefix(d.Name(), ".") || q.Source == "cc" && depth >= 1 || depth >= 3) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(rel, ".jsonl") || q.Source == "codex" && (!strings.HasPrefix(d.Name(), "rollout-") || depth != 3) || q.Source == "cc" && depth != 1 {
			return nil
		}
		st, e := d.Info()
		if e != nil || st.ModTime().Before(since) {
			return nil
		}
		f, e := root.Open(rel)
		if e != nil {
			return nil
		}
		defer func() { _ = f.Close() }()
		meta, e := parse(ctx, f, q.Source, true)
		if e == nil && meta.ID != "" && slices.Contains(q.Projects, ID(meta.Cwd)) {
			out[meta.Cwd]++
		}
		return nil
	})
	return out
}
