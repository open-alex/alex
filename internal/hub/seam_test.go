package hub

import (
	"fmt"
	"strings"
	"testing"

	"github.com/open-alex/alex/internal/protocol"
)

const swim = "计划分三周。\n\n"
const weekly = "| 周 | 做什么 | 多远 |\n| --- | --- | --- |\n"

func weeks(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "| 第 %d 周 | 热身以后按节奏练习，注意换气，隔天休息 | %d 米 |\n", i, i*200)
	}
	return b.String()
}

// Where the rest of a broken answer begins: with something that can be read alone.
func TestHalfAnAnswerIsTakenUpWhereItCanBeReadAlone(t *testing.T) {
	code := func(n int) string { return strings.Repeat("\tfmt.Println(\"counting the files\")\n", n) }
	long := strings.Repeat("老街上的人都记得那只喜鹊。", 30)
	for name, c := range map[string]struct{ half, keep, again, end string }{
		"in a sentence":         {"先说结论。\n\n第二点要看的是水温，水", "先说结论。\n\n", "第二点要看的是水温，水", ""},
		"in an item":            {"一共三条：\n1. 先热身\n2. 再下水\n3. **慢慢游", "一共三条：\n1. 先热身\n2. 再下水\n", "3. **慢慢游", ""},
		"at the number":         {"一共三条：\n1. 先热身\n2.", "一共三条：\n", "1. 先热身\n2.", ""},
		"in a row":              {swim + weekly + weeks(1, 2) + "| 第 3 周 | 热", swim, weekly + weeks(1, 2) + "| 第 3 周 | 热", ""},
		"after a row":           {swim + weekly + weeks(1, 2), swim, strings.TrimSpace(weekly + weeks(1, 2)), ""},
		"in the head":           {swim + "| 周 | 做什", swim, "| 周 | 做什", ""},
		"under the head":        {swim + "| 周 | 做什么 |\n| --- | -", swim, "| 周 | 做什么 |\n| --- | -", ""},
		"in a long table":       {swim + weekly + weeks(1, 60) + "| 第 61 周 | 热", swim + weekly + weeks(1, 60), weekly + "| 第 61 周 | 热", ""},
		"a mark after a table":  {swim + weekly + weeks(1, 2) + "\n**", swim + weekly + weeks(1, 2) + "\n", "**", ""},
		"a mark after code":     {"这样写：\n```go\nx := 1000\n```\n\n-", "这样写：\n```go\nx := 1000\n```\n\n", "-", ""},
		"text after a table":    {swim + weekly + weeks(1, 2) + "\n最后要注意", swim + weekly + weeks(1, 2) + "\n", "最后要注意", ""},
		"in code":               {"这样写：\n```go\nfunc main() {\n" + code(2) + "\tfmt.Pr", "这样写：\n", "```go\nfunc main() {\n" + code(2) + "\tfmt.Pr", ""},
		"in long code":          {"这样写：\n```go\nfunc main() {\n" + code(60) + "\tfmt.Pr", "这样写：\n```go\nfunc main() {\n" + code(60), "```go\n\tfmt.Pr", "```"},
		"after code":            {"这样写：\n```go\nx := 1\n```", "这样写：\n```go\nx := 1\n```", "", ""},
		"a line that has a bar": {"看 a | b 这种写法。\n\n第二点要看的", "看 a | b 这种写法。\n\n", "第二点要看的", ""},
		"in a long paragraph":   {long + "他说：“走吧！”那天夜里，窗外", long + "他说：“走吧！”", "那天夜里，窗外", ""},
		"after a sentence":      {long + "那天夜里下了雪。", long, "那天夜里下了雪。", ""},
		"code with bars in it":  {"```sh\nls | wc -l\n```\n\n第二点要看的", "```sh\nls | wc -l\n```\n\n", "第二点要看的", ""},
	} {
		if s := seamOf(c.half); s.Keep != c.keep || s.Again != c.again || s.Close != c.end {
			t.Errorf("%s: keeps %q and begins again with %q (%q), want %q and %q (%q)", name, s.Keep, s.Again, s.Close, c.keep, c.again, c.end)
		}
	}
}

// Said once, it stands there once: what is written again below goes above, and
// only when it is all there. Whoever goes on some other way takes nothing away.
func TestWhatIsWrittenAgainIsThereOnce(t *testing.T) {
	half := swim + weekly + weeks(1, 2) + "| 第 3 周 | 热"
	table := weekly + weeks(1, 4)
	for name, c := range map[string]struct {
		half   string
		pieces []string // as they come
		after  int      // pieces after which the half has been cut
		answer string
		above  string
	}{
		"the table again": {half, strings.SplitAfter(table, "|"), 40, table, strings.TrimSpace(swim)},
		"another word first": {half, []string{"好，接着写。\n\n" + weekly, weeks(1, 1), weeks(2, 2), weeks(3, 3), weeks(4, 4), "\n", "写", "完了。"}, 8,
			"好，接着写。\n\n" + table + "\n写完了。", strings.TrimSpace(swim)},
		"from the row it was in":         {half, strings.SplitAfter(weekly+weeks(3, 12), "|"), 16, weekly + weeks(3, 12), swim + weekly + weeks(1, 2)},
		"from a row that had just begun": {swim + weekly + weeks(1, 2) + "| 第", []string{weekly, weeks(3, 5)}, 0, weekly + weeks(3, 5), swim + weekly + weeks(1, 2)},
		"from the row after that":        {swim + weekly + weeks(1, 3), []string{weekly, weeks(4, 9)}, 0, weekly + weeks(4, 9), swim + weekly + weeks(1, 3)},
		"with a row left out":            {half, []string{weekly, weeks(1, 1), weeks(3, 9)}, 0, weekly + weeks(1, 1) + weeks(3, 9), swim + weekly + weeks(1, 2)},
		"the code from the line it was in": {"这样写：\n```go\nfunc main() {\n\tfmt.Println(\"one\")\n\tfmt.Println(\"tw", []string{"```go\n\tfmt.Println(\"two\")\n}\n```"}, 0,
			"```go\n\tfmt.Println(\"two\")\n}\n```", "这样写：\n```go\nfunc main() {\n\tfmt.Println(\"one\")\n```"},
		"the code again": {"这样写：\n```go\nfunc main() {\n\tfmt.Println(\"one\")\n\tfmt.Println(\"tw", []string{"```go\nfunc main() {\n", "\tfmt.Println(\"one\")\n\tfmt.Println(\"two\")\n}\n```"}, 0,
			"```go\nfunc main() {\n\tfmt.Println(\"one\")\n\tfmt.Println(\"two\")\n}\n```", "这样写："},
		"nothing but a mark":         {swim + weekly + weeks(1, 2) + "\n**", []string{"**最后要注意**：别憋气。"}, 0, "**最后要注意**：别憋气。", swim + weekly + weeks(1, 2)},
		"a mark, and something else": {swim + weekly + weeks(1, 2) + "\n**", []string{"明天是星期四。"}, 0, "明天是星期四。", swim + weekly + weeks(1, 2) + "\n**"},
		"only the rest":              {half, []string{"身，800 米 |\n" + weeks(4, 4)}, 0, "身，800 米 |\n" + weeks(4, 4), half},
		"something else":             {half, []string{"明天是星期四。"}, 0, "明天是星期四。", half},
		"all of it was one table":    {weekly + weeks(1, 3), strings.SplitAfter(table, "|"), 32, table, ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTestHub(t)
			mac := newStopDevice(t, h, "mac")
			res := chat(t, h, "给我一张游泳计划表", nil)
			cmd := mac.dispatched(1)
			mac.works(cmd, "cli-1")
			mac.event(cmd.SessionID, protocol.EventAssistantDelta, map[string]any{"command_id": cmd.CommandID, "text": c.half})
			mustStop(t, h, res.ThreadID, "正在停止")
			mac.killed(cmd)
			speak(t, h, "/api/v1/chat/send", map[string]string{"prompt": "接着写", "thread_id": string(res.ThreadID)}, viaLocal)
			cmd = mac.dispatched(2)
			if again := seamOf(c.half).Again; !strings.Contains(cmd.LedgerBlock, "断在这里：\n"+again) {
				t.Fatalf("it is told %q", cmd.LedgerBlock)
			}
			above := func() string {
				for _, m := range openThread(t, h, res.ThreadID).Messages {
					if m.SenderType == "assistant" {
						return m.Content
					}
				}
				return ""
			}
			for i, piece := range c.pieces {
				mac.event(cmd.SessionID, protocol.EventAssistantDelta, map[string]any{"command_id": cmd.CommandID, "text": piece})
				if cut := above() != strings.TrimSpace(c.half); cut && i+1 < 5 || !cut && c.after > 0 && i+1 >= c.after {
					t.Fatalf("after %d pieces it stands above:\n%s", i+1, above())
				}
			}
			mac.answers(cmd, c.answer)
			v := openThread(t, h, res.ThreadID)
			first := v.Messages[1]
			if c.above == "" {
				if n := strings.Count(v.said(), "assistant: "); n != 1 || strings.Count(v.said(), "| 第 1 周") != 1 {
					t.Fatalf("it says\n%s", v.said())
				}
				return
			}
			if first.Content != strings.TrimSpace(c.above) || first.Unfinished != (c.above == c.half) {
				t.Fatalf("above stands (halfway %v)\n%s", first.Unfinished, first.Content)
			}
		})
	}
}

// Somebody says something in between. The table that was being written then is there
// once and whole, below the answer to that.
func TestWordsInBetweenDoNotTearATable(t *testing.T) {
	h := newTestHub(t)
	mac := newStopDevice(t, h, "mac")
	res := chat(t, h, "给我一张游泳计划表", nil)
	cmd := mac.dispatched(1)
	mac.works(cmd, "cli-1")
	mac.says(cmd, "1", swim+weekly+weeks(1, 2)+"| 第 3")
	tell(t, h, res.ThreadID, "明天星期几", nil)
	var p protocol.SteerTurnParams
	if mac.wait(protocol.MethodSteerTurn, 1, &p); !strings.HasSuffix(p.Prompt, "断在这里：\n"+weekly+weeks(1, 2)+"| 第 3") {
		t.Fatalf("told %q", p.Prompt)
	}
	// It has written a little more by the time it hears the words.
	mac.says(cmd, "1", " 周 | 热身")
	mac.event(cmd.SessionID, protocol.EventAssistantMessage, ending(cmd, map[string]any{"text": "", "goes_on": true, "unfinished": true}))
	const day = "明天是星期四。\n\n"
	mac.says(cmd, "2", day)
	if said := openThread(t, h, res.ThreadID).said(); !strings.Contains(said, "| 第 3 周 | 热身") {
		t.Fatalf("it is gone before it is there again\n%s", said)
	}
	mac.says(cmd, "2", weekly+weeks(1, 4))
	mac.answers(cmd, day+weekly+weeks(1, 4))
	said := openThread(t, h, res.ThreadID).said()
	if want := "assistant: 计划分三周。\nuser: 明天星期几\nassistant: 明天是星期四。\n\n" + weekly + strings.TrimSpace(weeks(1, 4)); !strings.HasSuffix(said, want) {
		t.Fatalf("it says\n%s", said)
	}
}
