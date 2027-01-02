package larkarchive

import (
	"strings"
	"testing"
)

const sampleCard = `{"schema":"2.0","header":{"title":{"tag":"plain_text","content":"发布提醒"},"subtitle":{"tag":"plain_text","content":"第 3 批"}},"body":{"elements":[
 {"tag":"column_set","columns":[{"tag":"column","elements":[{"tag":"markdown","content":"**负责人**"}]},{"tag":"column","elements":[{"tag":"markdown","content":"<at id=ou_1>小周</at>"}]}]},
 {"tag":"div","text":{"tag":"lark_md","content":"<font color='red'>还有 2 项</font>没过\n见 [日志](https://example.com/log) 和 [本地](file:///etc/passwd)"},"fields":[{"text":{"tag":"plain_text","content":"环境 *预发*"}}]},
 {"tag":"hr"},
 {"tag":"table","columns":[{"name":"a","display_name":"用例"},{"name":"b"}],"rows":[{"a":"登录","b":3},{"b":"x|y"}]},
 {"tag":"img","img_key":"img_v3_secret","alt":{"tag":"plain_text","content":"曲线"}},
 {"tag":"markdown","content":"![监控](https://tracker.example.com/a.png)"},
 {"tag":"action","actions":[{"tag":"button","text":{"tag":"plain_text","content":"同意"},"value":{"id":"v1"}},{"tag":"button","text":{"tag":"plain_text","content":"详情"},"behaviors":[{"type":"open_url","default_url":"https://example.com/d"}]}]}
]}}`

func TestACardIsReadAsWords(t *testing.T) {
	got := Readable("[卡片] 发布提醒 "+sampleCard, nil)
	if got.Kind != "card" || got.Cut {
		t.Fatal(got)
	}
	for _, want := range []string{"**发布提醒**", "第 3 批", "**负责人** · @小周", "还有 2 项没过", "[日志](https://example.com/log) 和 本地", `环境 \*预发\*`, "---", "| 用例 | b |", `| 登录 | 3 |`, `x\|y`, "曲线", "［图片：监控］", "「同意」  [详情](https://example.com/d)"} {
		if !strings.Contains(got.Text, want) {
			t.Errorf("no %q in\n%s", want, got.Text)
		}
	}
	for _, not := range []string{"{", "tag", "img_v3", "tracker", "file:", "<font", "ou_1"} {
		if strings.Contains(got.Text, not) {
			t.Errorf("%q is left in\n%s", not, got.Text)
		}
	}
	if strings.Count(got.Text, "发布提醒") != 1 {
		t.Error("says its title twice")
	}
	flat := Flat("[卡片] 发布提醒 " + sampleCard)
	if again := Readable(flat, nil); again.Text != got.Text {
		t.Errorf("kept as words it reads otherwise:\n%s\n---\n%s", again.Text, got.Text)
	}
}

// As it comes when Feishu already worked through it.
func TestACardWithPropertiesIsReadToo(t *testing.T) {
	got := Readable(`[卡片] {"body":{"tag":"body","property":{"elements":[{"tag":"markdown","property":{"elements":[{"tag":"plain_text","property":{"content":"通过","textStyle":{"attributes":["bold"]}}},{"tag":"br"},{"tag":"link","property":{"content":"报告","url":{"url":"https://example.com/r"}}},{"tag":"list","property":{"items":[{"type":"ul","level":0,"elements":[{"tag":"plain_text","property":{"content":"一"}}]}]}}]}}]}}}`, nil)
	if got.Cut || got.Text != "**通过**  \n[报告](https://example.com/r)  \n- 一" {
		t.Fatalf("%q", got.Text)
	}
}

// Wherever it was cut off, what came before it is read and no JSON is left.
func TestACardThatWasCutOff(t *testing.T) {
	for at := 2; at < len(sampleCard)-1; at++ {
		got := Readable("[卡片] 发布提醒 "+strings.ToValidUTF8(sampleCard[:at], ""), nil)
		if !got.Cut && !strings.HasSuffix(sampleCard[:at], "}") {
			t.Fatalf("says it is whole at %d: %s", at, sampleCard[:at])
		}
		if strings.Contains(got.Text, `"tag`) || strings.Contains(got.Text, `{"`) {
			t.Fatalf("JSON at %d: %s", at, got.Text)
		}
	}
	got := Readable(`[卡片] {"body":{"elements":[{"tag":"markdown","content":"前半句\u4f`, nil)
	if got.Text != "前半句" || !got.Cut {
		t.Fatal(got)
	}
}

func TestOtherMessagesAreReadAsWords(t *testing.T) {
	who := func(id string) string { return map[string]string{"42": "小周"}[id] }
	for in, want := range map[string]Shown{
		"普通的话 *不是* [格式](x)":                                      {Text: "普通的话 *不是* [格式](x)"},
		"[不认识的] {\"a\":1}":                                       {Text: "[不认识的] {\"a\":1}"},
		"[图片] imageKey=img_v3_x (1080x720)":                      {Kind: "image"},
		"[文件] 周报_1.pdf (application/pdf, 2097152字节, key=file_x)": {Kind: "file", Text: `周报\_1.pdf · 2.0 MB`},
		"[语音] 时长3.2s, key=abc":                                   {Kind: "audio", Text: "时长3.2s"},
		"[表情包] stickerId=1 key=x":                                {Kind: "sticker"},
		"[系统消息] type=4 小周 加入群":                                   {Kind: "system", Text: "小周 加入群"},
		"[群分享] 彩排群 (chatId=7)":                                   {Kind: "group", Text: "彩排群"},
		"[富文本] 标题\n第一行\n第二行":                                     {Kind: "post", Text: "标题  \n第一行  \n第二行"},
		"[卡片]": {Kind: "card"},
		"[卡片] 旧卡片 <openCardContent 300字节>":                       {Kind: "card", Text: "旧卡片"},
		"[卡片] 用法 {\"a\":1}":                                      {Kind: "card", Text: "用法 {\"a\":1}"},
		"[合并转发] 彩排群 共2条:\n  42: 到了\n  43: [图片] imageKey=x (1x1)": {Kind: "forward", Text: "彩排群 共2条:\n\n- **小周**：到了\n- [图片]"},
	} {
		if got := Readable(in, who); got != want {
			t.Errorf("%q\n got %+v\nwant %+v", in, got, want)
		}
	}
}
