package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

const (
	autoSedimentTimeout           = 20 * time.Second
	autoSedimentMinCompletedTurns = 2
)

// SedimentThreadSlug returns the deterministic, idempotent archive slug for a Thread so repeated
// sedimentations across different days update a single knowledge card instead of creating copies.
func SedimentThreadSlug(threadID string) string {
	compact := strings.ReplaceAll(strings.TrimSpace(threadID), "-", "")
	if len(compact) > 12 {
		compact = compact[:12]
	}
	if compact == "" {
		compact = "unknown"
	}
	return "thread-" + strings.ToLower(compact)
}

// scheduleAutoSediment triggers idempotent background sedimentation when a non-main Thread is
// archived or a tracked Matter transitions to done. No-ops cleanly when Brain is unset or when
// TriageConfig.AutoSedimentDisabled is true.
func (s *Service) scheduleAutoSediment(scope domain.AuthScope, threadID string, fromDoneMatter bool) {
	cleanID := strings.TrimSpace(threadID)
	if cleanID == "" || s.brain == nil {
		return
	}
	if s.TriageConfig().AutoSedimentDisabled {
		return
	}
	bgCtx := s.bgCtx
	if bgCtx == nil || bgCtx.Err() != nil {
		return
	}
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		tCtx, cancel := context.WithTimeout(bgCtx, autoSedimentTimeout)
		defer cancel()
		if _, skipped, err := s.AutoSedimentThread(tCtx, scope, cleanID, fromDoneMatter); err != nil {
			obs.Logger(tCtx).Warn("auto sediment thread failed", "thread_id", cleanID, "err", err)
		} else if !skipped {
			obs.Logger(tCtx).Info("auto sedimented thread to brain archive", "thread_id", cleanID, "from_done_matter", fromDoneMatter)
		}
	}()
}

// AutoSedimentThread runs SedimentThread only when the thread carries enough substantive context
// (>= 2 completed turns for plain topics, or >= 1 completed turn / Matter facts when closing a Matter).
func (s *Service) AutoSedimentThread(ctx context.Context, scope domain.AuthScope, threadID string, fromDoneMatter bool) (SedimentThreadResult, bool, error) {
	if s.brain == nil {
		return SedimentThreadResult{}, true, nil
	}
	th, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil {
		return SedimentThreadResult{}, true, err
	}
	if th.Kind == domain.ThreadKindMain {
		return SedimentThreadResult{}, true, nil
	}
	turns, err := s.store.Threads().ListTurnsByThread(ctx, scope, th.ID, 60)
	if err != nil {
		return SedimentThreadResult{}, true, err
	}
	substantive := 0
	for _, t := range turns {
		if t.Origin == "system" {
			continue
		}
		if strings.TrimSpace(t.UserText) != "" && strings.TrimSpace(t.AssistantText) != "" {
			substantive++
		}
	}
	minTurns := autoSedimentMinCompletedTurns
	if fromDoneMatter {
		minTurns = 1
	}
	hasMatterFacts := false
	if fromDoneMatter {
		if m, found, mErr := s.store.Matters().GetMatterByThread(ctx, scope, th.ID); mErr == nil && found {
			hasMatterFacts = len(m.ContextPack.Directives) > 0 || len(m.ContextPack.Pitfalls) > 0 || strings.TrimSpace(m.ContextPack.Intent) != ""
		}
	}
	if substantive < minTurns && !hasMatterFacts {
		return SedimentThreadResult{}, true, nil
	}
	res, err := s.SedimentThread(ctx, scope, th.ID, false)
	return res, false, err
}

// SedimentThreadResult summarizes the L1 archive card and candidate L0 suggestions produced
// when a completed conversation stream is sedimented into Brain.
type SedimentThreadResult struct {
	ArchivePath           string                          `json:"archive_path"`
	Title                 string                          `json:"title"`
	Summary               string                          `json:"summary"`
	UsedLLM               bool                            `json:"used_llm"`
	ThreadArchived        bool                            `json:"thread_archived"`
	CascadedArchivedCount int                             `json:"cascaded_archived_count,omitempty"`
	SuggestionsCreated    []domain.OwnerProfileSuggestion `json:"suggestions_created"`
}

// SedimentThread distills a completed Thread into a structured L1 knowledge archive card under
// brain/spaces/<space_id>/archive/<slug>.md (auto-indexed into SAG2) and records any durable
// owner preference/project hints as pending OwnerProfileSuggestions (never silently mutating L0).
func (s *Service) SedimentThread(ctx context.Context, scope domain.AuthScope, threadID string, archiveAfter bool) (SedimentThreadResult, error) {
	return s.SedimentThreadWithOptions(ctx, scope, threadID, archiveAfter, false)
}

// SedimentThreadWithOptions distills and optionally archives a Thread, closing its linked Matter
// (if non-terminal) and, when cascadeChildren is true, closing and archiving all descendant streams
// in its parent-child chain.
func (s *Service) SedimentThreadWithOptions(ctx context.Context, scope domain.AuthScope, threadID string, archiveAfter, cascadeChildren bool) (SedimentThreadResult, error) {
	if s.brain == nil {
		return SedimentThreadResult{}, fmt.Errorf("brain store unavailable: %w", domain.ErrInvalidInput)
	}
	thread, err := s.store.Threads().GetThread(ctx, scope, threadID)
	if err != nil {
		return SedimentThreadResult{}, err
	}
	turns, err := s.store.Threads().ListTurnsByThread(ctx, scope, thread.ID, 60)
	if err != nil {
		return SedimentThreadResult{}, fmt.Errorf("engine.sediment.list_turns: %w", err)
	}
	var linkedMatter *domain.Matter
	if m, found, mErr := s.store.Matters().GetMatterByThread(ctx, scope, thread.ID); mErr == nil && found {
		linkedMatter = &m
	}

	topicTitle := strings.TrimSpace(thread.Title)
	if topicTitle == "" && linkedMatter != nil {
		topicTitle = strings.TrimSpace(linkedMatter.Title)
	}
	if topicTitle == "" {
		topicTitle = "话题沉降-" + thread.ID[:min(len(thread.ID), 8)]
	}

	transcript := buildSedimentTranscript(turns, linkedMatter)
	var (
		distilled DistilledTopic
		usedLLM   bool
	)
	_, llmHelper, _, llmConfigured := s.resolveSAG2Providers(ctx, scope)
	s.sag2Mu.Lock()
	llmAllowed := llmConfigured && s.sag2LLMCB.allow(s.now())
	s.sag2Mu.Unlock()

	if llmAllowed && llmHelper != nil && strings.TrimSpace(transcript) != "" {
		if d, dErr := llmHelper.DistillTopic(ctx, topicTitle, transcript); dErr == nil {
			s.sag2Mu.Lock()
			s.sag2LLMCB.recordSuccess()
			s.sag2Mu.Unlock()
			distilled = d
			usedLLM = true
		} else {
			s.sag2Mu.Lock()
			s.sag2LLMCB.recordFailure(s.now())
			s.sag2Mu.Unlock()
			obs.Logger(ctx).Warn("sediment llm distill failed; using deterministic fallback", "thread_id", thread.ID, "err", dErr)
		}
	}
	if !usedLLM {
		distilled = buildDeterministicDistillation(topicTitle, turns, linkedMatter)
	}

	now := s.now()
	slug := SedimentThreadSlug(thread.ID)
	body := formatSedimentArchiveMarkdown(distilled, thread, linkedMatter, now)

	doc, err := s.brain.WriteDoc(ctx, scope, domain.BrainDoc{
		SpaceID:    thread.SpaceID,
		Category:   "archive",
		Slug:       slug,
		Title:      distilled.Title,
		Visibility: domain.VisibilitySpace,
		Body:       body,
	})
	if err != nil {
		return SedimentThreadResult{}, fmt.Errorf("engine.sediment.write_brain: %w", err)
	}

	createdSugs := make([]domain.OwnerProfileSuggestion, 0, len(distilled.OwnerSuggestions))
	for _, hint := range distilled.OwnerSuggestions {
		if strings.TrimSpace(hint.ProposedText) == "" {
			continue
		}
		sug, sErr := s.AddOwnerSuggestion(ctx, scope, domain.OwnerProfileSuggestion{
			Field:          normalizeSuggestionField(hint.Field),
			ProposedText:   strings.TrimSpace(hint.ProposedText),
			Reason:         strings.TrimSpace(hint.Reason),
			SourceThreadID: thread.ID,
		})
		if sErr == nil {
			createdSugs = append(createdSugs, sug)
		}
	}

	archived := false
	if archiveAfter && thread.Kind != domain.ThreadKindMain {
		if linkedMatter != nil && linkedMatter.State != domain.MatterStateDone && linkedMatter.State != domain.MatterStateCanceled {
			if _, mErr := s.MoveMatter(ctx, scope, linkedMatter.ID, domain.MatterStateDone, "Archived from thread"); mErr != nil {
				obs.Logger(ctx).Warn("close linked matter during thread archive failed", "matter_id", linkedMatter.ID, "err", mErr)
			}
		}
		if thread.State != domain.ThreadStateArchived {
			st := domain.ThreadStateArchived
			if _, uErr := s.UpdateThread(ctx, scope, thread.ID, UpdateThreadInput{State: &st, SkipAutoSediment: true}); uErr == nil {
				archived = true
			}
		} else {
			archived = true
		}
	}

	cascaded := 0
	if archiveAfter && cascadeChildren && thread.Kind != domain.ThreadKindMain {
		cascaded = s.archiveDescendantStreams(ctx, scope, thread.ID, linkedMatter)
	}

	return SedimentThreadResult{
		ArchivePath:           doc.Path,
		Title:                 doc.Title,
		Summary:               distilled.Summary,
		UsedLLM:               usedLLM,
		ThreadArchived:        archived,
		CascadedArchivedCount: cascaded,
		SuggestionsCreated:    createdSugs,
	}, nil
}

// archiveDescendantStreams walks all Matters/Threads descended from rootThreadID (via origin_thread_id
// or parent_matter_id), closes non-terminal descendant Matters to done, and archives their Threads.
func (s *Service) archiveDescendantStreams(ctx context.Context, scope domain.AuthScope, rootThreadID string, rootMatter *domain.Matter) int {
	matters, err := s.store.Matters().ListMatters(ctx, scope, domain.MatterFilter{Limit: 500})
	if err != nil || len(matters) == 0 {
		return 0
	}
	byParentThread := make(map[string][]domain.Matter)
	byParentMatter := make(map[string][]domain.Matter)
	for _, m := range matters {
		if ot := strings.TrimSpace(m.OriginThreadID); ot != "" {
			byParentThread[ot] = append(byParentThread[ot], m)
		}
		if pm := strings.TrimSpace(m.ParentMatterID); pm != "" {
			byParentMatter[pm] = append(byParentMatter[pm], m)
		}
	}

	seenThreads := map[string]bool{strings.TrimSpace(rootThreadID): true}
	seenMatters := map[string]bool{}
	threadQueue := []string{strings.TrimSpace(rootThreadID)}
	var matterQueue []string
	if rootMatter != nil && strings.TrimSpace(rootMatter.ID) != "" {
		seenMatters[rootMatter.ID] = true
		matterQueue = append(matterQueue, rootMatter.ID)
	}

	var descendants []domain.Matter
	for len(threadQueue) > 0 || len(matterQueue) > 0 {
		var nextBatch []domain.Matter
		if len(threadQueue) > 0 {
			tid := threadQueue[0]
			threadQueue = threadQueue[1:]
			nextBatch = append(nextBatch, byParentThread[tid]...)
		}
		if len(matterQueue) > 0 {
			mid := matterQueue[0]
			matterQueue = matterQueue[1:]
			nextBatch = append(nextBatch, byParentMatter[mid]...)
		}
		for _, child := range nextBatch {
			if seenMatters[child.ID] {
				continue
			}
			seenMatters[child.ID] = true
			descendants = append(descendants, child)
			matterQueue = append(matterQueue, child.ID)
			if ct := strings.TrimSpace(child.ThreadID); ct != "" && !seenThreads[ct] {
				seenThreads[ct] = true
				threadQueue = append(threadQueue, ct)
			}
		}
	}

	archivedCount := 0
	for _, child := range descendants {
		changed := false
		if child.State != domain.MatterStateDone && child.State != domain.MatterStateCanceled {
			if _, mErr := s.MoveMatter(ctx, scope, child.ID, domain.MatterStateDone, "Cascade archived with parent thread"); mErr != nil {
				obs.Logger(ctx).Warn("cascade close descendant matter failed", "matter_id", child.ID, "err", mErr)
			} else {
				changed = true
			}
		}
		if ct := strings.TrimSpace(child.ThreadID); ct != "" {
			if th, tErr := s.store.Threads().GetThread(ctx, scope, ct); tErr == nil && th.Kind != domain.ThreadKindMain && th.State != domain.ThreadStateArchived {
				st := domain.ThreadStateArchived
				if _, uErr := s.UpdateThread(ctx, scope, ct, UpdateThreadInput{State: &st, SkipAutoSediment: true}); uErr == nil {
					changed = true
				}
			}
		}
		if changed {
			archivedCount++
		}
	}
	return archivedCount
}

func normalizeSuggestionField(field string) string {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "location", "timezone", "active_projects", "preferences":
		return strings.ToLower(strings.TrimSpace(field))
	default:
		return "preferences"
	}
}

func buildSedimentTranscript(turns []domain.Turn, matter *domain.Matter) string {
	var b strings.Builder
	if matter != nil && strings.TrimSpace(matter.ContextPack.Intent) != "" {
		fmt.Fprintf(&b, "[Matter Intent] %s\n", strings.TrimSpace(matter.ContextPack.Intent))
		for _, d := range matter.ContextPack.Directives {
			fmt.Fprintf(&b, "- Directive: %s\n", d.Text)
		}
		for _, p := range matter.ContextPack.Pitfalls {
			fmt.Fprintf(&b, "- Pitfall: %s -> %s\n", p.Tried, p.FailedBecause)
		}
		b.WriteString("\n")
	}
	for _, t := range turns {
		if u := strings.TrimSpace(t.UserText); u != "" {
			fmt.Fprintf(&b, "User (#%d): %s\n", t.Seq, truncateRunes(u, 600))
		}
		if a := strings.TrimSpace(t.AssistantText); a != "" {
			fmt.Fprintf(&b, "Assistant (#%d): %s\n", t.Seq, truncateRunes(a, 900))
		}
	}
	return strings.TrimSpace(b.String())
}

func buildDeterministicDistillation(title string, turns []domain.Turn, matter *domain.Matter) DistilledTopic {
	out := DistilledTopic{
		Title:   title,
		Aliases: []string{title},
	}
	if matter != nil {
		if strings.TrimSpace(matter.ContextPack.Intent) != "" {
			out.Summary = truncateRunes(strings.TrimSpace(matter.ContextPack.Intent), 320)
		}
		for _, d := range matter.ContextPack.Directives {
			out.Decisions = append(out.Decisions, d.Text)
		}
		for _, p := range matter.ContextPack.Pitfalls {
			out.Pitfalls = append(out.Pitfalls, fmt.Sprintf("%s（失败原因：%s）", p.Tried, p.FailedBecause))
		}
	}
	if len(turns) > 0 {
		last := turns[len(turns)-1]
		reply := strings.TrimSpace(last.AssistantText)
		if reply == "" {
			reply = strings.TrimSpace(last.UserText)
		}
		if out.Summary == "" {
			out.Summary = truncateRunes(reply, 360)
		} else if reply != "" {
			out.Summary += "\n\n最终进展：" + truncateRunes(reply, 260)
		}
	}
	if out.Summary == "" {
		out.Summary = "该话题已归档沉降至知识库。"
	}
	return out
}

func formatSedimentArchiveMarkdown(d DistilledTopic, th domain.Thread, matter *domain.Matter, now time.Time) string {
	var b strings.Builder
	if len(d.Aliases) > 0 {
		fmt.Fprintf(&b, "aliases: [%s]\n\n", strings.Join(d.Aliases, ", "))
	}
	b.WriteString("## 结论摘要\n")
	b.WriteString(strings.TrimSpace(d.Summary) + "\n\n")
	if len(d.Decisions) > 0 {
		b.WriteString("## 关键决策\n")
		for _, item := range d.Decisions {
			fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(item))
		}
		b.WriteString("\n")
	}
	if len(d.Pitfalls) > 0 {
		b.WriteString("## 踩坑与约束\n")
		for _, item := range d.Pitfalls {
			fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(item))
		}
		b.WriteString("\n")
	}
	b.WriteString("## 来源索引\n")
	fmt.Fprintf(&b, "- Thread ID: `%s`\n", th.ID)
	if matter != nil {
		fmt.Fprintf(&b, "- Matter ID: `%s` (%s)\n", matter.ID, matter.State)
	}
	fmt.Fprintf(&b, "- Sedimented At: %s\n", now.UTC().Format(time.RFC3339))
	return b.String()
}
