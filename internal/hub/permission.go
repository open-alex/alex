package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

func tierKey(id domain.ThreadID) string { return "permission:" + string(id) }

func actualKey(id domain.SessionID) string { return "permission-actual:" + string(id) }

// defaultTier is what the owner chose in the settings, and auto until he does.
func (h *Hub) defaultTier(ctx context.Context) domain.PermissionMode {
	if tier := h.GetRuntimeConfig(ctx).DefaultPermission; tier != "" {
		return domain.PermissionMode(tier)
	}
	return domain.PermAuto
}

// tierOf is the tier the next turn gets: the one that came with it, or the one
// its conversation has, or the one from the settings. What cannot be read asks
// first.
func tierOf(ctx context.Context, h *Hub, req SendRequest) domain.PermissionMode {
	if req.PermissionMode != "" {
		return domain.NormalizePermissionMode(req.PermissionMode)
	}
	if req.ThreadID == "" {
		return h.defaultTier(ctx)
	}
	if kept, err := keptTier(ctx, h, req.ThreadID); err != nil {
		return domain.PermDefault
	} else if kept != "" {
		return kept
	}
	// Begun before conversations kept their tier.
	last, err := h.store.GetLatestSessionByThread(ctx, req.ThreadID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return h.defaultTier(ctx)
	case err != nil:
		return domain.PermDefault
	case last.PermissionMode == domain.PermPlan && startedInFeishu(ctx, h, req.ThreadID):
		// Nobody can choose a tier in Feishu. Alex itself read something there.
		return h.defaultTier(ctx)
	}
	return domain.NormalizePermissionMode(last.PermissionMode)
}

// keptTier is what the owner last had a conversation work with, empty if that is
// not on record.
func keptTier(ctx context.Context, h *Hub, id domain.ThreadID) (domain.PermissionMode, error) {
	kept, err := h.store.GetSystemState(ctx, tierKey(id))
	if errors.Is(err, sql.ErrNoRows) || err == nil && kept == "" {
		return "", nil
	}
	return domain.NormalizePermissionMode(domain.PermissionMode(kept)), err
}

// startedInFeishu tells whether a conversation is the owner's own there. In
// groups everything stays read-only.
func startedInFeishu(ctx context.Context, h *Hub, id domain.ThreadID) bool {
	th, err := h.store.GetThread(ctx, id)
	if err != nil {
		return false
	}
	chat, err := h.store.GetChat(ctx, th.ChatID)
	return err == nil && chat.Channel == "feishu" && h.localProfileAllowed(ctx, th)
}

// widens refuses a sentence that brings a wider tier than it would get without,
// unless it comes from the owner's page. A program can send one too, in the
// middle of its own turn. It has to be known by then which conversation it is for.
func widens(ctx context.Context, h *Hub, req SendRequest) error {
	asked := req.PermissionMode
	req.PermissionMode = ""
	if asked == "" || req.ownerBinding == webOwner || req.missionItemID != "" || !narrower(tierOf(ctx, h, req), asked) {
		return nil
	}
	return refusal(say.T("放宽权限只能在网页上选：新对话看设置，已有的对话看它的输入框旁边"))
}

// keepTier has a conversation go on with its tier when the settings change. Only
// a tier that the owner picked on his page with this very sentence turns it, and
// that counts from the moment he says it: a sentence that waited has done so
// already. picked is what the sentence brought, and req has what it gets.
func keepTier(ctx context.Context, h *Hub, req SendRequest, picked domain.PermissionMode, id domain.ThreadID) error {
	if req.switchedFrom != "" { // that turn goes on in the tier it began with
		return nil
	}
	tier := domain.NormalizePermissionMode(req.PermissionMode)
	if picked == "" || req.ownerBinding != webOwner || req.followup != "" {
		if kept, err := keptTier(ctx, h, id); err != nil || kept != "" {
			return nil
		}
		if req.ThreadID != "" { // begun before conversations kept their tier
			tier = tierOf(ctx, h, SendRequest{ThreadID: id})
		}
	} else if err := noteBrought(ctx, h, req, id); err != nil {
		return err
	}
	return h.store.SetSystemState(ctx, tierKey(id), string(tier))
}

// broughtTier is a tier that a sentence from the home page brought to the
// conversation Alex put it in. The owner picked it for what he said, and may not
// have thought of that conversation at all.
type broughtTier struct {
	Message string                `json:"message"` // its number, as in the record of where it went
	Was     domain.PermissionMode `json:"was"`     // what it took the place of
}

func broughtKey(id domain.ThreadID) string { return "permission-brought:" + string(id) }

// broughtTiers lists them, oldest first, since the owner last picked a tier in
// the conversation itself.
func broughtTiers(ctx context.Context, h *Hub, id domain.ThreadID) (list []broughtTier, err error) {
	raw, err := h.store.GetSystemState(ctx, broughtKey(id))
	if errors.Is(err, sql.ErrNoRows) || err == nil && raw == "" {
		return nil, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &list)
	}
	return list, err
}

func setBroughtTiers(ctx context.Context, h *Hub, id domain.ThreadID, list []broughtTier) error {
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return h.store.SetSystemState(ctx, broughtKey(id), string(raw))
}

// noteBrought is for a tier the owner just picked. It comes before the change:
// if the Hub ends in between, nothing is taken back that was not brought.
func noteBrought(ctx context.Context, h *Hub, req SendRequest, id domain.ThreadID) error {
	list, err := broughtTiers(ctx, h, id)
	if err != nil {
		return err
	}
	if n := len(list); req.placed && n > 0 && list[n-1].Message == req.ExternalMsgID {
		return nil // the Hub went away while the sentence was on its way there
	}
	if req.placed {
		return setBroughtTiers(ctx, h, id, append(list, broughtTier{req.ExternalMsgID, tierOf(ctx, h, SendRequest{ThreadID: id})}))
	}
	if len(list) == 0 {
		return nil
	}
	return setBroughtTiers(ctx, h, id, nil) // from now on it is his choice for this conversation
}

// takeBackTier leaves a conversation as if a sentence that Alex put there by
// mistake had never brought its tier. What the owner picked there since stays.
func takeBackTier(ctx context.Context, h *Hub, id domain.ThreadID, message string) error {
	if ctx.Value(holding{}) != id {
		var release func()
		ctx, release = hold(ctx, h, id)
		defer release()
	}
	list, err := broughtTiers(ctx, h, id)
	k := slices.IndexFunc(list, func(b broughtTier) bool { return b.Message == message })
	if err != nil || k < 0 {
		return err
	}
	if k+1 < len(list) {
		list[k+1].Was = list[k].Was // the next one brought its own, and that goes on
	} else if err = h.store.SetSystemState(ctx, tierKey(id), string(list[k].Was)); err != nil {
		return err
	}
	return setBroughtTiers(ctx, h, id, slices.Delete(list, k, k+1))
}

// conversationTier is the one shown on the page.
func conversationTier(ctx context.Context, h *Hub, th domain.Thread) domain.PermissionMode {
	if chat, err := h.store.GetChat(ctx, th.ChatID); err == nil && domain.IsExternalTrustDomain(chat.TrustDomain) {
		return domain.PermPlan
	}
	return tierOf(ctx, h, SendRequest{ThreadID: th.ID})
}

// noWider keeps one conversation from doing things through another that it may
// not do itself. The answer is always a tier: should the other one be given more
// room while the words wait, they do not get it.
func noWider(ctx context.Context, h *Hub, from domain.Session, to domain.ThreadID) domain.PermissionMode {
	tier := tierOf(ctx, h, SendRequest{ThreadID: to})
	if narrower(from.PermissionMode, tier) {
		tier = domain.NormalizePermissionMode(from.PermissionMode)
	}
	return tier
}

// narrower tells whether a permission allows less than another one.
func narrower(a, b domain.PermissionMode) bool {
	order := []domain.PermissionMode{domain.PermPlan, domain.PermDefault, domain.PermAuto, domain.PermBypass}
	return slices.Index(order, domain.NormalizePermissionMode(a)) < slices.Index(order, domain.NormalizePermissionMode(b))
}

// These stand in the place of a tier when a session does not work by one.
const (
	tierGranted = "granted" // the device goes by its own grant
	tierUnknown = "unknown" // its Alex is too old to know auto and takes it for ask
)

// noteTier keeps what a program really works with where that is not the tier it
// was asked for. says is nil when the device does not report it.
func noteTier(ctx context.Context, h *Hub, sess domain.Session, says *domain.PermissionMode) error {
	now := ""
	switch {
	case says == nil && sess.PermissionMode == domain.PermAuto:
		now = tierUnknown
	case says != nil && *says == "":
		now = tierGranted
	case says != nil && *says != sess.PermissionMode:
		now = string(*says)
	}
	was, err := h.store.GetSystemState(ctx, actualKey(sess.ID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if now == was {
		return nil
	}
	return h.store.SetSystemState(ctx, actualKey(sess.ID), now)
}

func tierName(mode domain.PermissionMode) string {
	switch domain.NormalizePermissionMode(mode) {
	case domain.PermPlan:
		return say.T("只读")
	case domain.PermAuto:
		return say.T("自动")
	case domain.PermBypass:
		return say.T("完全放开")
	}
	return say.T("询问")
}

// changesFreely tells whether an executor changes files on a device that is
// limited to certain directories. Codex does, and Claude in one directory at
// most. A device that does not say which is taken to let it.
func changesFreely(ctx context.Context, h *Hub, sess domain.Session) bool {
	n, err := h.store.GetNode(ctx, sess.NodeID)
	if err != nil || sess.Harness != domain.HarnessCC {
		return true
	}
	for _, on := range n.Harnesses {
		if dir, told := on.Capabilities["edits"].(string); told && on.Harness == sess.Harness {
			return dir != "" && dir == sess.CWD
		}
	}
	return true
}

// actualTier is what a session works with where that is not what its
// conversation is set to, and why.
type actualTier struct {
	Mode domain.PermissionMode `json:"mode"`
	Note string                `json:"note"`
}

// tierNote is the same in words, empty if there is nothing to say.
func tierNote(ctx context.Context, h *Hub, id domain.SessionID) string {
	sess, err := h.store.GetSession(ctx, id)
	if err != nil {
		return ""
	}
	if now := tierInEffect(ctx, h, sess); now != nil {
		return now.Note
	}
	return ""
}

func tierInEffect(ctx context.Context, h *Hub, sess domain.Session) *actualTier {
	was, err := h.store.GetSystemState(ctx, actualKey(sess.ID))
	if err != nil || was == "" {
		return nil
	}
	name, now := feishuFriendlyHarnessName(string(sess.Harness)), domain.PermissionMode(was)
	switch {
	case was == tierGranted && sess.PermissionMode == domain.PermDefault && sess.Harness != domain.HarnessPi:
		// Its own limits are all there is. The owner may count on being asked.
		if changesFreely(ctx, h, sess) {
			return &actualTier{Note: say.T("这台设备限定了目录，目录里的文件会直接改，不会先问")}
		}
		return &actualTier{Note: say.T("这台设备限定了目录，%s 在这里只能读，不会改文件，也不会来问你", name)}
	case was == tierGranted && sess.PermissionMode == domain.PermAuto && sess.Harness != domain.HarnessPi:
		return &actualTier{Note: say.T("这台设备限定了目录，按它自己的规则干活，「自动」在这里不起作用")}
	case was == tierGranted:
		return nil
	case was == tierUnknown && sess.Harness == domain.HarnessPi:
		return nil
	case was == tierUnknown && sess.Harness == domain.HarnessCodex:
		// Such an Alex lets it write in its directory without a word, even for ask.
		return &actualTier{Mode: domain.PermAuto, Note: say.T("这台设备上的 Alex 版本旧，还不会让 Codex 自己检查有风险的步骤。它在当前目录里照样直接动手。到设备页更新它")}
	case was == tierUnknown && sess.Harness == domain.HarnessAgy:
		return &actualTier{Mode: domain.PermAuto, Note: say.T("这台设备上的 Alex 版本旧，没有让 Antigravity 按「自动」启动。它改文件、跑命令照样直接做。到设备页更新它")}
	case was == tierUnknown:
		return &actualTier{Mode: domain.PermDefault, Note: say.T("这台设备上的 Alex 版本旧，还没有「自动」，现在按「询问」执行。到设备页更新它")}
	case sess.PermissionMode == domain.PermAuto && sess.Harness == domain.HarnessCC:
		return &actualTier{Mode: now, Note: say.T("Claude 这次没能进入「自动」，现在按「%s」执行。常见原因是所选模型不支持，换一个模型再试", tierName(now))}
	}
	return &actualTier{Mode: now, Note: say.T("%s 没有按这一档启动，现在按「%s」执行", name, tierName(now))}
}
