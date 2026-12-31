package hub

import (
	"context"
	"fmt"
	"strings"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/store"
)

// Only a currently configured loopback endpoint may compare private notes
// or see an answer. Disabling it while a question is out discards the answer.
func stillLocal(ctx context.Context, h *Hub, v verdict, th domain.Thread, group bool) bool {
	c := readClassifier(ctx, h)
	return c.On && (!group || c.DeskSort) && h.localProfileAllowed(ctx, th) && containsCandidate(c.Candidates, func(one ClassifierCandidate) bool { return onThisDevice(one) && one.id() == v.by.id() })
}

func sortDeskReply(ctx context.Context, h *Hub, th domain.Thread, command string) {
	c := readClassifier(ctx, h)
	if !c.On || !c.DeskSort || !containsCandidate(c.Candidates, onThisDevice) || !h.localProfileAllowed(ctx, th) {
		return
	}
	var input, reply domain.MessageID
	var goal, answer string
	err := h.store.Reader().QueryRowContext(ctx, `SELECT q.id,a.id,q.content,a.content FROM instructions i
 JOIN messages q ON q.id=json_extract(i.item,'$.input_message_id')
 JOIN system_state o ON o.key='owner-word:'||q.id
 JOIN messages a ON a.id=json_extract(i.item,'$.reply_message_id')
 WHERE i.id=? AND q.thread_id=? AND a.thread_id=q.thread_id AND q.recalled=0 AND q.replaced_by=''
 AND a.sender_type='assistant' AND a.recalled=0 AND a.replaced_by='' AND a.unfinished=0 AND a.truncated=0
 AND NOT EXISTS(SELECT 1 FROM desk_remainders d WHERE d.turn=i.id AND d.kind<>'missing')`, command, th.ID).Scan(&input, &reply, &goal, &answer)
	if err != nil || strings.TrimSpace(answer) == "" {
		return
	}
	q := decide.DeskStands(decide.Report{Goal: store.RedactAndBoundPreview(goal, 1200), Reply: store.RedactAndBoundPreview(answer, 9000)})
	v, ok := inPassing(ctx, h, q, onThisDevice, addressPatience)
	group := decide.DeskGroup(v.Answer)
	if !ok || group == "" || !stillLocal(ctx, h, v, th, true) {
		return
	}
	if _, err = h.store.Writer().ExecContext(ctx, `INSERT OR REPLACE INTO desk_verdicts(input,reply,choice) VALUES(?,?,?)`, input, reply, group); err == nil {
		h.bus.Publish("thread.updated", map[string]any{"thread_id": th.ID})
	}
}

// Old rows and new, unnumbered registrations follow the same path. A failed
// query is retryable. Never compare a missing report or a manually split pair.
func reconcileWraps(ctx context.Context, h *Hub, tid domain.ThreadID) {
	c := readClassifier(ctx, h)
	if !c.On || !containsCandidate(c.Candidates, onThisDevice) {
		return
	}
	list, err := h.store.DeskRemainders(ctx, tid)
	if err != nil {
		return
	}
	threads := map[domain.ThreadID][]store.DeskRemainder{}
	for _, item := range list {
		if item.Kind != "missing" {
			threads[item.Thread] = append(threads[item.Thread], item)
		}
	}
	for id, items := range threads {
		if len(items) < 2 {
			continue
		}
		th, err := h.store.GetThread(ctx, id)
		if err != nil || !h.localProfileAllowed(ctx, th) {
			continue
		}
		var older []store.DeskRemainder
		for _, item := range items {
			if len(older) == 0 || item.Reviewed {
				older = append(older, item)
				continue
			}
			var options []decide.Matter
			for _, o := range older {
				options = append(options, decide.Matter{Title: o.Title})
			}
			q := decide.SameMatter(decide.Matter{Title: item.Title}, options)
			v, ok := inPassing(ctx, h, q, onThisDevice, addressPatience)
			if !ok || !stillLocal(ctx, h, v, th, false) {
				return
			}
			var match store.DeskRemainder
			index := -1
			if v.Sure >= decide.AutoTopicConfidence {
				for i, o := range older {
					if v.Choice == fmt.Sprintf("T%d", i+1) {
						match, index = o, i
						break
					}
				}
			}
			if err = h.store.MatchDeskNotes(ctx, item, match); err != nil {
				break
			}
			if index < 0 {
				older = append(older, item)
				continue
			}
			match.Title, match.Version = item.Title, item.Version
			older[index] = match
			h.bus.Publish("thread.updated", map[string]any{"thread_id": id})
		}
	}
}

// Use only lines of the linked answer. Word overlap locates a quotation,
// never a category. With no shared words, show the end of the answer.
func deskQuote(title, answer string) string {
	lines := strings.Split(strings.TrimSpace(answer), "\n")
	texts := map[domain.ThreadID]string{}
	for i, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			texts[domain.ThreadID(fmt.Sprint(i))] = line
		}
	}
	score := relevance(texts, title)
	best := strings.TrimSpace(lines[len(lines)-1])
	var high float64
	for i := len(lines) - 1; i >= 0; i-- {
		key := domain.ThreadID(fmt.Sprint(i))
		if score[key] > high {
			best, high = texts[key], score[key]
		}
	}
	if len([]rune(answer)) <= 160 {
		best = strings.TrimSpace(answer)
	}
	return store.RedactAndBoundPreview(best, 720)
}

func groupReply(row *deskMatter, choice string) {
	switch choice {
	case decide.Asks:
		row.State = resultOwner
	case decide.GoOn:
		row.State = resultFailed
	case decide.Done:
		row.State = "replied"
	case decide.AnswerOnly:
		row.State = "answer_only"
	default:
		return
	}
	row.Classified = true
}
