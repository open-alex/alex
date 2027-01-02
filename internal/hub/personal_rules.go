package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/larkarchive"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

type rulePreview struct {
	Rule            store.PersonalRule
	Pin             string
	At              int64
	Matches, Sample int
	Writer          *draftWriter // who would be asked now, or nobody
}

// untilStopped in place of hours keeps a delegation until the owner stops it.
const untilStopped = -1

type draftProfile struct{ ID, Name string }

// Only the scope and style of a selected profile are used. Never attach its
// tools, repositories, chat, private knowledge, or speaking identity.
func ruleProfile(ctx context.Context, h *Hub, rule *store.PersonalRule, preview bool) (string, domain.Profile, error) {
	if rule.Profile == "" {
		return "", domain.Profile{}, nil
	}
	p, e := h.store.GetProfile(ctx, rule.Profile)
	if e != nil || !p.Enabled || !preview && p.Revision != rule.ProfileVersion {
		return "", p, say.Errorf("所选档案已停用或变更，请重新预演")
	}
	if rule.Executor != "" && !profileHas(p, rule.Executor) {
		return "", p, say.Errorf("这个档案不能使用所选设备")
	}
	if len(p.Models) > 0 {
		rule.Tier = "" // it has models of its own
	}
	rule.ProfileName, rule.ProfileVersion = p.Name, p.Revision
	return "职责：" + p.Solves + "\n边界：" + p.NotFor + "\n表达：" + p.Style + "\n", p, nil
}

func overlap(a, b store.PersonalRule) bool {
	either := func(a, b string) bool { return a == "" || b == "" || a == b }
	if !either(a.Chat, b.Chat) || !either(a.Sender, b.Sender) {
		return false
	}
	// Bots only count where it was said so, and a sender picked by name is one or not.
	if a.Sender == "" && !a.Bots && b.Sender != "" && b.Bots || b.Sender == "" && !b.Bots && a.Sender != "" && a.Bots {
		return false
	}
	if a.Anchor != "" && b.Anchor != "" {
		return a.Anchor == b.Anchor
	}
	if a.Thread != "" && b.Thread != "" {
		return a.Thread == b.Thread
	}
	// A conversation-wide rule and any narrower one, or an anchor and a
	// thread that could contain it, may both match the same event.
	return true
}

// ruleScope is whose messages it is about: picked from what is in the archive, or
// those of the message it was started from.
func ruleScope(ctx context.Context, h *Hub, s store.PersonalSource, q archiveRequest, r *store.PersonalRule) (seal string, err error) {
	known, err := h.vault.PersonalKnown(ctx, s)
	if err != nil {
		return "", err
	}
	find := func(kind, id string) (larkarchive.Name, bool) {
		i := slices.IndexFunc(known, func(n larkarchive.Name) bool { return n.Kind == kind && n.ID == id })
		if i < 0 {
			return larkarchive.Name{}, false
		}
		return known[i], true
	}
	bot := func(id string) bool {
		n, ok := find(larkarchive.NamePerson, id)
		return ok && (n.Is == "bot" || n.Is == "agent")
	}
	if q.Key == "" {
		r.Chat, r.Sender, r.Bots = q.Rule.Chat, q.Rule.Sender, q.Rule.Bots
		if r.Chat == "" && r.Sender == "" {
			return "", say.Errorf("选一个会话或一个人，不能盯着所有人的所有消息")
		}
		if _, ok := find(larkarchive.NameChat, r.Chat); r.Chat != "" && !ok {
			return "", say.Errorf("档案里没有这个会话，请重新选")
		}
		if r.Sender != "" {
			if _, ok := find(larkarchive.NamePerson, r.Sender); !ok {
				return "", say.Errorf("档案里没有这个人，请重新选")
			}
			r.Bots = bot(r.Sender)
		}
		return "", nil
	}
	seed, err := h.vault.PersonalExample(ctx, s, q.Key, h.now())
	if err != nil || seed.Metadata || seed.Sender == "" || seed.Sender == s.Binding.Account || seed.Kind != "message" || !s.Permits(seed.Record) || !seed.Incoming && !bot(seed.Sender) {
		return "", say.Errorf("请从档案选择对方发来的有效消息")
	}
	r.Chat, r.Sender, r.Bots = seed.Chat, seed.Sender, bot(seed.Sender)
	switch q.Scope {
	case "chat":
	case "thread":
		if seed.Thread == "" {
			return "", say.Errorf("这条记录没有可核实的话题编号")
		}
		r.Thread = seed.Thread
	case "reply":
		r.Anchor = seed.ID
	default:
		return "", say.Errorf("请指定跟进范围")
	}
	return domain.ComputeHash(q.Key, seed.Text, seed.Revision), nil
}

// All routing identifiers have to be in the stored source. They are never taken
// from text, from a rule that a model supplied or for somebody it never heard of.
func previewPersonalRule(ctx context.Context, h *Hub, s store.PersonalSource, q archiveRequest) (rulePreview, error) {
	var preview rulePreview
	now := h.now()
	if !s.Enabled || !s.Agent || s.Gap || s.Resuming || s.Partial != "" || s.Problem != "" || s.Updated == 0 {
		return preview, say.Errorf("这个来源现在不能建委托：先打开「收新消息」和 Agent 检索，等它恢复同步")
	}
	if q.Rule.Executor != "" {
		if _, e := h.store.GetNode(ctx, q.Rule.Executor); e != nil {
			return preview, e
		}
	}
	if q.Rule.Tier = cmp.Or(q.Rule.Tier, draftTier); !slices.Contains(validTierIDs, q.Rule.Tier) {
		return preview, say.Errorf("没有这个档位")
	}
	cfg := q.Rule
	r := store.PersonalRule{When: strings.TrimSpace(cfg.When), Profile: cfg.Profile, Tier: cfg.Tier, Executor: cfg.Executor, Label: strings.TrimSpace(cfg.Label), Instruction: strings.TrimSpace(cfg.Instruction), Hourly: cfg.Hourly, Once: cfg.Once, DelaySeconds: cfg.DelaySeconds}
	if r.Instruction == "" || len(r.Instruction) > 2000 || len(r.When) > 1000 || len(r.Label) > 180 || r.DelaySeconds < 0 || r.DelaySeconds > 3600 || r.Hourly < 1 || r.Hourly > 20 || q.Hours != untilStopped && (q.Hours < 1 || q.Hours > 720 || r.DelaySeconds >= q.Hours*3600) {
		return preview, say.Errorf("请填写任务，期限最长 30 天或一直有效，每小时最多 1 至 20 次，等待须短于期限")
	}
	seal, e := ruleScope(ctx, h, s, q, &r)
	if e != nil {
		return preview, e
	}
	_, profile, e := ruleProfile(ctx, h, &r, true)
	if e != nil {
		return preview, e
	}
	active := 0
	for _, old := range s.Rules {
		if old.Until != 0 && old.Until <= now.UnixMilli() {
			continue
		}
		active++
		if overlap(old, r) {
			return preview, say.Errorf("与已有委托的接收范围重叠，请先接手原委托或缩小范围")
		}
	}
	if active >= 32 {
		return preview, say.Errorf("一个来源最多同时启用 32 条委托")
	}
	at := q.PreviewAt
	if q.Action == "preview-rule" {
		at = now.UnixMilli()
	}
	if at <= 0 || at > now.UnixMilli() || now.UnixMilli()-at > int64((10*time.Minute)/time.Millisecond) {
		return preview, say.Errorf("预演已过期，请重新核对")
	}
	if q.Hours != untilStopped {
		r.Until = time.UnixMilli(at).Add(time.Duration(q.Hours) * time.Hour).UnixMilli()
	}
	raw, _ := json.Marshal(r)
	preview.Rule, preview.At, preview.Writer = r, at, writerNow(ctx, h, r, profile)
	preview.Pin = domain.ComputeHash("personal-rule-v1", s.ID, s.Epoch, s.RuleEpoch, s.Binding.Pin, seal, string(raw))
	if q.Action == "preview-rule" {
		rows, e := h.vault.SearchPersonalChat(ctx, s, "", r.Chat, now)
		if e != nil {
			return preview, e
		}
		for _, item := range rows {
			preview.Sample++
			if item.Sender != s.Binding.Account && r.Matches(item.Record) {
				preview.Matches++
			}
		}
	}
	return preview, nil
}

func editDelegation(ctx context.Context, h *Hub, s *store.PersonalSource, q archiveRequest) (*rulePreview, error) {
	switch q.Action {
	case "stop":
		if q.RuleID == "" {
			return nil, say.Errorf("请选择要接手的委托")
		}
		if _, ok := s.RuleByID(q.RuleID); !ok {
			return nil, store.ErrPersonalChanged
		}
		s.Rules = slices.DeleteFunc(s.Rules, func(r store.PersonalRule) bool { return r.ID == q.RuleID })
	case "preview-rule", "rule":
		preview, e := previewPersonalRule(ctx, h, *s, q)
		if e != nil {
			return nil, e
		}
		if q.Action == "preview-rule" {
			return &preview, nil
		}
		if q.Pin != preview.Pin {
			return nil, store.ErrPersonalChanged
		}
		r := preview.Rule
		r.ID, r.Since = domain.NewID("delegate"), h.now().UnixMilli()
		s.Rules = slices.DeleteFunc(s.Rules, func(old store.PersonalRule) bool { return old.Until > 0 && old.Until <= r.Since })
		s.Rules = append(s.Rules, r)
	default:
		return nil, store.ErrPersonalChanged
	}
	s.RuleEpoch = domain.NewID("rules")
	return nil, nil
}
