package adapter

import (
	"context"
	"encoding/json"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

var (
	fakeTalk   = regexp.MustCompile(`(?m)^== 对话 (\d+) · (.*?) · .*$`)
	fakeListed = regexp.MustCompile(`(?m)^#\d+ (\d\d-\d\d) \S+ (.*)$`)
	fakeSaid   = regexp.MustCompile(`(?s)<本人在别的对话里对你说过的话>.*</本人在别的对话里对你说过的话>`)
	fakeReport = regexp.MustCompile(`(?s)<小结 设备="([^"]*)"[^>]*>\n(.*?)\n</小结>`)
	fakeNames  = map[string]*regexp.Regexp{"name": regexp.MustCompile(`叫我([^\s，。；]+?)(?:就行|吧|[\s，。；]|$)`), "alex": regexp.MustCompile(`叫你([^\s，。；]+?)(?:就行|吧|[\s，。；]|$)`)}
)

func wait(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// meet plays the model in the turns that have a single tool: it reads the
// history and reports, or makes a draft of the reports. Every sentence it is
// shown counts as one thing learnt.
func (f *FakeAdapter) meet(ctx context.Context, req protocol.AdapterStartRequest, heard string) string {
	if req.OnlyTool == protocol.HistoryTool {
		text := f.toolText(ctx, req, req.OnlyTool, `{"list":true}`)
		if strings.Contains(heard, "[FAKE:LIST]") {
			return text
		}
		var not []string // it takes whoever calls himself a coordinator for an agent
		for _, talk := range strings.Split(text, "== ")[1:] {
			if m := fakeTalk.FindStringSubmatch("== " + talk); m != nil && strings.Contains(talk, "协调者：") {
				not = append(not, m[1])
			}
		}
		text = f.toolText(ctx, req, req.OnlyTool, `{"page":1,"not":[`+strings.Join(not, ",")+`]}`)
		if strings.Contains(text, "[FAKE:SLOW]") {
			wait(ctx, 20*time.Second)
		}
		var out, talk []string
		for _, row := range strings.Split(text, "\n") {
			if m := fakeTalk.FindStringSubmatch(row); m != nil {
				talk = m
			}
			if m := fakeListed.FindStringSubmatch(row); m != nil && talk != nil && !strings.Contains(row, "[FAKE:") && !strings.Contains(row, "[REDACTED]") {
				out = append(out, "- "+strings.Join([]string{m[2], m[1], talk[2], "对话 " + talk[1]}, "｜"))
			}
		}
		if len(out) == 0 {
			return text
		}
		return strings.Join(out, "\n")
	}
	if strings.Contains(heard, "[FAKE:SLOW DRAFT]") {
		wait(ctx, 6*time.Second)
	}
	type basis struct {
		Quote   string `json:"quote"`
		Date    string `json:"date,omitempty"`
		Device  string `json:"device,omitempty"`
		Project string `json:"project,omitempty"`
	}
	type line struct {
		Section string  `json:"section"`
		Text    string  `json:"text"`
		Stated  bool    `json:"stated,omitempty"`
		Times   int     `json:"times,omitempty"`
		Basis   []basis `json:"basis,omitempty"`
	}
	var lines []*line
	for _, section := range []string{"name", "alex"} {
		if m := fakeNames[section].FindAllStringSubmatch(heard, -1); m != nil {
			last := m[len(m)-1]
			lines = append(lines, &line{Section: section, Text: last[1], Basis: []basis{{Quote: strings.Trim(last[0], "，。； \n")}}})
		}
	}
	known := map[string]*line{}
	for _, report := range fakeReport.FindAllStringSubmatch(req.UserPrompt, -1) {
		for _, row := range strings.Split(report[2], "\n") {
			part := strings.Split(strings.TrimPrefix(row, "- "), "｜")
			if len(part) != 4 {
				continue
			}
			l := known[part[0]]
			if l == nil {
				l = &line{Section: "working", Text: part[0], Stated: true}
				if strings.Contains(part[0], "最近") {
					l.Section = "doing"
				}
				known[part[0]], lines = l, append(lines, l)
			}
			l.Times++
			l.Basis = append(l.Basis, basis{part[0], part[1], report[1], path.Base(part[2])})
		}
	}
	args, _ := json.Marshal(map[string]any{"action": "draft", "lines": lines})
	said := f.toolText(ctx, req, req.OnlyTool, string(args))
	if strings.Contains(said, "没有去处") { // and it has nothing to say about those lines
		said = f.toolText(ctx, req, req.OnlyTool, string(args))
	}
	if !strings.Contains(said, "卡片") {
		return "没有写成：" + said
	}
	return "草稿在下面，改一改再点保存。"
}
