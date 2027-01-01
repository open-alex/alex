package hub

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/decide"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// An auto-filing trial is separate from the twenty routing questions.
// Only an explicitly chosen loopback classifier can read these summaries.
func tryTopics(ctx context.Context, h *Hub, id string) (Classifier, error) {
	c := readClassifier(ctx, h)
	k := slices.IndexFunc(c.Candidates, func(one ClassifierCandidate) bool { return one.id() == id && one.Reach == "here" })
	if k < 0 {
		return c, say.Errorf("这个候选还没保存")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	var score decide.TopicScore
	for _, q := range decide.TopicCases() {
		a, err := askRoute(ctx, h, c.Candidates[k], decide.SameMatter(q.Current, q.Candidates))
		if err != nil {
			return c, err
		}
		score.Count(q, a)
	}
	h.classifier.mu.Lock()
	defer h.classifier.mu.Unlock()
	c = readClassifier(ctx, h)
	for n, one := range c.Candidates {
		if one.id() == id {
			c.Candidates[n].Topics = &score
			return c, writeClassifier(ctx, h, c)
		}
	}
	return c, say.Errorf("这个候选刚才被改掉了，结果没有保存")
}

func topicMaterial(d store.TopicDraft) decide.Matter {
	return decide.Matter{Title: forClassifier(feishu.CleanThreadTitle(d.Title), 0), First: forClassifier(d.First, 0), Answer: forClassifier(conclusion(d.Answer), 0)}
}

func topicShortlist(current store.TopicDraft, list []store.TopicDraft) []store.TopicDraft {
	if len(list) <= 10 {
		return list
	}
	text := func(d store.TopicDraft) string { return d.Title + " " + d.First + " " + d.Answer }
	texts := make(map[domain.ThreadID]string, len(list))
	for _, one := range list {
		texts[one.ID] = text(one)
	}
	score := relevance(texts, text(current))
	slices.SortStableFunc(list, func(a, b store.TopicDraft) int { return cmp.Compare(score[b.ID], score[a.ID]) })
	return list[:10]
}

// considerTopic runs after answering and naming. A trial is never enough
// without the owner's opt-in. Only the display grouping can change here.
func considerTopic(ctx context.Context, h *Hub, id domain.ThreadID) {
	c := readClassifier(ctx, h)
	if !c.On || c.TopicMode == "" || !slices.ContainsFunc(c.Candidates, func(one ClassifierCandidate) bool { return one.Reach == "here" }) {
		return
	}
	binding := feishuOwnerBinding(h.GetFeishuConfig(ctx))
	current, older, err := h.store.TopicDrafts(ctx, id, binding)
	if err != nil || len(older) == 0 {
		return
	}
	allowed := func(d store.TopicDraft) bool {
		return h.localProfileAllowed(ctx, domain.Thread{ID: d.ID, ChatID: d.Chat})
	}
	if !allowed(current) {
		return
	}
	var options []decide.Matter
	var ids []domain.ThreadID
	var drafts []store.TopicDraft
	for _, d := range topicShortlist(current, older) {
		if allowed(d) {
			options = append(options, topicMaterial(d))
			ids = append(ids, d.ID)
			drafts = append(drafts, d)
		}
	}
	if len(options) == 0 {
		return
	}
	if ok, err := h.store.BeginTopicReview(ctx, current); err != nil || !ok {
		return
	}
	v, ok := inPassing(ctx, h, decide.SameMatter(topicMaterial(current), options), func(one ClassifierCandidate) bool { return one.Reach == "here" }, addressPatience)
	if !ok || v.Sure < decide.SureEnough {
		return
	}
	for i, d := range drafts {
		if v.Choice != fmt.Sprintf("T%d", i+1) {
			continue
		}
		// A disabled classifier or a newly bound account invalidates a pending answer.
		h.classifier.mu.Lock()
		defer h.classifier.mu.Unlock()
		now := readClassifier(ctx, h)
		k := slices.IndexFunc(now.Candidates, func(one ClassifierCandidate) bool { return one.id() == v.by.id() })
		if k < 0 || !now.On || now.TopicMode == "" || binding != feishuOwnerBinding(h.GetFeishuConfig(ctx)) || !allowed(d) || !allowed(current) {
			return
		}
		score := now.Candidates[k].Topics
		auto := c.TopicMode == "auto" && now.TopicMode == "auto" && score != nil && score.Passed() && v.Sure >= decide.AutoTopicConfidence
		if err := h.store.FinishTopicReview(ctx, current, d, binding, ids, v.Sure, auto); err == nil {
			about := map[string]any{} // it may have joined others, see answerRegrouped
			if !auto {
				about["thread_id"] = current.ID
			}
			h.bus.Publish("thread.updated", about)
		}
		return
	}
}

// The timeline is owner-only. A previously suggested target may have
// changed audience since it was suggested.
func topicAdviceOn(ctx context.Context, h *Hub, rows []*timelineRow) error {
	var ids []domain.ThreadID
	for _, r := range rows {
		if r.Kind == "answer" {
			ids = append(ids, r.Thread.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	advice, err := h.store.TopicAdviceFor(ctx, ids)
	if err != nil || len(advice) == 0 {
		return err
	}
	c := readClassifier(ctx, h)
	for _, r := range rows {
		a, ok := advice[domain.MessageID(r.ID)]
		if !ok || a.Change == "" && (!c.On || c.TopicMode == "") {
			continue
		}
		// The answer may have been grouped between reading the timeline and
		// reading these actions. In that case wait for thread.updated.
		if a.Change != "" && (r.Thread.Topic == nil || r.Thread.Topic.ID != a.ID) || a.Change == "" && r.Thread.Topic != nil {
			continue
		}
		if th, err := h.store.GetThread(ctx, a.ID); err == nil && h.localProfileAllowed(ctx, th) {
			a.Title = feishu.CleanThreadTitle(a.Title)
			r.TopicAdvice = &a
		}
	}
	return nil
}
