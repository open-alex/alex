package hub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// answered asks something on the phone, lets the device answer with text and
// returns the card that came: its words, its preview and its raw form.
func answered(t *testing.T, text string) (words, preview, raw string) {
	t.Helper()
	h, mac, mock, _ := ownerPhone(t)
	showProcess(t, h, false)
	tellFeishu(t, h, "om_a", "整理一下包的说明")
	mac.answers(mac.dispatched(1), text)
	waitForCondition(t, 5*time.Second, func() bool { return mock.mark("om_a") == "DONE" }, "the answer")
	cards, _ := mock.repliesTo("om_a")
	if len(cards) != 1 {
		t.Fatalf("%d cards", len(cards))
	}
	var reply struct{ Content string }
	var card struct {
		Config struct{ Summary struct{ Content string } }
	}
	if json.Unmarshal([]byte(cards[0]), &reply) != nil || json.Unmarshal([]byte(reply.Content), &card) != nil {
		t.Fatal(cards[0])
	}
	return cardWords(cards[0]), card.Config.Summary.Content, reply.Content
}

func tableOf(n int) string {
	var b strings.Builder
	b.WriteString("| 包 | 说明 |\n| --- | --- |\n")
	for i := range n {
		fmt.Fprintf(&b, "| `pkg%d` | 第 %d 个包负责的事 |\n", i, i)
	}
	return b.String()
}

// A phone has no checkout to follow a relative path in, so the card says what
// the file is called, and where it is.
func TestFeishuNamesAFileItCannotOpen(t *testing.T) {
	words, preview, raw := answered(t, "已完成 [hub.md](Alex/hub.md)，说明见 [`doc.go`](/Users/lin/work/Alex/doc.go) 和 [官网](https://go.dev/doc)。")
	if strings.Contains(raw, "](Alex/") || strings.Contains(raw, "](/Users/") || !strings.Contains(raw, "](https://go.dev/doc)") {
		t.Errorf("links that lead nowhere: %s", raw)
	}
	for _, want := range []string{"hub.md `Alex/hub.md`", "`/Users/lin/work/Alex/doc.go`", "设备「mac」", "查看详情"} {
		if !strings.Contains(words, want) {
			t.Errorf("no %q in %s", want, words)
		}
	}
	if !strings.HasPrefix(preview, "已完成 hub.md，说明见 doc.go 和 官网。 文件在") {
		t.Errorf("the notification reads %q", preview)
	}
	if words, _, _ = answered(t, "已完成，见 [官网](https://go.dev/doc)。"); strings.Contains(words, "设备") {
		t.Errorf("names a device for no reason: %s", words)
	}
}

// What was asked for is not an appendix.
func TestFeishuDoesNotFoldTheAnswerItself(t *testing.T) {
	code := "```go\n" + strings.Repeat("fmt.Println(1)\n", 40) + "```"
	for name, text := range map[string]string{
		"一张表":      "[查看原文件](Alex/packages.md)\n\n# internal 的包\n\n" + tableOf(19),
		"小标题下一张长表": "## internal 的包\n\n" + tableOf(80),
		"一段代码":     "写好了：\n\n" + code,
	} {
		if _, _, raw := answered(t, text); strings.Contains(raw, "collapsible_panel") || strings.Contains(raw, "附录") {
			t.Errorf("%s: folded away: %s", name, raw)
		}
	}
	words, _, raw := answered(t, strings.Repeat("先说结论，这些包可以分成三层，互相只往下依赖。", 15)+"\n\n### internal 的包\n\n"+tableOf(19)+"\n下一步拆开第二层。")
	if !strings.Contains(raw, "collapsible_panel") || strings.Contains(words, "附录") || strings.Count(words, "internal 的包") != 1 {
		t.Errorf("beside the answer it folds under its own heading: %s", words)
	}
}
