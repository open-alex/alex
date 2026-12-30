package history

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

func database(t *testing.T, path string, statements ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, s := range statements {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
}

func indexed(t *testing.T, found protocol.DeviceSessions) map[string]protocol.DeviceSession {
	t.Helper()
	out := map[string]protocol.DeviceSession{}
	for _, s := range found.Sessions {
		if _, twice := out[s.Source+"/"+s.ID]; twice {
			t.Fatalf("%s is there twice", s.ID)
		}
		out[s.Source+"/"+s.ID] = s
	}
	return out
}

// Every tool keeps its conversations in its own way. All that comes out is which
// ones the owner led, what they are called and when they were.
func TestIndexOfWhatHeLedHimself(t *testing.T) {
	claude, codex := home(t)
	t.Setenv("XDG_DATA_HOME", "")
	dir := os.Getenv("HOME")

	write(t, filepath.Join(claude, "shop", "c1.jsonl"), typed("c1", "u1", "修一下结算页", noon),
		map[string]any{"type": "custom-title", "customTitle": "结算页", "sessionId": "c1"}, map[string]any{"type": "ai-title", "aiTitle": "Fix checkout", "sessionId": "c1"})
	write(t, filepath.Join(claude, "shop", "c2.jsonl"), typed("c1", "u1", "修一下结算页", noon), typed("c2", "u2", "换个做法", noon)) // branched off
	write(t, filepath.Join(claude, "shop", "robot.jsonl"), but(typed("robot", "u3", "nightly", noon), map[string]any{"entrypoint": "sdk-cli", "promptSource": "sdk"}))
	write(t, filepath.Join(claude, "shop", "c1", "subagents", "help.jsonl"), typed("help", "u4", "helper", noon))

	write(t, filepath.Join(codex, "a.jsonl"), meta("x1", nil), asked("m1", "把接口文档补上 password hunter2secret", "user", noon))
	write(t, filepath.Join(codex, "b.jsonl"), meta("x2", nil), asked("m2", "看看慢查询", "user", noon))
	write(t, filepath.Join(codex, "c.jsonl"), meta("x3", map[string]any{"originator": "alex"}), asked("m3", "Alex 派的", "user", noon))
	write(t, filepath.Join(codex, "d.jsonl"), meta("x4", map[string]any{"source": map[string]any{"subagent": "review"}}), asked("m4", "review", "user", noon))
	write(t, filepath.Join(codex, "e.jsonl"), meta("x5", nil))
	write(t, filepath.Join(dir, ".codex", "archived_sessions", "f.jsonl"), meta("x6", nil), asked("m6", "归档了的", "user", noon))
	write(t, filepath.Join(dir, ".codex", "session_index.jsonl"), map[string]any{"id": "x2", "thread_name": "旧名"}, map[string]any{"id": "x2", "thread_name": "慢查询排查"})

	line := func(id, text string) map[string]any {
		return map[string]any{"display": text, "timestamp": noon.UnixMilli(), "workspace": "/work", "conversationId": id}
	}
	write(t, filepath.Join(dir, ".gemini", "antigravity-cli", "history.jsonl"), line("g1", "画一张图"), line("g1", "再大一点"), line("", "哪一段不知道"))
	const summaries = `CREATE TABLE conversation_summaries(conversation_id TEXT,title TEXT,last_modified_time DATETIME,source TEXT,parent_conversation_id TEXT,nesting_depth INTEGER)`
	database(t, filepath.Join(dir, ".gemini", "antigravity-cli", "conversation_summaries.db"), summaries, `INSERT INTO conversation_summaries VALUES('g1','Draw a chart','','','',0),('g2','a program','','','',0)`)
	database(t, filepath.Join(dir, ".gemini", "antigravity", "conversation_summaries.db"), summaries,
		`INSERT INTO conversation_summaries VALUES('w1','Window talk','2026-12-20 12:00:00.5+00:00','','',0),('g2','a program','2026-12-20 12:00:00+00:00','CORTEX_TRAJECTORY_SOURCE_CLI','',0),('w2','helper','2026-12-20 12:00:00+00:00','','w1',1)`)

	transcripts := filepath.Join(dir, ".cursor", "projects", "work-app", "agent-transcripts")
	said := func(text string) map[string]any {
		return map[string]any{"role": "user", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}}
	}
	write(t, filepath.Join(transcripts, "k1", "k1.jsonl"), said("<user_info>mac</user_info>"), said("<timestamp>today</timestamp>\n<user_query>\n"+strings.Repeat("很长的一句", 40)+"\n</user_query>"))
	write(t, filepath.Join(transcripts, "k1", "subagents", "k2.jsonl"), said("helper"))

	database(t, filepath.Join(dir, ".local", "share", "opencode", "opencode.db"), `CREATE TABLE session(id TEXT,parent_id TEXT,title TEXT,time_created INTEGER,time_updated INTEGER,time_archived INTEGER)`,
		`INSERT INTO session VALUES('ses_A',NULL,'Try it',1766232000000,1766235600000,NULL),('ses_B','ses_A','helper',1,1,NULL),('ses_C',NULL,'old',1,1,5)`)

	found := Index(t.Context())
	got := indexed(t, found)
	for id, title := range map[string]string{"cc/c1": "结算页", "cc/c2": "修一下结算页", "codex/x2": "慢查询排查", "agy/g1": "Draw a chart", "agy/w1": "Window talk", "opencode/ses_A": "Try it"} {
		if s, ok := got[id]; !ok || s.Title != title || s.Updated.IsZero() {
			t.Errorf("%s: %+v", id, s)
		}
	}
	if s := got["codex/x1"]; !strings.HasPrefix(s.Title, "把接口文档补上") || strings.Contains(s.Title, "hunter2secret") || !s.Started.Equal(noon) {
		t.Errorf("%+v", s)
	}
	if s := got["cursor/k1"]; len([]rune(s.Title)) != maxTitle || !strings.HasPrefix(s.Title, "很长的一句") {
		t.Errorf("%+v", s)
	}
	if len(got) != 8 {
		t.Errorf("somebody else's are among them: %v", got)
	}
	for _, s := range found.Sources {
		if s.Problem != "" {
			t.Errorf("%+v", s)
		}
	}
}

// What was not read must not look like something that is gone.
func TestIndexTellsWhatItCouldNotRead(t *testing.T) {
	claude, _ := home(t)
	t.Setenv("XDG_DATA_HOME", "")
	write(t, filepath.Join(claude, "shop", "c1.jsonl"), typed("c1", "u1", "修一下结算页", noon))
	put(t, filepath.Join(os.Getenv("HOME"), ".local", "share", "opencode", "opencode.db"), "this is no database")
	for _, s := range Index(t.Context()).Sources {
		if (s.Problem != "") != (s.Source == "opencode") {
			t.Errorf("%+v", s)
		}
	}
	ctx, stop := context.WithDeadline(t.Context(), time.Now())
	defer stop()
	for _, s := range Index(ctx).Sources {
		if s.Problem == "" {
			t.Errorf("out of time: %+v", s)
		}
	}
}
