package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	maxOwnerPreferencesRunes = 2400
	maxOwnerProjectsRunes    = 1600
	maxDispatchPlaybookRunes = 1600
)

// GetOwnerProfile loads the compact L0 OwnerProfile from brain/me/profile.md.
// Returns a clean zero-value default with Asia/Shanghai timezone when not yet initialized.
func (s *Service) GetOwnerProfile(ctx context.Context, scope domain.AuthScope) (domain.OwnerProfile, error) {
	out := domain.OwnerProfile{
		Timezone: defaultLocalTimezone(),
	}
	if s.brain == nil {
		return out, nil
	}
	doc, err := s.brain.ReadDoc(ctx, scope, domain.OwnerProfileBrainPath, domain.VisibilityPrivate)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return out, nil
		}
		return out, err
	}
	parsed := parseOwnerProfileMarkdown(doc.Body)
	if parsed.Timezone == "" {
		parsed.Timezone = out.Timezone
	}
	parsed.UpdatedAt = doc.UpdatedAt
	return parsed, nil
}

// SaveOwnerProfile persists OwnerProfile as clean, Git-tracked Markdown in brain/me/profile.md.
func (s *Service) SaveOwnerProfile(ctx context.Context, scope domain.AuthScope, in domain.OwnerProfile) (domain.OwnerProfile, error) {
	clean := domain.OwnerProfile{
		Name:             strings.TrimSpace(in.Name),
		Location:         strings.TrimSpace(in.Location),
		Timezone:         strings.TrimSpace(in.Timezone),
		Preferences:      truncateRunes(strings.TrimSpace(in.Preferences), maxOwnerPreferencesRunes),
		ActiveProjects:   truncateRunes(strings.TrimSpace(in.ActiveProjects), maxOwnerProjectsRunes),
		DispatchPlaybook: truncateRunes(strings.TrimSpace(in.DispatchPlaybook), maxDispatchPlaybookRunes),
		UpdatedAt:        s.now(),
	}
	if clean.Timezone == "" {
		clean.Timezone = defaultLocalTimezone()
	}
	if _, err := time.LoadLocation(clean.Timezone); err != nil {
		return domain.OwnerProfile{}, fmt.Errorf("invalid timezone %q: %w", clean.Timezone, domain.ErrInvalidInput)
	}
	if s.brain == nil {
		return clean, nil
	}
	body := formatOwnerProfileMarkdown(clean)
	doc, err := s.brain.WriteDoc(ctx, scope, domain.BrainDoc{
		Path:       domain.OwnerProfileBrainPath,
		SpaceID:    domain.DefaultSpaceID,
		Category:   "me",
		Visibility: domain.VisibilityPrivate,
		Title:      "Owner Profile",
		Body:       body,
	})
	if err != nil {
		return domain.OwnerProfile{}, fmt.Errorf("engine.save_owner_profile: %w", err)
	}
	clean.UpdatedAt = doc.UpdatedAt
	return clean, nil
}

// BuildL0StaticContext assembles the strictly ordered, byte-stable 3-block L0 context kernel projected
// via Harness native instruction channels (claude --append-system-prompt-file, agy .agents/rules/,
// codex developer_instructions). Pass includeSoul=true for user-facing Turn Runs and includeSoul=false
// for background child Step Runs so Blocks 1+2 remain a byte-identical Prefix Prompt Cache hit.
func BuildL0StaticContext(owner domain.OwnerProfile, maskCtx *ChannelMaskWithDocs, includeSoul bool) string {
	var baseSections []string

	var ownerLines []string
	if owner.Name != "" {
		ownerLines = append(ownerLines, "- Owner Name: "+owner.Name)
	}
	if owner.Location != "" {
		ownerLines = append(ownerLines, "- Base Location: "+owner.Location)
	}
	if owner.Timezone != "" {
		ownerLines = append(ownerLines, "- Timezone: "+owner.Timezone)
	}
	if owner.Preferences != "" {
		ownerLines = append(ownerLines, "\n### Collaboration & Engineering Guardrails\n"+owner.Preferences)
	}
	if owner.ActiveProjects != "" {
		ownerLines = append(ownerLines, "\n### Active Projects Index\n"+owner.ActiveProjects)
	}
	if owner.DispatchPlaybook != "" {
		ownerLines = append(ownerLines, "\n### Multi-Step Dispatch Playbook\n"+owner.DispatchPlaybook)
	}
	if len(ownerLines) > 0 {
		baseSections = append(baseSections, "## Owner Kernel (L0 Static)\n"+strings.Join(ownerLines, "\n"))
	}
	baseSections = append(baseSections, BuildAlexCorePolicyMarkdown())
	baseL0 := strings.Join(baseSections, "\n\n")

	var rulesMD, soulMD, displayName string
	if maskCtx != nil {
		if includeSoul || maskCtx.Mask.PassRulesToSteps {
			rulesMD = BuildMaskRulesBlock(maskCtx)
		}
		soulMD = maskCtx.SoulMarkdown
		displayName = maskCtx.Mask.DisplayName
	}
	return BuildStaticL0Markdown(baseL0, rulesMD, soulMD, displayName, includeSoul)
}

// BuildL3TurnMetaTail formats the ephemeral per-turn runtime header appended strictly to the
// TAIL of the current user message so earlier L0/L1/L2 Prefix Prompt Cache remains 100% intact.
func BuildL3TurnMetaTail(now time.Time, timezone, sourceChannel, sourceActor, spaceID, nodeID string) string {
	tz := strings.TrimSpace(timezone)
	if tz == "" {
		tz = defaultLocalTimezone()
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
		tz = "UTC"
	}
	localNow := now.In(loc)
	weekday := localNow.Weekday().String()
	parts := []string{
		fmt.Sprintf("time=%s (%s, %s)", localNow.Format("2006-01-02 15:04:05 -07:00"), weekday, tz),
	}
	if cleanSpace := strings.TrimSpace(spaceID); cleanSpace != "" {
		parts = append(parts, "space="+cleanSpace)
	}
	if cleanSrc := strings.TrimSpace(sourceChannel); cleanSrc != "" {
		parts = append(parts, "channel="+cleanSrc)
	} else {
		parts = append(parts, "channel=web")
	}
	if cleanActor := strings.TrimSpace(sourceActor); cleanActor != "" {
		parts = append(parts, "sender="+cleanActor)
	}
	if cleanNode := strings.TrimSpace(nodeID); cleanNode != "" {
		parts = append(parts, "node="+cleanNode)
	}
	return "[Turn Context: " + strings.Join(parts, " · ") + "]"
}

func (s *Service) buildL0StaticContext(ctx context.Context, scope domain.AuthScope, maskCtx *ChannelMaskWithDocs, includeSoul bool) string {
	owner, err := s.GetOwnerProfile(ctx, scope)
	if err != nil {
		owner = domain.OwnerProfile{}
	}
	return BuildL0StaticContext(owner, maskCtx, includeSoul)
}

func (s *Service) buildL3TurnMetaTail(ctx context.Context, scope domain.AuthScope, now time.Time, sourceChannel, sourceActor, spaceID, nodeID string) string {
	tz := defaultLocalTimezone()
	if owner, err := s.GetOwnerProfile(ctx, scope); err == nil && owner.Timezone != "" {
		tz = owner.Timezone
	}
	return BuildL3TurnMetaTail(now, tz, sourceChannel, sourceActor, spaceID, nodeID)
}

// prepareMatterL0L3 aligns Step/DAG/Handoff dispatches with Thread turn dispatches by loading
// the byte-stable L0 owner+agent static context for Harness native projection and appending the
// ephemeral L3 metadata footer strictly at the end of effectivePrompt (skipping mock runs).
func (s *Service) prepareMatterL0L3(
	ctx context.Context,
	scope domain.AuthScope,
	matter domain.Matter,
	harnessID, nodeID, prompt string,
	now time.Time,
) (staticL0, effectivePrompt string) {
	effectivePrompt = prompt
	if harnessID == "" || harnessID == "mock" {
		return "", effectivePrompt
	}
	var maskCtx *ChannelMaskWithDocs
	if matter.ThreadID != "" {
		if th, err := s.store.Threads().GetThread(ctx, scope, matter.ThreadID); err == nil && th.OriginMaskID != "" {
			if resolved, aErr := s.resolveThreadMask(ctx, scope, th.OriginMaskID); aErr == nil {
				maskCtx = resolved
			}
		}
	}
	// Child Step/DAG/Handoff runs omit Block 3 (soul.md) so Blocks 1+2 match the parent Turn prefix byte-for-byte.
	staticL0 = s.buildL0StaticContext(ctx, scope, maskCtx, false)
	sourceChannel := strings.TrimSpace(matter.SourceChannel)
	if sourceChannel == "" {
		sourceChannel = "engine"
	}
	if l3Tail := s.buildL3TurnMetaTail(ctx, scope, now, sourceChannel, matter.SourceActor, matter.SpaceID, nodeID); l3Tail != "" {
		effectivePrompt = strings.TrimRight(effectivePrompt, "\n") + "\n\n" + l3Tail
	}
	return staticL0, effectivePrompt
}

// ListOwnerSuggestions returns pending (and recent resolved) L0 profile evolution proposals.
func (s *Service) ListOwnerSuggestions(ctx context.Context, scope domain.AuthScope) ([]domain.OwnerProfileSuggestion, error) {
	if s.brain == nil {
		return []domain.OwnerProfileSuggestion{}, nil
	}
	doc, err := s.brain.ReadDoc(ctx, scope, domain.OwnerSuggestionsBrainPath, domain.VisibilityPrivate)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return []domain.OwnerProfileSuggestion{}, nil
		}
		return nil, err
	}
	var list []domain.OwnerProfileSuggestion
	if err := json.Unmarshal([]byte(doc.Body), &list); err != nil {
		return []domain.OwnerProfileSuggestion{}, nil
	}
	return list, nil
}

// AddOwnerSuggestion records a candidate L0 profile update without mutating brain/me/profile.md directly.
func (s *Service) AddOwnerSuggestion(ctx context.Context, scope domain.AuthScope, sug domain.OwnerProfileSuggestion) (domain.OwnerProfileSuggestion, error) {
	if strings.TrimSpace(sug.ProposedText) == "" {
		return domain.OwnerProfileSuggestion{}, fmt.Errorf("proposed_text required: %w", domain.ErrInvalidInput)
	}
	list, err := s.ListOwnerSuggestions(ctx, scope)
	if err != nil {
		return domain.OwnerProfileSuggestion{}, err
	}
	if sug.ID == "" {
		sug.ID = domain.NewID()
	}
	if sug.Field == "" {
		sug.Field = "preferences"
	}
	cleanText := strings.TrimSpace(sug.ProposedText)
	for _, existing := range list {
		if existing.SourceThreadID == sug.SourceThreadID &&
			existing.Field == sug.Field &&
			strings.EqualFold(strings.TrimSpace(existing.ProposedText), cleanText) {
			return existing, nil
		}
	}
	sug.ProposedText = cleanText
	sug.Status = domain.OwnerSuggestionPending
	if sug.CreatedAt.IsZero() {
		sug.CreatedAt = s.now()
	}
	list = append([]domain.OwnerProfileSuggestion{sug}, list...)
	if len(list) > 50 {
		list = list[:50]
	}
	if err := s.saveOwnerSuggestions(ctx, scope, list); err != nil {
		return domain.OwnerProfileSuggestion{}, err
	}
	return sug, nil
}

// ResolveOwnerSuggestion accepts (merging into brain/me/profile.md) or dismisses a pending L0 suggestion.
func (s *Service) ResolveOwnerSuggestion(ctx context.Context, scope domain.AuthScope, id string, accept bool) (domain.OwnerProfileSuggestion, domain.OwnerProfile, error) {
	list, err := s.ListOwnerSuggestions(ctx, scope)
	if err != nil {
		return domain.OwnerProfileSuggestion{}, domain.OwnerProfile{}, err
	}
	idx := -1
	for i := range list {
		if list[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return domain.OwnerProfileSuggestion{}, domain.OwnerProfile{}, domain.ErrNotFound
	}
	now := s.now()
	if accept {
		list[idx].Status = domain.OwnerSuggestionAccepted
	} else {
		list[idx].Status = domain.OwnerSuggestionDismissed
	}
	list[idx].ResolvedAt = &now

	profile, err := s.GetOwnerProfile(ctx, scope)
	if err != nil {
		return domain.OwnerProfileSuggestion{}, domain.OwnerProfile{}, err
	}
	if accept {
		text := strings.TrimSpace(list[idx].ProposedText)
		switch list[idx].Field {
		case "location":
			profile.Location = text
		case "timezone":
			profile.Timezone = text
		case "active_projects":
			if profile.ActiveProjects == "" {
				profile.ActiveProjects = "- " + strings.TrimPrefix(text, "- ")
			} else if !strings.Contains(profile.ActiveProjects, text) {
				profile.ActiveProjects = strings.TrimRight(profile.ActiveProjects, "\n") + "\n- " + strings.TrimPrefix(text, "- ")
			}
		default:
			if profile.Preferences == "" {
				profile.Preferences = "- " + strings.TrimPrefix(text, "- ")
			} else if !strings.Contains(profile.Preferences, text) {
				profile.Preferences = strings.TrimRight(profile.Preferences, "\n") + "\n- " + strings.TrimPrefix(text, "- ")
			}
		}
		profile, err = s.SaveOwnerProfile(ctx, scope, profile)
		if err != nil {
			return domain.OwnerProfileSuggestion{}, domain.OwnerProfile{}, err
		}
	}
	if err := s.saveOwnerSuggestions(ctx, scope, list); err != nil {
		return domain.OwnerProfileSuggestion{}, domain.OwnerProfile{}, err
	}
	return list[idx], profile, nil
}

func (s *Service) saveOwnerSuggestions(ctx context.Context, scope domain.AuthScope, list []domain.OwnerProfileSuggestion) error {
	if s.brain == nil {
		return nil
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	_, err = s.brain.WriteDoc(ctx, scope, domain.BrainDoc{
		Path:       domain.OwnerSuggestionsBrainPath,
		SpaceID:    domain.DefaultSpaceID,
		Category:   "me",
		Visibility: domain.VisibilityPrivate,
		Title:      "Owner Profile Suggestions",
		Body:       string(raw),
	})
	return err
}

func defaultLocalTimezone() string {
	name := time.Local.String()
	if name == "" || name == "Local" {
		return "Asia/Shanghai"
	}
	if _, err := time.LoadLocation(name); err == nil {
		return name
	}
	return "Asia/Shanghai"
}

func formatOwnerProfileMarkdown(p domain.OwnerProfile) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", strings.ReplaceAll(p.Name, "\n", " "))
	fmt.Fprintf(&b, "location: %s\n", strings.ReplaceAll(p.Location, "\n", " "))
	fmt.Fprintf(&b, "timezone: %s\n", strings.ReplaceAll(p.Timezone, "\n", " "))
	b.WriteString("---\n\n")
	b.WriteString("## 沟通与工程红线\n")
	if p.Preferences != "" {
		b.WriteString(p.Preferences)
		b.WriteString("\n")
	}
	b.WriteString("\n## 活跃项目目录\n")
	if p.ActiveProjects != "" {
		b.WriteString(p.ActiveProjects)
		b.WriteString("\n")
	}
	if p.DispatchPlaybook != "" {
		b.WriteString("\n## 多步骤协作约定\n")
		b.WriteString(p.DispatchPlaybook)
		b.WriteString("\n")
	}
	return b.String()
}

func parseOwnerProfileMarkdown(raw string) domain.OwnerProfile {
	var out domain.OwnerProfile
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	body := text
	if strings.HasPrefix(text, "---\n") {
		if end := strings.Index(text[4:], "\n---"); end >= 0 {
			fm := text[4 : 4+end]
			body = strings.TrimSpace(text[4+end+4:])
			for _, line := range strings.Split(fm, "\n") {
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				v = strings.TrimSpace(v)
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "name":
					out.Name = v
				case "location":
					out.Location = v
				case "timezone":
					out.Timezone = v
				}
			}
		}
	}
	var curSection string
	var prefLines, projLines, playbookLines []string
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "## ") {
			h := strings.TrimSpace(strings.TrimPrefix(trim, "## "))
			hl := strings.ToLower(h)
			switch {
			case strings.Contains(h, "协作约定") || strings.Contains(hl, "playbook") || strings.Contains(hl, "dispatch"):
				curSection = "playbook"
			case strings.Contains(h, "项目") || strings.Contains(hl, "project"):
				curSection = "projects"
			default:
				curSection = "preferences"
			}
			continue
		}
		switch curSection {
		case "playbook":
			playbookLines = append(playbookLines, line)
		case "projects":
			projLines = append(projLines, line)
		default:
			prefLines = append(prefLines, line)
		}
	}
	out.Preferences = strings.TrimSpace(strings.Join(prefLines, "\n"))
	out.ActiveProjects = strings.TrimSpace(strings.Join(projLines, "\n"))
	out.DispatchPlaybook = strings.TrimSpace(strings.Join(playbookLines, "\n"))
	return out
}
