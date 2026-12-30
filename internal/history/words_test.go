package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

func spoken(lines []protocol.SpokenLine) string {
	var out []string
	for _, l := range lines {
		who := "它："
		if l.Mine {
			who = "我："
		}
		out = append(out, who+l.Text)
	}
	return strings.Join(out, "|")
}

// Whatever the tool, what comes out is what the two of them said, in order. What a
// program put in between, helpers and other conversations stay out, and so do keys.
func TestWordsOfEveryTool(t *testing.T) {
	claude, codex := home(t)
	t.Setenv("XDG_DATA_HOME", "")
	dir := os.Getenv("HOME")
	text := func(kind, text string) []any { return []any{map[string]any{"type": kind, "text": text}} }

	write(t, filepath.Join(claude, "shop", "c1.jsonl"), typed("c1", "u1", "修一下结算页", noon),
		map[string]any{"type": "assistant", "uuid": "a1", "sessionId": "c1", "timestamp": noon, "message": map[string]any{"role": "assistant", "content": append(text("text", "改好了。"), map[string]any{"type": "tool_use", "name": "Bash"})}},
		but(typed("c1", "u2", "压缩摘要", noon), map[string]any{"isCompactSummary": true}),
		typed("c1", "u3", "<command-name>/compact</command-name>", noon))

	answer := func(id, words string) map[string]any {
		return map[string]any{"type": "response_item", "timestamp": noon, "payload": map[string]any{"type": "message", "role": "assistant", "id": id, "content": text("output_text", words)}}
	}
	write(t, filepath.Join(codex, "rollout-1-x1.jsonl"), meta("x1", nil), asked("m0", "<environment_context>\n</environment_context>", "", noon), asked("m1", "看看慢查询 password: hunter2secret", "user", noon),
		map[string]any{"type": "event_msg", "timestamp": noon, "payload": map[string]any{"type": "user_message", "message": "看看慢查询 password: hunter2secret"}}, answer("m2", "缺一个索引，提交 0123456789abcdef0123456789abcdef01234567。"))
	write(t, filepath.Join(codex, "rollout-2-x1.jsonl"), meta("x1", nil), asked("m1", "看看慢查询 password: hunter2secret", "user", noon), asked("m3", "加上", "user", noon))
	write(t, filepath.Join(codex, "other.jsonl"), meta("x2", nil), asked("m4", "另一条", "user", noon))

	step := func(kind, content string) map[string]any {
		return map[string]any{"type": kind, "content": content, "created_at": noon, "step_index": 1}
	}
	write(t, filepath.Join(dir, ".gemini", "antigravity", "brain", "g1", ".system_generated", "logs", "transcript_full.jsonl"),
		step("USER_INPUT", "<USER_REQUEST>\n画一张图\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nx\n</ADDITIONAL_METADATA>"), step("GENERIC", "工具输出"), step("PLANNER_RESPONSE", "画好了"), step("SYSTEM_MESSAGE", "系统"))
	write(t, filepath.Join(dir, ".gemini", "antigravity-cli", "history.jsonl"), map[string]any{"display": "只有这句", "timestamp": noon.UnixMilli(), "conversationId": "g2"})

	said := func(role, words string) map[string]any {
		return map[string]any{"role": role, "message": map[string]any{"content": text("text", words)}}
	}
	path := filepath.Join(dir, ".cursor", "projects", "work", "agent-transcripts", "k1", "k1.jsonl")
	write(t, path, said("user", "<user_info>mac</user_info>"), said("user", "<user_query>\n对齐按钮\n</user_query>"), map[string]any{"role": 5}, said("assistant", "对齐了"))
	half, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = half.WriteString(`{"role":"assistant","mess`); err != nil { // it is writing right now
		t.Fatal(err)
	}
	_ = half.Close()

	database(t, filepath.Join(dir, ".local", "share", "opencode", "opencode.db"), `CREATE TABLE message(id TEXT,session_id TEXT,time_created INTEGER,data TEXT)`, `CREATE TABLE part(id TEXT,message_id TEXT,session_id TEXT,time_created INTEGER,data TEXT)`,
		`INSERT INTO message VALUES('m1','ses_A',1,'{"role":"user"}'),('m2','ses_A',2,'{"role":"assistant"}'),('m3','ses_B',3,'{"role":"user"}')`,
		`INSERT INTO part VALUES('p3','m2','ses_A',2,'{"type":"text","text":"好了"}'),('p2','m1','ses_A',1,'{"type":"text","text":"文件内容","synthetic":true}'),('p1','m1','ses_A',1,'{"type":"text","text":"试试"}'),('p4','m2','ses_A',2,'{"type":"tool"}'),('p5','m3','ses_B',3,'{"type":"text","text":"别的"}')`)

	for of, want := range map[string]string{
		"cc/c1":          "我：修一下结算页|它：改好了。",
		"codex/x1":       "我：看看慢查询 password: [REDACTED]|它：缺一个索引，提交 0123456789abcdef0123456789abcdef01234567。|我：加上",
		"codex/x2":       "我：另一条",
		"agy/g1":         "我：画一张图|它：画好了",
		"agy/g2":         "我：只有这句",
		"cursor/k1":      "我：对齐按钮|它：对齐了",
		"opencode/ses_A": "我：试试|它：好了",
	} {
		source, id, _ := strings.Cut(of, "/")
		lines, note, err := Words(t.Context(), source, id)
		if err != nil || spoken(lines) != want || (note != "") != (of == "agy/g2") {
			t.Errorf("%s: %q %q %v", of, spoken(lines), note, err)
		}
	}
	for _, of := range []string{"cc/gone", "codex/gone", "agy/gone", "cursor/gone", "opencode/gone", "cursor/../k1", "cursor/*", "word/c1"} {
		source, id, _ := strings.Cut(of, "/")
		if lines, _, err := Words(t.Context(), source, id); err == nil {
			t.Errorf("%s: %v", of, lines)
		}
	}
}
