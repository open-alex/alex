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

func TestCursorKeepsOnlySpokenText(t *testing.T) {
	home(t)
	t.Setenv("XDG_DATA_HOME", "")
	path := filepath.Join(os.Getenv("HOME"), ".cursor", "projects", "work", "agent-transcripts", "k.jsonl")
	put(t, path, `{"role":"user","message":{"content":"<user_query>[REDACTED]</user_query>"}}
{"role":"user","message":{"content":"<user_query>请解释这段英文</user_query>"}}
{"role":"assistant","isThinking":true,"message":{"content":[{"type":"text","text":"推理一"}]}}
{"role":"assistant","message":{"type":"thinking","content":"推理二"}}
{"role":"assistant","message":{"channel":"analysis","content":"思路"}}
{"role":"assistant","message":{"content":[{"type":"text","thinking":true,"text":"思路"}]}}
{"role":"assistant","message":{"content":[{"type":"thinking","text":"推理三"},{"type":"text","isThinking":true,"text":"推理四"},{"type":"text","text":"**Evaluating options**\nI need to check."}]}}
`)
	if s := indexed(t, Index(t.Context()))["cursor/k"]; s.Title != "请解释这段英文" {
		t.Errorf("title = %q", s.Title)
	}
	lines, _, err := Words(t.Context(), "cursor", "k")
	if err != nil || spoken(lines) != "我：请解释这段英文|它：**Evaluating options**\nI need to check." {
		t.Errorf("%q, %v", spoken(lines), err)
	}
}

func TestMachineMessagesAndDefaultTitle(t *testing.T) {
	_, codex := home(t)
	t.Setenv("XDG_DATA_HOME", "")
	write(t, filepath.Join(codex, "rollout-x.jsonl"), meta("x", nil),
		asked("a", "[REDACTED]", "user", noon), asked("b", "sk-abcdefghijklmnop1234", "user", noon),
		asked("c", "解释一下 [REDACTED]", "user", noon),
		map[string]any{"type": "response_item", "payload": map[string]any{"role": "assistant", "type": "message", "content": []any{map[string]any{"type": "output_text", "text": `::browser-complete{title="Checked the page"}`}}}},
		asked("d", `::browser-complete{title="Checked"} 这是什么意思？`, "user", noon),
		asked("e", "[BACKGROUND TASK COMPLETED]\n这句提示为什么出现？", "user", noon))
	write(t, filepath.Join(os.Getenv("HOME"), ".codex", "session_index.jsonl"),
		map[string]any{"id": "x", "thread_name": "New session - 2026-12-20T12:00:00Z"})
	const notice = "[BACKGROUND TASK COMPLETED] Task \"Read docs\" finished in 5s. Use background_output with task_id=\"bg_123\" to get results."
	database(t, opencodeFile(),
		`CREATE TABLE session(id TEXT,parent_id TEXT,title TEXT,time_created INTEGER,time_updated INTEGER,time_archived INTEGER,directory TEXT)`,
		`CREATE TABLE message(id TEXT,session_id TEXT,time_created INTEGER,data TEXT)`,
		`CREATE TABLE part(id TEXT,message_id TEXT,data TEXT)`,
		`INSERT INTO session VALUES ('one',NULL,'New session - 2026-12-20T12:00:00.000Z',1,2,NULL,''), ('two',NULL,'New session - planning',1,2,NULL,'')`,
		`INSERT INTO message VALUES ('u','one',1,'{"role":"user"}'),('a','one',2,'{"role":"assistant"}')`,
		`INSERT INTO part VALUES ('1','u','{"type":"text","synthetic":true,"text":"文件"}'),('2','u',json_object('type','text','text','`+notice+`')),
		 ('2b','u','{"type":"text","ignored":true,"text":"忽略"}'),('3','u','{"type":"text","text":"<system-reminder>通知</system-reminder>"}'),('4','u','{"type":"text","text":"检查目录"}'),
		 ('5','a','{"type":"text","text":"[REDACTED]"}'),('6','a','{"type":"text","text":"检查完成"}')`)
	got := indexed(t, Index(t.Context()))
	for id, title := range map[string]string{"opencode/one": "检查目录", "opencode/two": "New session - planning", "codex/x": "解释一下 [REDACTED]"} {
		if got[id].Title != title {
			t.Errorf("%s title = %q", id, got[id].Title)
		}
	}
	for of, want := range map[string]string{
		"opencode/one": "我：检查目录|它：检查完成",
		"codex/x":      "我：解释一下 [REDACTED]|我：::browser-complete{title=\"Checked\"} 这是什么意思？|我：[BACKGROUND TASK COMPLETED]\n这句提示为什么出现？",
	} {
		source, id, _ := strings.Cut(of, "/")
		lines, _, err := Words(t.Context(), source, id)
		if err != nil || spoken(lines) != want {
			t.Errorf("%s: %q, %v", of, spoken(lines), err)
		}
	}
}

func TestCodexRecordMovedOrEmpty(t *testing.T) {
	_, codex := home(t)
	t.Setenv("XDG_DATA_HOME", "")
	archive := filepath.Join(os.Getenv("HOME"), ".codex", "archived_sessions")
	write(t, filepath.Join(archive, "rollout-arch.jsonl"), meta("arch", nil), asked("a", "归档前", "user", noon))
	write(t, filepath.Join(archive, "old.jsonl"), meta("other", nil), asked("b", "旧文件名", "user", noon))
	write(t, filepath.Join(codex, "rollout-empty.jsonl"), meta("empty", nil), asked("c", "工具", "harness", noon))
	write(t, filepath.Join(codex, "rollout-skip.jsonl"), meta("skip", map[string]any{"thread_source": "subagent"}), asked("d", "子任务", "user", noon))
	if got := Index(t.Context()); len(got.Sessions) != 0 {
		t.Errorf("unexpected listing: %+v", got)
	}
	for id, want := range map[string]string{"arch": "我：归档前", "other": "我：旧文件名"} {
		lines, _, err := Words(t.Context(), "codex", id)
		if err != nil || spoken(lines) != want {
			t.Errorf("%s: %q, %v", id, spoken(lines), err)
		}
	}
	for id, why := range map[string]string{"empty": "没有可导入的对话正文", "skip": "程序发起", "gone": "找不到"} {
		lines, _, err := Words(t.Context(), "codex", id)
		if len(lines) != 0 || err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %q, %v", id, spoken(lines), err)
		}
	}
}
