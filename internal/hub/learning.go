package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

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

// Use the owner's enabled loopback model only. Never fall through to a
// network address or a metered coding executor. Count attempts before IO.
func learnAsk(ctx context.Context, h *Hub, c localClassifier, q decide.Question) (decide.Answer, error) {
	var none decide.Answer
	cfg := learningConfig(ctx, h)
	if cfg.Paused || !sharesProfile(ctx, h, webOwner) {
		return none, errLearningPaused
	}
	if paused, _ := h.IsBudgetPaused(ctx); paused {
		return none, errLearningPaused
	}
	live := onThisMachine(ctx, h)
	if live == nil || *live != c {
		return none, errLearningPaused
	}
	key := "learning-calls:" + h.todayDateStr()
	r, err := h.store.Writer().ExecContext(ctx, `INSERT INTO system_state(key,value)VALUES(?,'1') ON CONFLICT(key) DO UPDATE SET value=CAST(value AS INTEGER)+1 WHERE CAST(value AS INTEGER)<?`, key, cfg.Limit)
	if err != nil {
		return none, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return none, errLearningPaused
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	a, err := askCandidate(ctx, h, ClassifierCandidate{Endpoint: c.Endpoint, ModelCandidate: domain.ModelCandidate{Model: c.Model}, HasKey: h.vault != nil && h.vault.HasSecret(ctx, keyName(c.Endpoint))}, q)
	if a.Input+a.Output > 0 {
		_ = h.store.RecordUsage(context.WithoutCancel(ctx), domain.UsageEvent{SessionID: "knowledge-learning", Model: c.Model, InputTokens: a.Input, OutputTokens: a.Output, CachedInputTokens: a.Cached, PrefixReused: a.Cached > 0})
	}
	return a, err
}

var errLearningPaused = errors.New("learning paused")

// Split at paragraph and sentence boundaries, never infer intent from wording.
// The model can select only a kind or a prior point, not supply new text.
func learnSpan(in store.LearnSource) (store.LearnPoint, int) {
	body := []rune(in.Body)
	start := in.Cursor
	for start < len(body) && unicode.IsSpace(body[start]) {
		start++
	}
	end := start
	for end < len(body) {
		end++
		if strings.ContainsRune("。！？\n", body[end-1]) {
			break
		}
	}
	return store.LearnPoint{Start: start, Size: end - start, Text: string(body[start:end])}, end
}

func learnOne(ctx context.Context, h *Hub, who store.LearnReader, c localClassifier, in store.LearnSource) error {
	p, next := learnSpan(in)
	skip := func() error {
		return h.store.SaveLearnPoint(ctx, who, in, next, store.LearnPoint{}, store.LearnPoint{})
	}
	if p.Size == 0 || p.Size > 600 || store.RedactAndBoundPreview(in.Body, len(in.Body)+1) != in.Body {
		return skip()
	}
	sample := learnContext(in, p)
	ask := learnSteps(ctx, h, c, in.ID)
	a, err := decide.Learn(sample, ask)
	if err != nil {
		return err
	}
	if a.Choice == "skip" {
		return skip()
	}
	p.Kind, p.State, p.Subject, p.At = a.Choice, "active", in.Subject, in.At
	var prior store.LearnPoint
	if in.History || !sample.Automatic(a) {
		p.State = "review"
	} else {
		old, err := h.store.LearnPoints(ctx, who, in.Scope, false)
		if err != nil {
			return err
		}
		old = slices.DeleteFunc(old, func(v store.LearnPoint) bool {
			return v.Scope != in.Scope || v.Local && v.Topic != in.Topic || v.Kind == "preference"
		})
		prior, err = compareLearned(ask, &p, old)
		if err != nil {
			return err
		}
	}
	if learningConfig(ctx, h).Paused || !sharesProfile(ctx, h, webOwner) || learnReader(ctx, h, who.Agent) != who {
		return errLearningPaused
	}
	return h.store.SaveLearnPoint(ctx, who, in, next, p, prior)
}

func watchLearning(ctx context.Context, h *Hub) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := learnBatch(ctx, h); err != nil && !errors.Is(err, errLearningPaused) && ctx.Err() == nil {
				h.bus.Publish("knowledge.learning.failed", map[string]bool{"retry": true})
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
	if err := h.store.Reader().QueryRowContext(ctx, `SELECT coalesce(group_concat(id,','),'') FROM (SELECT id FROM learn_sources WHERE state='pending' AND retry<=? ORDER BY history,rowid LIMIT 12)`, h.now().Unix()).Scan(&ids); err != nil {
		return err
	}
	if ids == "" {
		var needed bool
		if err := h.store.Reader().QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM learn_points WHERE screened=0 AND state='active')").Scan(&needed); err != nil || !needed {
			return err
		}
	}
	if learningConfig(ctx, h).Paused || !sharesProfile(ctx, h, webOwner) {
		return nil
	}
	c := onThisMachine(ctx, h)
	if c == nil {
		return nil
	}
	ag, err := h.store.GetAgentByName(ctx, h.cfg.DefaultAgent)
	if err != nil {
		return err
	}
	who := learnReader(ctx, h, ag.ID)
	if ids == "" {
		return screenLearned(ctx, h, who, *c)
	}
	for _, id := range strings.Split(ids, ",") {
		for range 6 {
			in, e := h.store.LearnInput(ctx, who, id)
			if errors.Is(e, sql.ErrNoRows) {
				_, e = h.store.Writer().ExecContext(ctx, "UPDATE learn_sources SET state='excluded' WHERE id=? AND state='pending'", id)
				if e != nil {
					return e
				}
				break
			}
			if e != nil {
				return e
			}
			if e = learnOne(ctx, h, who, *c, in); e != nil {
				if errors.Is(e, errLearningPaused) || ctx.Err() != nil {
					return e
				}
				if _, err = h.store.Writer().ExecContext(ctx, "UPDATE learn_sources SET retry=? WHERE id=?", h.now().Add(2*time.Minute).Unix(), id); err != nil {
					return err
				}
				break
			}
			_, end := learnSpan(in)
			if end >= len([]rune(in.Body)) {
				break
			}
		}
	}
	return screenLearned(ctx, h, who, *c)
}

// Use only actual multi-character tokens. A shared Chinese character alone
// should never pull an unrelated instruction into a conversation.
func learnScore(p store.LearnPoint, query map[string]bool) int {
	score := 0
	seen := map[string]bool{}
	for _, word := range sag2.Tokenize(pointText(p)) {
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
