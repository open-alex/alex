package engine

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/obs"
)

// EgressFinding identifies one deterministic privacy or credential leak detected before outbound delivery.
type EgressFinding struct {
	Rule  string `json:"rule"`
	Match string `json:"match"`
}

// DefaultSharedGroupDivertNotice is the neutral placeholder posted to a shared group chat when
// deterministic egress scanning detects private environment details or credentials in an outbound reply.
const DefaultSharedGroupDivertNotice = "涉及私有环境细节，已转至你的私聊确认。"

type egressPattern struct {
	rule string
	re   *regexp.Regexp
}

var deterministicEgressPatterns = []egressPattern{
	{rule: "host_home_path", re: regexp.MustCompile(`(?i)(?:/Users/[A-Za-z0-9._-]+(?:/[^\s"'` + "`" + `<>]+)*|/home/[A-Za-z0-9._-]+(?:/[^\s"'` + "`" + `<>]+)*|~/.(?:alex|ssh|aws|claude|codex|gemini|kube|gnupg|lark-cli)(?:/[^\s"'` + "`" + `<>]+)*)`)},
	{rule: "alex_credential", re: regexp.MustCompile(`\b(?:alex_tok|alex_node|alex_ses|alex_pair)_[A-Za-z0-9_-]{8,}\b`)},
	{rule: "api_secret_token", re: regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{16,}|ghp_[A-Za-z0-9]{20,}|glpat-[A-Za-z0-9_-]{16,}|xox[baprs]-[A-Za-z0-9-]{16,}|cli_[a-f0-9]{12,})\b`)},
	{rule: "private_key_block", re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{rule: "platform_open_id", re: regexp.MustCompile(`\bou_[0-9a-f]{12,}\b`)},
	{rule: "private_ip_endpoint", re: regexp.MustCompile(`\b(?:127\.0\.0\.1:\d+|10\.\d{1,3}\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])\.\d{1,3}\.\d{1,3})\b`)},
	{rule: "system_prompt_leak", re: regexp.MustCompile(`(?i)(?:##\s+Identity\s*&\s*Speaker\s+Contract|##\s+Alex\s+Core\s+Operating\s+Policy|##\s+Audience\s+Boundary:\s+Shared\s+Group|\bspeaker=owner\b|\bchat=group\b)`)},
}

// ScanEgressLeaks runs a 0ms deterministic scan for host paths, credentials, internal IPs,
// system prompt leakage, and optional caller-supplied private terms (node hostnames, owner location).
func ScanEgressLeaks(text string, extraPrivateTerms ...string) []EgressFinding {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	var findings []EgressFinding
	seen := make(map[string]struct{})
	add := func(rule, raw string) {
		masked := maskFindingPreview(raw)
		key := rule + ":" + masked
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		findings = append(findings, EgressFinding{Rule: rule, Match: masked})
	}
	for _, pat := range deterministicEgressPatterns {
		if m := pat.re.FindString(trimmed); m != "" {
			add(pat.rule, m)
		}
	}
	lower := strings.ToLower(trimmed)
	for _, term := range extraPrivateTerms {
		clean := strings.TrimSpace(term)
		if len([]rune(clean)) < 4 {
			continue
		}
		if strings.Contains(lower, strings.ToLower(clean)) {
			add("private_env_term", clean)
		}
	}
	return findings
}

func maskFindingPreview(raw string) string {
	rs := []rune(strings.TrimSpace(raw))
	if len(rs) <= 8 {
		return "***"
	}
	if len(rs) > 24 {
		return string(rs[:6]) + "…" + string(rs[len(rs)-4:])
	}
	return string(rs[:4]) + "…" + string(rs[len(rs)-3:])
}

// collectPrivateEnvTerms gathers dynamic private environment identifiers (online Node IDs/hostnames
// and Owner Base Location) for deterministic egress leak detection without hardcoding any hostnames.
func (s *Service) collectPrivateEnvTerms(ctx context.Context, scope domain.AuthScope) []string {
	var terms []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if len([]rune(v)) < 4 {
			return
		}
		if !slices.Contains(terms, v) {
			terms = append(terms, v)
		}
	}
	if s.store != nil {
		if nodes, err := s.store.Nodes().ListNodes(ctx, scope); err == nil {
			for _, n := range nodes {
				add(n.Hostname)
				// Include distinct multi-segment node IDs (e.g. "workstation-1", "gpu-worker")
				// while skipping generic words like "node".
				if strings.Contains(n.ID, "-") || len(n.ID) >= 8 {
					add(n.ID)
				}
			}
		}
	}
	if profile, err := s.GetOwnerProfile(ctx, scope); err == nil {
		add(profile.Location)
	}
	return terms
}

// DisclosurePreviewResult reports deterministic leak findings for the alex_disclosure_preview MCP tool.
type DisclosurePreviewResult struct {
	Safe     bool            `json:"safe"`
	Findings []EgressFinding `json:"findings,omitempty"`
}

// PreviewDisclosurePrivateTerms exposes dynamic private environment terms (node hostnames/IDs,
// owner base location) for callers that need to run ScanEgressLeaks inside a transaction before
// invoking GuardSharedGroupEgress after commit.
func (s *Service) PreviewDisclosurePrivateTerms(ctx context.Context, scope domain.AuthScope) []string {
	return s.collectPrivateEnvTerms(ctx, scope)
}

// PreviewDisclosure runs the 0ms deterministic egress scanner on draftText against dynamic private
// environment identifiers so an agent running in a shared group can verify safety before replying.
func (s *Service) PreviewDisclosure(ctx context.Context, scope domain.AuthScope, draftText string) DisclosurePreviewResult {
	terms := s.collectPrivateEnvTerms(ctx, scope)
	findings := ScanEgressLeaks(draftText, terms...)
	return DisclosurePreviewResult{
		Safe:     len(findings) == 0,
		Findings: findings,
	}
}

// SendOwnerPrivateDM routes a private DM notice directly to the verified Owner via Hub SSE
// (backing the Tier-3 alex_dm_owner MCP tool and shared-group egress leak diversions).
func (s *Service) SendOwnerPrivateDM(ctx context.Context, scope domain.AuthScope, preferredChannel, title, body, threadID, matterID string) error {
	cleanBody := strings.TrimSpace(body)
	cleanTitle := strings.TrimSpace(title)
	if cleanBody == "" && cleanTitle == "" {
		return fmt.Errorf("owner dm requires title or body: %w", domain.ErrInvalidInput)
	}
	s.egressMu.RLock()
	hook := s.onOwnerDMNotice
	s.egressMu.RUnlock()
	if hook != nil {
		hook(ctx, scope, strings.TrimSpace(preferredChannel), cleanTitle, cleanBody, strings.TrimSpace(threadID), strings.TrimSpace(matterID))
	}
	if s.store != nil {
		payload, mErr := json.Marshal(map[string]any{
			"preferred_channel": strings.TrimSpace(preferredChannel),
			"title":             cleanTitle,
			"thread_id":         strings.TrimSpace(threadID),
			"matter_id":         strings.TrimSpace(matterID),
		})
		if mErr != nil {
			payload = []byte("{}")
		}
		if aErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:     domain.DefaultSpaceID,
			Visibility:  domain.VisibilityPrivate,
			Source:      "egress",
			Identity:    domain.IdentitySystem,
			Kind:        "decision.owner_dm.sent",
			ThreadID:    strings.TrimSpace(threadID),
			MatterID:    strings.TrimSpace(matterID),
			TraceID:     obs.GetCorrelation(ctx).TraceID,
			Summary:     fmt.Sprintf("Sent private DM notice to owner: %s", fallbackTitleStr(cleanTitle, "私聊通知")),
			PayloadJSON: payload,
			OccurredAt:  s.now(),
		}); aErr != nil {
			obs.Logger(ctx).Warn("append owner dm decision event failed", "err", aErr)
		}
	}
	return nil
}

// GuardSharedGroupEgress enforces the Tier-3 0ms deterministic egress checkpoint: if outbound text
// destined for a shared group contains host paths, credentials, internal IPs, node hostnames, or
// system prompt markers, it NEVER rewrites via LLM; instead it diverts the full draft to Owner DM
// and returns DefaultSharedGroupDivertNotice for the group surface.
func (s *Service) GuardSharedGroupEgress(
	ctx context.Context,
	scope domain.AuthScope,
	audience domain.Audience,
	preferredChannel, threadID, matterID, title, draftText string,
) (safeText string, diverted bool) {
	if audience != domain.AudienceSharedGroup {
		return draftText, false
	}
	terms := s.collectPrivateEnvTerms(ctx, scope)
	findings := ScanEgressLeaks(draftText, terms...)
	if len(findings) == 0 {
		return draftText, false
	}
	rules := make([]string, 0, len(findings))
	for _, f := range findings {
		if !slices.Contains(rules, f.Rule) {
			rules = append(rules, f.Rule)
		}
	}
	dmTitle := "群聊输出已拦截并转私聊确认"
	if strings.TrimSpace(title) != "" {
		dmTitle += " · " + strings.TrimSpace(title)
	}
	dmBody := fmt.Sprintf("检测到以下私有环境或敏感特征（%s），未直接发到群里，完整草稿如下：\n\n%s",
		strings.Join(rules, ", "), strings.TrimSpace(draftText))
	if dmErr := s.SendOwnerPrivateDM(ctx, scope, preferredChannel, dmTitle, dmBody, threadID, matterID); dmErr != nil {
		obs.Logger(ctx).Warn("divert shared-group draft to owner DM failed", "thread_id", threadID, "err", dmErr)
	}
	if s.store != nil {
		payload, mErr := json.Marshal(map[string]any{
			"rules":             rules,
			"findings":          findings,
			"preferred_channel": strings.TrimSpace(preferredChannel),
		})
		if mErr != nil {
			payload = []byte("{}")
		}
		if aErr := s.store.Events().AppendEvent(ctx, scope, domain.Event{
			SpaceID:     domain.DefaultSpaceID,
			Visibility:  domain.VisibilityPrivate,
			Source:      "egress",
			Identity:    domain.IdentitySystem,
			Kind:        "decision.egress.diverted",
			ThreadID:    strings.TrimSpace(threadID),
			MatterID:    strings.TrimSpace(matterID),
			TraceID:     obs.GetCorrelation(ctx).TraceID,
			Summary:     fmt.Sprintf("Diverted shared-group egress containing %s to owner DM", strings.Join(rules, ",")),
			PayloadJSON: payload,
			OccurredAt:  s.now(),
		}); aErr != nil {
			obs.Logger(ctx).Warn("append egress diversion event failed", "thread_id", threadID, "err", aErr)
		}
	}
	return DefaultSharedGroupDivertNotice, true
}
