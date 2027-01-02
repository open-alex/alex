package hub

import (
	"testing"

	"github.com/open-alex/alex/internal/domain"
)

// The desk had handed work out and put down that it will look at what comes of it. That note
// stood in red under 没做完 with 继续 on it while the work was going on elsewhere by itself.
func TestDeskNoteRestsWhileItsWorkGoesOn(t *testing.T) {
	r := newDeskRig(t, domain.HarnessCodex)
	const note, other = "手册写完后核对目录", "核对上个月的账单"
	r.says("写手册，再对一下账单", nil)
	first := r.turn(1)
	said := eventAbout(t, first, "写手册")
	task := r.starts(first, said, 1, "写手册")
	r.settles(first, "todo", "等手册", said)
	asks(t, r.h, first, map[string]any{"action": "wrap", "pending": []string{note}})
	r.ends(first, "派出去了")

	// Another conversation has nothing to do with it, and really came to a stop.
	tid := chat(t, r.h, "对账单", map[string]string{"harness": "codex"}).ThreadID
	cmd := r.work(tid, 1)
	r.mac.begins(cmd)
	asks(t, r.h, cmd, map[string]any{"action": "wrap", "pending": []string{other}})
	r.ends(cmd, "还没核对")

	rows := func() map[string]deskMatter {
		out := map[string]deskMatter{}
		for _, row := range deskRows(t, r.h) {
			out[row.Title] = row
		}
		return out
	}
	got := rows()
	if row, ok := got[note]; ok {
		t.Fatalf("it is being done elsewhere, and he is asked to go on with it: %+v", row)
	}
	if got["写手册"].State != resultDoing {
		t.Fatalf("the work itself is not listed: %+v", got)
	}
	if row := got[other]; row.State != resultFailed || row.Detail == "" {
		t.Fatalf("what came to a stop is not told, or not why: %+v", row)
	}

	r.ends(r.work(task, 1), "手册在 docs 里")
	next := r.turn(2)
	r.settles(next, "done", "", eventAbout(t, next, "手册在 docs 里"), said)
	r.ends(next, "手册好了")
	if row := rows()[note]; row.State != resultFailed {
		t.Fatalf("nothing is going on any more, and the note is gone: %+v", rows())
	}
}
