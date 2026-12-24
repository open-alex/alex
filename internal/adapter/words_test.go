package adapter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// What a turn says, as it reaches the device: words of one answer are joined,
// "¶" stands between two answers, "[step]" for a tool and "✂" for the owner
// cutting in. The lines are what the real programs print, cut to what counts.
func TestWhatIsSaidStaysApart(t *testing.T) {
	const (
		claudeText  = `{"type":"stream_event","event":{"type":"message_start","message":{"id":"%s"}}}` + "\n" + `{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text"}}}`
		claudeWords = `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"%s"}}}`
		claudeWhole = `{"type":"assistant","message":{"id":"%s","content":[{"type":"text","text":"%s"}]}}`
		codexWords  = `{"method":"item/agentMessage/delta","params":{"itemId":"%s","delta":"%s"}}`
		codexWhole  = `{"method":"item/completed","params":{"item":{"type":"agentMessage","id":"%s","text":"%s"}}}`
		codexUser   = `{"method":"item/started","params":{"item":{"type":"userMessage","id":"%s"}}}`
		codexEnd    = `{"method":"turn/completed","params":{"turn":{"status":"%s"}}}`
		piWords     = `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":%d,"delta":"%s"}}`
		piWhole     = `{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"%s"}]}}`
		agyWords    = `{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"%s"}}`
	)
	line := fmt.Sprintf
	for _, c := range []struct {
		name, harness string
		raw           []string
		want          string
	}{
		{"Codex 先说一句，没用工具，接着回答", "codex", []string{
			line(codexWords, "a", "我按"), line(codexWords, "a", "朝代来讲。"), line(codexWhole, "a", "我按朝代来讲。"),
			line(codexWords, "b", "南京古称金陵。"), line(codexWhole, "b", "南京古称金陵。"), line(codexEnd, "completed"),
		}, "我按朝代来讲。¶南京古称金陵。 message completed"},
		{"Codex 正写着，插了一句", "codex", []string{
			`{"method":"turn/started","params":{"turn":{"id":"tu"}}}`, line(codexUser, "u1"),
			line(codexWords, "a", "东吴在此建都，前"), line(codexUser, "u2"), line(codexWords, "b", "明初定都南京。"), line(codexWhole, "b", "明初定都南京。"), line(codexEnd, "completed"),
		}, "东吴在此建都，前✂unfinished¶明初定都南京。 message completed"},
		{"Codex 说完了，才插一句，没再说什么", "codex", []string{
			`{"method":"turn/started","params":{"turn":{"id":"tu"}}}`,
			line(codexWhole, "a", "南京古称金陵。"), line(codexUser, "u2"), line(codexEnd, "completed"),
		}, "南京古称金陵。✂ completed"},
		{"Claude 说一句，想一想，再回答", "cc", []string{
			line(claudeText, "m1"), line(claudeWords, "我按朝代"), line(claudeWords, "来讲。"), line(claudeWhole, "m1", "我按朝代来讲。"),
			`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"thinking"}}}`,
			`{"type":"stream_event","event":{"type":"content_block_start","index":2,"content_block":{"type":"text"}}}`,
			line(claudeWords, "南京古称金陵。"), line(claudeWhole, "m1", "南京古称金陵。"),
			`{"type":"result","subtype":"success","result":"南京古称金陵。"}`,
		}, "我按朝代来讲。¶南京古称金陵。 message completed"},
		{"Claude 引用资料时一句话分成几块", "cc", []string{
			line(claudeText, "m1"), line(claudeWords, "南京古称"), line(claudeWhole, "m1", "南京古称"),
			`{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"text"}}}`,
			line(claudeWords, "金陵。"), line(claudeWhole, "m1", "金陵。"),
			`{"type":"result","subtype":"success","result":"南京古称金陵。"}`,
		}, "南京古称金陵。 message completed"},
		{"Claude 的帮手说的话不是回答", "cc", []string{
			line(claudeText, "m1"), line(claudeWords, "帮手去查了，"),
			`{"type":"assistant","parent_tool_use_id":"tool-1","message":{"id":"h1","content":[{"type":"text","text":"帮手的报告"}]}}`,
			`{"type":"stream_event","parent_tool_use_id":"tool-1","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"帮手边写边报"}}}`,
			line(claudeWords, "稍等。"), line(claudeWhole, "m1", "帮手去查了，稍等。"),
			`{"type":"assistant","parent_tool_use_id":"tool-1","message":{"id":"h2","content":[{"type":"text","text":"帮手又说"}]}}`,
			`{"type":"result","subtype":"success","result":"帮手去查了，稍等。"}`,
		}, "帮手去查了，稍等。 message completed"},
		{"Claude 写到一半被停下", "cc", []string{
			line(claudeText, "m1"), line(claudeWords, "花了 1500 年"), line(claudeWhole, "m1", "花了 1500 年"),
			`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"","terminal_reason":"aborted_streaming","errors":["Request was aborted."]}`,
		}, "花了 1500 年 error=protocol_error:Request was aborted."},
		{"Claude 没额度了，程序自己说的话", "cc", []string{
			line(claudeText, "m1"), line(claudeWords, "南京古称"), line(claudeWhole, "m1", "南京古称"),
			`{"type":"assistant","message":{"id":"x","model":"<synthetic>","content":[{"type":"text","text":"You have hit your limit"}]}}`,
			`{"type":"result","subtype":"success","is_error":true,"result":"You have hit your limit","api_error_status":429,"terminal_reason":"rate_limit"}`,
		}, "南京古称 error=rate_limit:You have hit your limit"},
		{"Pi 分两次说", "pi", []string{
			line(piWords, 0, "我按朝代"), line(piWords, 0, "来讲。"), line(piWords, 2, "先说东吴。"), line(piWhole, "我按朝代来讲。先说东吴。"),
			line(piWords, 0, "南京古称金陵。"), line(piWhole, "南京古称金陵。"), `{"type":"agent_end"}`,
		}, "我按朝代来讲。¶先说东吴。¶南京古称金陵。 message completed"},
		{"agy 说一句，想一想，再回答，然后没说原因就断了", "agy", []string{
			line(agyWords, "我按朝代"), line(agyWords, "来讲。"), `{"event":"step_update","step_update":{"step_type":"thinking"}}`, line(agyWords, "南京古称"),
			`{"event":"result","result":{"status":"ERROR","response":"我按朝代来讲。南京古称"}}`,
		}, "我按朝代来讲。¶南京古称 error=protocol_error:agy 没说原因就结束了"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "reply.ndjson")
			if err := os.WriteFile(path, []byte(strings.Join(c.raw, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var a protocol.HarnessAdapter
			switch c.harness {
			case "cc":
				a = NewClaudeAdapter(writeReplayScript(t, path), "")
			case "agy":
				a = NewAgyAdapter(writeReplayScript(t, path), "")
			case "pi":
				a = NewPiAdapter(writeReplayScript(t, path), "", PiProviderConfig{}, nil)
			default:
				a = NewCodexAdapter(writeCodexReplay(t, path), "")
			}
			startTurn(t, t.Context(), a, "")
			if got := heard(t, a); got != c.want {
				t.Errorf("heard\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}

// agy names as its answer all that it said, run together. Its sentences stay apart.
func TestAgyAnswersInParagraphs(t *testing.T) {
	const words, step = `{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"%s"}}` + "\n", `{"event":"step_update","step_update":{"step_type":"thinking"}}` + "\n"
	for answer, want := range map[string]string{"先看目录。再看文件。有三个。": "先看目录。\n\n再看文件。\n\n有三个。", "有三个。": "有三个。"} {
		path := filepath.Join(t.TempDir(), "reply.ndjson")
		raw := fmt.Sprintf(words+step+words+step+words+`{"event":"result","result":{"status":"SUCCESS","response":"%s"}}`+"\n", "先看目录。", "再看文件。", "有三个。", answer)
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		a := NewAgyAdapter(writeReplayScript(t, path), "")
		startTurn(t, t.Context(), a, "")
		if got, end := turnEnd(t, a); got != want || end.Kind != "completed" {
			t.Errorf("answered %q and ended with %s, want %q", got, end.Kind, want)
		}
	}
}

// heard notes down what comes until the turn ends.
func heard(t *testing.T, a protocol.HarnessAdapter) string {
	t.Helper()
	var out strings.Builder
	part, said := "", false
	for {
		select {
		case ev := <-a.Events():
			switch {
			case ev.Kind == "delta":
				if said && ev.Part != part {
					out.WriteString("¶")
				}
				part, said = ev.Part, true
				out.WriteString(ev.Text)
			case ev.Kind == "message" && ev.GoesOn:
				out.WriteString("✂")
				if ev.Unfinished {
					out.WriteString("unfinished")
				}
			case ev.Kind == "message", ev.Kind == "completed":
				out.WriteString(" " + ev.Kind)
			case ev.Kind == "error":
				return out.String() + " error=" + string(ev.ErrorClass) + ":" + ev.ErrorMessage
			}
			if ev.Kind == "completed" {
				return out.String()
			}
		case <-time.After(stopLimit):
			t.Fatal("no end after " + out.String())
		}
	}
}
