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
	fakeListed = regexp.MustCompile(`(?m)^#\d+ · (\d\d-\d\d) \S+ · 对话 (\d+) · (.*)\n(.*)$`)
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
		text := f.toolText(ctx, req, req.OnlyTool, `{"page":1}`)
		if strings.Contains(text, "[FAKE:SLOW]") {
			wait(ctx, 20*time.Second)
		}
		var out []string
		for _, m := range fakeListed.FindAllStringSubmatch(text, -1) {
			if !strings.Contains(m[4], "[FAKE:") && !strings.Contains(m[4], "[REDACTED]") {
				out = append(out, "- "+strings.Join([]string{m[4], m[1], m[3], "对话 " + m[2]}, "｜"))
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
		Project string  `json:"project,omitempty"`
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
				l = &line{Section: "working", Text: part[0]}
				if strings.Contains(part[0], "这个项目") {
					l.Section, l.Project = "project", path.Base(part[2])
				}
				known[part[0]], lines = l, append(lines, l)
			}
			l.Times++
			l.Basis = append(l.Basis, basis{part[0], part[1], report[1], path.Base(part[2])})
		}
	}
	args, _ := json.Marshal(map[string]any{"action": "draft", "lines": lines})
	if said := f.toolText(ctx, req, req.OnlyTool, string(args)); !strings.Contains(said, "卡片") {
		return "没有写成：" + said
	}
	return "草稿在下面，改一改再点保存。"
}
