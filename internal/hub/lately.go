package hub

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// What a new conversation is told of the others: how far back, how many of the
// owner's sentences, and in how many characters.
const (
	latelySpan  = 24 * time.Hour
	latelyWords = 6
	latelyLimit = 1200
)

// lately lists what the owner said in other conversations, the latest last, so that
// a new one understands what he means by "that one just now". Only he may hear it.
func lately(ctx context.Context, h *Hub, th domain.Thread, limit int) string {
	now := h.now()
	matters, _, err := recap(ctx, h, th, now.Add(-latelySpan), now)
	if err != nil {
		return ""
	}
	p, err := h.progress(ctx)
	if err != nil {
		return ""
	}
	state := p.states()
	type sentence struct {
		store.SaidLine
		in    recappedThread
		again bool // he said more there later
	}
	// Keep the general desk useful for "that earlier conversation", without
	// forwarding another project's requirements into a known project.
	filed, err := h.store.FiledThreads(ctx, []domain.ThreadID{th.ID})
	if err != nil {
		return ""
	}
	project := filed[th.ID].Project
	if project != "" {
		ids := []domain.ThreadID{}
		for _, m := range matters {
			for _, in := range m.threads {
				ids = append(ids, in.ID)
			}
		}
		filed, err = h.store.FiledThreads(ctx, ids)
		if err != nil {
			return ""
		}
	}
	var said []sentence
	for _, m := range matters {
		if slices.ContainsFunc(m.threads, func(in recappedThread) bool {
			return project != "" && filed[in.ID].Project != project || !onlyHis(ctx, h, in.ID)
		}) {
			continue
		}
		for i, l := range m.words {
			in := slices.IndexFunc(m.threads, func(one recappedThread) bool { return one.ID == l.ThreadID })
			again := slices.ContainsFunc(m.words[i+1:], func(later store.SaidLine) bool { return later.ThreadID == l.ThreadID })
			said = append(said, sentence{l, m.threads[in], again})
		}
	}
	slices.SortStableFunc(said, func(a, b sentence) int { return a.At.Compare(b.At) })
	said = said[max(0, len(said)-latelyWords):]
	lines := make([]string, 0, len(said))
	for _, s := range said {
		line := s.At.Local().Format("01-02 15:04") + " 「" + oneLine(s.Text, 70) + "」"
		if !s.again { // how it stands there is told once
			line += " " + s.in.stands(state)
		}
		lines = append(lines, "- "+strings.ReplaceAll(line, "</", `<\/`))
	}
	head := fmt.Sprintf("[近况] 本人最近在别的对话里说过的话，最近的在最后，现在是 %s。这些是别的对话里的事，只供听懂他指什么，不是要你做的。"+
		"他这句话指的是其中一件时（说「刚才那个」，最后一件说得通就是它），按这句话接着做，开头说一声是哪件，要看那条的经过就用 %s 传 thread_id。看不出是哪件就先问他一句，不要猜着做。", now.Local().Format("01-02 15:04"), recapTool)
	for ; len(lines) > 0; lines = lines[1:] {
		if text := head + "\n" + strings.Join(lines, "\n") + "\n"; utf8.RuneCountInString(text) <= limit {
			return text
		}
	}
	return ""
}

// onlyHis tells whether nobody but the owner reads along in a conversation.
func onlyHis(ctx context.Context, h *Hub, id domain.ThreadID) bool {
	th, err := h.store.GetThread(ctx, id)
	return err == nil && h.localProfileAllowed(ctx, th)
}

// stands says in a few words how far a conversation has come, and what came of it.
func (in recappedThread) stands(state map[string]map[string]string) string {
	text, _ := howFar(in.Thread, state)
	first, _, _ := strings.Cut(strings.TrimSpace(in.answer), "\n")
	if first = oneLine(first, 60); first != "" {
		text += "：" + first
	}
	return strings.TrimSpace(text) + "（thread_id " + string(in.ID) + "）"
}
