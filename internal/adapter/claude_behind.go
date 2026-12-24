package adapter

import (
	"cmp"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/protocol"
)

// commandLine is how long a command may be to be shown instead of its name.
const commandLine = 80

// inBackground are the commands that Claude left running and went on without.
type inBackground struct {
	asked map[string]string // what each call is to run
	tasks map[string]*task
	cut   []protocol.CutShort
}

type task struct {
	call, name, output string
	began              time.Time
	behind             bool // Claude goes on without waiting for it
}

func newBackground() *inBackground {
	return &inBackground{asked: map[string]string{}, tasks: map[string]*task{}}
}

// asks notes what a call is to run.
func (b *inBackground) asks(call string, input any) {
	if in, _ := input.(map[string]any); in != nil {
		b.asked[call], _ = in["command"].(string)
	}
}

// writes notes where the output of a command goes.
func (b *inBackground) writes(result any) {
	r, _ := result.(map[string]any)
	id, _ := r["backgroundTaskId"].(string)
	if t := b.tasks[id]; t != nil {
		t.output, _ = r["backgroundOutputPath"].(string)
	}
}

// hears takes in what Claude Code says about a command. After it was told to stop
// it ends them itself, and leaves as if all had been done.
func (b *inBackground) hears(raw map[string]any, stopped bool) {
	id, _ := raw["task_id"].(string)
	t := b.tasks[id]
	switch raw["subtype"] {
	case "task_started", "task_updated":
		if t == nil {
			t = &task{began: time.Now()}
			b.tasks[id] = t
		}
		if call, _ := raw["tool_use_id"].(string); call != "" {
			t.call = call
		}
		if name, _ := raw["description"].(string); name != "" {
			t.name = name
		}
		patch, _ := raw["patch"].(map[string]any)
		t.behind = t.behind || raw["is_backgrounded"] == true || patch["is_backgrounded"] == true
	case "task_notification":
		if t != nil && t.behind && stopped && raw["status"] != "completed" && raw["status"] != "failed" {
			b.cut = append(b.cut, b.short(t, int64FromAny(raw["duration_ms"])))
		}
		delete(b.tasks, id)
	}
}

// open tells whether any of them has not come to its own end.
func (b *inBackground) open() bool {
	for _, t := range b.tasks {
		if t.behind {
			return true
		}
	}
	return len(b.cut) > 0
}

// names are the commands that still run, the longest running first.
func (b *inBackground) names() string {
	var run []*task
	for _, t := range b.tasks {
		if t.behind {
			run = append(run, t)
		}
	}
	slices.SortFunc(run, func(a, b *task) int { return a.began.Compare(b.began) })
	names := make([]string, len(run))
	for i, t := range run {
		names[i] = b.name(t)
	}
	return strings.Join(names, "、")
}

// cutShort is what ended because its turn did.
func (b *inBackground) cutShort() []protocol.CutShort {
	for id, t := range b.tasks {
		if t.behind {
			b.cut = append(b.cut, b.short(t, 0))
		}
		delete(b.tasks, id)
	}
	return b.cut
}

// name is the command itself, or what Claude calls it when that is long.
func (b *inBackground) name(t *task) string {
	what := strings.TrimSpace(b.asked[t.call])
	if what == "" || len([]rune(what)) > commandLine || strings.Contains(what, "\n") {
		what = cmp.Or(t.name, what)
	}
	return protocol.MaskText(what, 4*commandLine)
}

func (b *inBackground) short(t *task, ran int64) protocol.CutShort {
	return protocol.CutShort{What: b.name(t), RanMS: cmp.Or(ran, time.Since(t.began).Milliseconds()), Last: lastLine(t.output)}
}

// lastLine is the last thing a command wrote before it was ended.
func lastLine(path string) string {
	file, err := os.Open(path) //nolint:gosec // Claude Code itself says where it puts the output
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	const enough = 4096
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return ""
	} else if info.Size() > enough {
		_, _ = file.Seek(-enough, io.SeekEnd)
	}
	end, _ := io.ReadAll(io.LimitReader(file, enough))
	text := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.ToValidUTF8(string(end), "")), "[killed]"))
	return protocol.MaskText(strings.TrimSpace(text[strings.LastIndexAny(text, "\r\n")+1:]), 200)
}
