package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/sag2"
	"github.com/open-alex/alex/internal/store"
)

const learnKey = "knowledge-learning-v1"

type learningSettings struct {
	Paused, Hide bool
	Limit        int
}

func learningConfig(ctx context.Context, h *Hub) learningSettings {
	c := learningSettings{Limit: 300}
	raw, err := h.store.GetSystemState(ctx, learnKey)
	if errors.Is(err, sql.ErrNoRows) {
		return c
	}
	if err != nil || json.Unmarshal([]byte(raw), &c) != nil {
		return learningSettings{Paused: true, Hide: true}
	}
	return c
}
func learnReader(ctx context.Context, h *Hub, id domain.AgentID) store.LearnReader {
	return store.LearnReader{Agent: id, Binding: feishuOwnerBinding(h.GetFeishuConfig(ctx))}
}

// spendCall counts an attempt before it is made. The day's allowance covers all that
// learns, writes and looks things up here by itself.
func spendCall(ctx context.Context, h *Hub, limit int) error {
	if paused, _ := h.IsBudgetPaused(ctx); paused {
		return errLearningPaused
	}
	r, err := h.store.Writer().ExecContext(ctx, `INSERT INTO system_state(key,value)VALUES(?,'1') ON CONFLICT(key) DO UPDATE SET value=CAST(value AS INTEGER)+1 WHERE CAST(value AS INTEGER)<?`, "learning-calls:"+h.todayDateStr(), limit)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return errLearningPaused
	}
	return nil
}

// learnAsk looks for an entry that fits what he says, while he waits. Use the owner's
// enabled loopback model only. Never fall through to a network address or a metered
// coding executor.
func learnAsk(ctx context.Context, h *Hub, c localClassifier, q decide.Question) (decide.Answer, error) {
	var none decide.Answer
	cfg := learningConfig(ctx, h)
	if cfg.Paused || !sharesProfile(ctx, h, webOwner) {
		return none, errLearningPaused
	}
	live := onThisMachine(ctx, h)
	if live == nil || *live != c {
		return none, errLearningPaused
	}
	if err := spendCall(ctx, h, cfg.Limit); err != nil {
		return none, err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	a, err := askCandidate(ctx, h, ClassifierCandidate{Endpoint: c.Endpoint, ModelCandidate: domain.ModelCandidate{Model: c.Model}, HasKey: h.vault != nil && h.vault.HasSecret(ctx, keyName(c.Endpoint))}, q)
	if a.Input+a.Output > 0 {
		_ = h.store.RecordUsage(context.WithoutCancel(ctx), domain.UsageEvent{SessionID: writingKey, Model: c.Model, InputTokens: a.Input, OutputTokens: a.Output, CachedInputTokens: a.Cached, PrefixReused: a.Cached > 0})
	}
	return a, err
}

var errLearningPaused = errors.New("learning paused")

const learnAgain = 15 * time.Minute // after a failure

const learnTask = `下面是本人在一次对话里发的一条消息（said），或者一份成果登记（report）。从里面整理出以后同类工作还用得上的知识，0 到 3 条，每条讲一件事。
要留的：本人定下的要求、规矩、取舍和纠正，本人说明的稳定事实、机制、方法、教训，明确留待以后解决的设计问题。简短的回答也可能是在定规矩，结合 before（助手上一次的答复）、conversation（对话名）和 project 看它答的是什么。
不留的：只让做一次的事、问进度、催促、闲聊、转贴别人的内容和报告、隐私。report 多半只是交付情况，只有讲清了稳定的机制、做法或故障原因才留。
known 是已经有的条目。同一件事已经写着的不再写。这条消息改了其中一条，就写出新的，并在 replaces 里填它的编号。dropped 是本人不要的，不再提。
kind 选一个：requirement 对产品或做法的要求，decision 定下的方案或取舍，concept 机制，practice 操作方法，pitfall 故障原因和防法，fact 稳定事实，question 留待解决的问题，preference 跨项目都适用的个人沟通或工作习惯。
from：这条知识依据的那一段，从 said 或 report 里一字不差地抄下来，各条不重复。
`
const learnShape = `{"notes":[{"kind":"","title":"","text":"","words":[""],"from":"","replaces":0}]}`

var learnKinds = []string{"requirement", "decision", "concept", "practice", "pitfall", "fact", "question", "preference"}

// learnOne reads one message as a whole, with what it answers.
func learnOne(ctx context.Context, h *Hub, who store.LearnReader, in store.LearnSource) error {
	if strings.TrimSpace(in.Body) == "" || store.RedactAndBoundPreview(in.Body, len(in.Body)+1) != in.Body {
		return h.store.SaveLearned(ctx, who, in, nil)
	}
	old, err := h.store.LearnPoints(ctx, who, in.Scope, true)
	if err != nil {
		return err
	}
	var dropped []string
	old = slices.DeleteFunc(old, func(p store.LearnPoint) bool {
		if p.State == "dismissed" && p.Source == in.ID {
			dropped = append(dropped, pointText(p))
		}
		return p.State != "active" || p.Scope != in.Scope || p.Local && p.Topic != in.Topic || p.Kind == "preference" || p.Source == in.ID && !p.Settled
	})
	rankPoints(old, in.Title+" "+in.Body)
	old = old[:min(len(old), 12)]
	notes, err := writeKnowledge(ctx, h, learnTask, learnShape, learnMaterial(in, old, dropped), []store.Saying{{Text: in.Body}})
	if err != nil {
		return err
	}
	var points []store.LearnPoint
	for _, n := range notes[:min(len(notes), 3)] {
		if !slices.Contains(learnKinds, n.Kind) {
			return errUnreadable
		}
		p := store.LearnPoint{Kind: n.Kind, State: "active", Subject: n.Title, Text: n.Text, Words: n.Words}
		p.Start, p.Size = passage(in.Body, n.From)
		if in.History || in.Product != "" || n.Kind == "preference" {
			p.State = "review"
		}
		if n.Over > 0 && n.Over <= len(old) {
			v := old[n.Over-1]
			p.Previous = v.ID
			// What he has put into his own words, or has said since, is his to settle.
			if p.State == "active" && (in.At < v.At || v.Original != "" || v.Local) {
				p.State = "conflict"
			}
		}
		points = append(points, p)
	}
	if learningConfig(ctx, h).Paused || !sharesProfile(ctx, h, webOwner) || learnReader(ctx, h, who.Agent) != who {
		return errLearningPaused
	}
	return h.store.SaveLearned(ctx, who, in, points)
}

// passage finds what an entry rests on. Without it that is the whole message.
func passage(body, from string) (start, size int) {
	from = strings.TrimSpace(from)
	if i := strings.Index(body, from); from != "" && i >= 0 {
		return utf8.RuneCountInString(body[:i]), utf8.RuneCountInString(from)
	}
	return 0, utf8.RuneCountInString(body)
}

func watchLearning(ctx context.Context, h *Hub) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			for _, work := range []func(context.Context, *Hub) error{learnBatch, writeArchives} {
				if err := work(ctx, h); err != nil && !comesBack(err) && ctx.Err() == nil {
					h.bus.Publish("knowledge.learning.failed", map[string]bool{"retry": true})
				}
			}
		}
	}
}

func learnBatch(ctx context.Context, h *Hub) error {
	if !h.learningMu.TryLock() {
		return nil
	}
	defer h.learningMu.Unlock()
	var ids string
	if err := h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(group_concat(id,','),'') FROM (SELECT id FROM learn_sources WHERE state='pending' AND retry<=? ORDER BY history,rowid LIMIT 12)`, h.now().Unix()).Scan(&ids); err != nil || ids == "" {
		return err
	}
	if learningConfig(ctx, h).Paused || !sharesProfile(ctx, h, webOwner) {
		return nil
	}
	ag, err := h.store.GetAgentByName(ctx, h.cfg.DefaultAgent)
	if err != nil {
		return err
	}
	who := learnReader(ctx, h, ag.ID)
	for _, id := range strings.Split(ids, ",") {
		in, e := h.store.LearnInput(ctx, who, id)
		if errors.Is(e, sql.ErrNoRows) {
			if _, e = h.store.Writer().ExecContext(ctx, "UPDATE learn_sources SET state='excluded' WHERE id=? AND state='pending'", id); e != nil {
				return e
			}
			continue
		}
		if e != nil {
			return e
		}
		if e = learnOne(ctx, h, who, in); e != nil {
			if comesBack(e) || ctx.Err() != nil {
				return e
			}
			if _, err = h.store.Writer().ExecContext(ctx, "UPDATE learn_sources SET retry=? WHERE id=?", h.now().Add(learnAgain).Unix(), id); err != nil {
				return err
			}
		}
	}
	return nil
}

// Use only actual multi-character tokens. A shared Chinese character alone
// should never pull an unrelated instruction into a conversation.
func learnScore(p store.LearnPoint, query map[string]bool) int {
	score := 0
	seen := map[string]bool{}
	for _, word := range sag2.Tokenize(pointText(p) + " " + strings.Join(p.Words, " ")) {
		if query[word] && !seen[word] && len([]rune(word)) > 1 {
			score++
			seen[word] = true
		}
	}
	return score
}
func rankPoints(ps []store.LearnPoint, query string) map[string]int {
	words := map[string]bool{}
	for _, w := range sag2.Tokenize(query) {
		words[w] = true
	}
	scores := map[string]int{}
	for _, p := range ps {
		scores[p.ID] = learnScore(p, words)
	}
	slices.SortStableFunc(ps, func(a, b store.LearnPoint) int { return scores[b.ID] - scores[a.ID] })
	return scores
}
