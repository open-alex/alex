package hub

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

func tierKey(id domain.ThreadID) string { return "permission:" + string(id) }

func actualKey(id domain.SessionID) string { return "permission-actual:" + string(id) }

// defaultTier is the tier shown to the owner for a new conversation.
func (h *Hub) defaultTier(ctx context.Context) domain.PermissionMode {
	return domain.PermissionMode(ownerDefaults(h.GetRuntimeConfig(ctx)).DefaultPermission)
}

// A program can call Alex from inside another turn. Only a proved request
// from the owner or work on their behalf gets full access by default.
func (h *Hub) initialTier(ctx context.Context, req SendRequest) domain.PermissionMode {
	cfg := h.GetRuntimeConfig(ctx)
	if cfg.DefaultPermission == "" && vouched(whoSays(ctx, h, req)) == "" {
		return domain.PermAuto
	}
	return domain.PermissionMode(ownerDefaults(cfg).DefaultPermission)
}

// tierOf is the tier the next turn gets: the one that came with it, or the one
// its conversation has, or the one from the settings. What cannot be read asks
// first.
func tierOf(ctx context.Context, h *Hub, req SendRequest) domain.PermissionMode {
	if req.PermissionMode != "" {
		return domain.NormalizePermissionMode(req.PermissionMode)
	}
	if req.ThreadID == "" {
		return h.initialTier(ctx, req)
	}
	if kept, err := keptTier(ctx, h, req.ThreadID); err != nil {
		return domain.PermDefault
	} else if kept != "" {
		return kept
	}
	// Begun before conversations kept their tier. Reading only was one to choose
	// then, and it stays that where he did.
	last, err := h.store.LastSaidSession(ctx, req.ThreadID)
	if errors.Is(err, sql.ErrNoRows) {
		return h.initialTier(ctx, req)
	} else if err != nil {
		return domain.PermDefault
	}
	return domain.NormalizePermissionMode(asLeft(ctx, h, last))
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

// widens refuses a sentence that brings a wider tier than it would get without,
// unless it comes from the owner's page. A program can send one too, in the
// middle of its own turn, so that what a conversation is in is not enough. It has
// to be known by then which conversation it is for.
func widens(ctx context.Context, h *Hub, req SendRequest) error {
	asked := req.PermissionMode
	req.PermissionMode = ""
	without := tierOf(ctx, h, req)
	if req.program {
		without = lesser(without, h.initialTier(ctx, req))
	}
	if asked == "" || req.ownerBinding == webOwner || req.missionItemID != "" || !narrower(without, asked) {
		return nil
	}
	return errWider
}

// fromOutside is for what a program says in a conversation. Nobody sees there what
// that one is in, so it has no more than the settings either.
func fromOutside(ctx context.Context, h *Hub, req *SendRequest) {
	if req.program && req.ThreadID != "" {
		req.placed = true
		req.PermissionMode = turnTier(ctx, h, *req, h.now())
	}
}

// keepTier has a conversation go on with its tier when the settings change. Only
// a tier that the owner picks in the conversation itself turns it, and that counts
// from the moment he says it: a sentence that waited has done so already. picked
// is what the sentence brought, and req has what it gets.
//
// An explicit pick on the owner's page also holds for a new conversation.
// Words placed in an existing conversation by Alex keep their one-turn scope.
func keepTier(ctx context.Context, h *Hub, req SendRequest, picked domain.PermissionMode, id domain.ThreadID) error {
	if req.switchedFrom != "" { // that turn goes on in the tier it began with
		return nil
	}
	if req.reading != nil && req.reading.left == "" { // not his alone any more, so it only reads from here on, see workplaceFor
		return h.store.SetSystemState(ctx, tierKey(id), string(domain.PermPlan))
	}
	tier := domain.NormalizePermissionMode(req.PermissionMode)
	once := tier == domain.PermBypass && req.ownerBinding != webOwner && (req.ThreadID == "" || beganWith(ctx, h, id, req.message))
	mine := picked != "" && req.ownerBinding == webOwner && !req.placed && req.followup == "" && req.missionItemID == "" && !once
	if kept, err := keptTier(ctx, h, id); !mine && (err != nil || kept != "") {
		return nil
	}
	was := tierOf(ctx, h, SendRequest{ThreadID: id})
	switch {
	case once:
		tier = h.defaultTier(ctx)
	case req.ThreadID == "":
		if req.reading != nil { // somebody else began it, and only read
			tier = cmp.Or(req.reading.left, tier)
		}
	case !mine: // begun before conversations kept their tier
		tier = was
	case !narrower(was, tier):
		if err := noteNarrowed(ctx, h, id); err != nil {
			return err
		}
	}
	if err := h.store.SetSystemState(ctx, tierKey(id), string(tier)); err != nil || !mine || req.ThreadID == "" || !narrower(was, tier) {
		return err
	}
	return allowMore(ctx, h, id, tier)
}

// allowMore has what Alex does there by itself go up to the tier that the owner
// has just picked in the conversation, which had less: its goal, what is put off
// and not due yet, and what he scheduled there. Nothing else raises what those are
// kept with.
func allowMore(ctx context.Context, h *Hub, id domain.ThreadID, tier domain.PermissionMode) error {
	th, err := h.store.GetThread(ctx, id)
	if err != nil {
		return err
	}
	less := []domain.PermissionMode{}
	for _, t := range []domain.PermissionMode{domain.PermPlan, domain.PermDefault, domain.PermAuto} {
		if narrower(t, tier) {
			less = append(less, t)
		}
	}
	if narrower(h.defaultTier(ctx), tier) { // which stand in where nothing is kept, see stepTier
		less = append(less, "")
	}
	return h.store.AllowMore(ctx, th.MissionID, id, tier, less)
}

// narrowedKey is when the owner last allowed less in a conversation, or in the
// settings if there is no name. What he said before that and has not begun yet
// must not begin with more.
func narrowedKey(id domain.ThreadID) string { return "permission-narrowed:" + string(id) }

// noteNarrowed comes before the change itself. Should the Hub end in between, a
// waiting sentence is held to what was allowed all along.
func noteNarrowed(ctx context.Context, h *Hub, id domain.ThreadID) error {
	return h.store.SetSystemState(ctx, narrowedKey(id), h.now().UTC().Format(time.RFC3339Nano))
}

func narrowedSince(ctx context.Context, h *Hub, id domain.ThreadID, said time.Time) bool {
	raw, err := h.store.GetSystemState(ctx, narrowedKey(id))
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	at, e := time.Parse(time.RFC3339Nano, raw)
	return err != nil || e != nil || !at.Before(said)
}

// turnTier is the tier for one sentence that is about to begin, or to wait. Empty
// means that it goes by its conversation, or a new one by the settings. said is
// when the owner said it.
//
// One that Alex found the conversation for has a tier of its own and leaves the
// one of the conversation alone. It is the one picked with it, and if there is
// none, the narrower of the one the home page shows and the one there. Whatever a
// sentence brought gives way where the owner has allowed less since.
func turnTier(ctx context.Context, h *Hub, req SendRequest, said time.Time) domain.PermissionMode {
	settings := req.placed || beganWith(ctx, h, req.ThreadID, req.message)
	tier := req.PermissionMode
	req.PermissionMode = ""
	there := tierOf(ctx, h, req)
	if req.firing != nil { // a program can write a schedule and set it off, whatever its conversation has
		return least(tier, askedWith(ctx, h, req.firing.Trigger), h.initialTier(ctx, req), there)
	}
	if req.placed && tier == "" {
		tier = lesser(h.initialTier(ctx, req), there)
	}
	if settings && narrowedSince(ctx, h, "", said) {
		tier = lesser(cmp.Or(tier, there), h.defaultTier(ctx))
	}
	if tier != "" && narrowedSince(ctx, h, req.ThreadID, said) {
		tier = lesser(tier, there)
	}
	return tier
}

// beganWith tells whether a conversation was begun with this sentence. Nothing has
// been done there before it, so it goes by the settings as they are by then.
func beganWith(ctx context.Context, h *Hub, id domain.ThreadID, message domain.MessageID) bool {
	var first domain.MessageID
	err := h.store.Reader().QueryRowContext(ctx, `SELECT id FROM messages WHERE thread_id=? AND sender_type='user' ORDER BY rowid LIMIT 1`, id).Scan(&first)
	// A sentence that waits does not stand in its conversation.
	return message != "" && (first == message || errors.Is(err, sql.ErrNoRows))
}

// foundByAlex tells the same from the record of a sentence as SendRequest.placed.
func foundByAlex(th domain.Thread, log store.Route) bool {
	return log.ID != "" && th.CreatedAt.Before(log.At)
}

// lessNow is for a turn that has waited for a slot or for its device, and is the
// tier it has to begin in if the owner allows less by now. Empty means that
// nothing changed.
func lessNow(ctx context.Context, h *Hub, next QueuedTurn) (d store.Delivery, tier domain.PermissionMode) {
	sess, err := h.store.GetSession(ctx, next.SessionID)
	turns, e := h.store.LiveTurns(ctx, next.ThreadID)
	i := slices.IndexFunc(turns, func(d store.Delivery) bool { return d.Item.ID == next.Dispatch.CommandID })
	if err != nil || e != nil || i < 0 {
		return d, ""
	}
	d = turns[i]
	// A task queued behind another turn keeps its original proof. Rechecking
	// it as a new unsigned request would send it back to the queue forever.
	req := SendRequest{ThreadID: next.ThreadID, PermissionMode: sess.PermissionMode, firing: d.Item.Firing}
	if req.firing != nil {
		req.by = speaker{Name: itself, Proved: d.Item.Proved}
	}
	// A restored turn puts its words at the end of the conversation again.
	// Their displayed times are new. Permission still goes by the original
	// request, even if the owner narrowed it while the device checked a path.
	if !next.waitedAt.IsZero() {
		req.message, req.placed = next.firstWord, next.placed
		if tier = turnTier(ctx, h, req, next.waitedAt); narrower(tier, sess.PermissionMode) {
			return d, tier
		}
		return d, ""
	}
	msgs, err := h.store.ListMessages(ctx, next.ThreadID, 40)
	k := slices.IndexFunc(msgs, func(m domain.Message) bool { return m.ID == d.Item.InputID })
	if err != nil || k < 0 {
		return d, ""
	}
	m := msgs[k]
	h.mu.Lock()
	req.message, req.placed = m.ID, h.turnPrompt[sess.ID].placed
	h.mu.Unlock()
	if th, err := h.store.GetThread(ctx, next.ThreadID); err == nil && !req.placed && m.ExternalMsgID != "" { // the Hub may have restarted
		log, _ := h.store.RouteFor(ctx, m.ExternalMsgID)
		req.placed = foundByAlex(th, log)
	}
	if tier = turnTier(ctx, h, req, m.CreatedAt); narrower(tier, sess.PermissionMode) {
		return d, tier
	}
	return d, ""
}

func recheckTier(ctx context.Context, h *Hub, next QueuedTurn) bool {
	if d, tier := lessNow(ctx, h, next); tier != "" {
		go startLess(ctx, h, next, d, tier)
		return true
	}
	return false
}

// startLess has such a turn begin anew, so that everything about it goes by the
// tier it gets. A step of a mission cannot be put together again. It is changed as
// it is, if nothing speaks against that.
func startLess(ctx context.Context, h *Hub, next QueuedTurn, d store.Delivery, tier domain.PermissionMode) {
	ctx = context.WithoutCancel(ctx)
	for _, key := range []any{holding{}, nodeReadLoopKey{}} { // whatever made room for it is not about this conversation
		ctx = context.WithValue(ctx, key, nil)
	}
	why := say.T("你收窄了权限，这一轮没有开始。还要它做，就再说一次。")
	if backInLine(ctx, h, d.Item.ID, errors.New(why), nil) {
		goOn(ctx, h, next.ThreadID, "")
		return
	}
	node, err := h.store.GetNode(ctx, next.NodeID)
	th, e := h.store.GetThread(ctx, next.ThreadID)
	sess, e2 := h.store.GetSession(ctx, next.SessionID)
	if err = cmp.Or(err, e, e2, notThere(node, next.Dispatch.Harness, tier)); err == nil && next.Dispatch.ResumeRef != "" {
		err = errors.New(why)
	}
	if err == nil {
		err = h.store.SetPermission(ctx, sess.ID, tier)
	}
	if err == nil {
		next.Dispatch.PermissionMode = tier
		_, err = noteOwnTier(ctx, h, SendRequest{PermissionMode: tier}, th, sess, d.Item.InputID)
	}
	if err != nil {
		_ = endHere(ctx, h, d, map[string]any{"message": failureReason(ctx, h, err)})
		return
	}
	h.sendPromoted(ctx, next)
}

// ranIn is the tier that the turn of a sentence had, empty if there was none.
func ranIn(ctx context.Context, h *Hub, message domain.MessageID) domain.PermissionMode {
	d, _, err := h.store.TurnFor(ctx, message)
	if err != nil {
		return ""
	}
	sess, err := h.store.GetSession(ctx, d.Item.SessionID)
	if err != nil {
		return ""
	}
	return sess.PermissionMode
}

// ownTier tells when a turn works in another tier than its conversation, which is
// the one the page shows next to the input box. Alex's own looks are no news, nor
// are its steps in getting to know him or a turn that somebody else goes on with.
func ownTier(ctx context.Context, h *Hub, req SendRequest, id domain.ThreadID) string {
	if req.directoryAuto && req.PermissionMode == domain.PermAuto {
		return say.T("这台设备限定了目录，按「自动」执行")
	}
	there := tierOf(ctx, h, SendRequest{ThreadID: id})
	if req.missionItemID != "" && req.PermissionMode == domain.PermPlan && req.reading == nil || req.onlyTool != "" || req.switchedFrom != "" || req.PermissionMode == there {
		return ""
	}
	if req.reading != nil && req.reading.busy {
		return say.T("名单里有一件正在这个目录里做。这一轮不等它，只看不改，这条对话仍是「%s」。", tierName(there))
	}
	return say.T("这一轮按「%s」执行，这条对话仍是「%s」。", tierName(req.PermissionMode), tierName(there))
}

// noteOwnTier says so in the conversation, below the sentence. One that did not get
// through goes out again, and then only the last of these lines holds.
func noteOwnTier(ctx context.Context, h *Hub, req SendRequest, th domain.Thread, sess domain.Session, said domain.MessageID) (string, error) {
	if req.taken != nil && req.taken.directoryAuto && req.PermissionMode == domain.PermAuto {
		// A successor continuing in Auto keeps the original sentence's receipt.
		return "", nil
	}
	id, text := said+"-tier", ownTier(ctx, h, req, th.ID)
	if err := h.store.DropMessage(ctx, id); err != nil || text == "" {
		return "", err
	}
	_, err := h.store.AppendMessage(ctx, domain.Message{ID: id, ChatID: th.ChatID, ThreadID: th.ID, SessionID: sess.ID, SenderType: "system", SenderID: "hub", Direction: "internal", Content: text})
	return text, err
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
	return lesser(from.PermissionMode, tierOf(ctx, h, SendRequest{ThreadID: to}))
}

// stepTier is the tier for a step that Alex takes by itself: a wait is over, a check
// has failed, the next piece of a goal is due. It has no more than the sentence that
// led to it had, nor than the conversation has by now. What it was last at there does
// not count, that may have been a look at something or one sentence with more room.
// Where the sentence is not on record, or a program sent the step, the settings stand
// in for it. What he handed over goes on in the tier of its conversation like any other
// turn, but never without all limits: he is not there to look.
func stepTier(ctx context.Context, h *Hub, step store.MissionMailboxItem) domain.PermissionMode {
	if step.AuthorID == handoverAuthor {
		step.Permission = domain.PermAuto
	}
	req := SendRequest{ThreadID: step.ThreadID, by: ofStep(step)}
	return lesser(cmp.Or(step.Permission, h.initialTier(ctx, req)), tierOf(ctx, h, req))
}

// askedWith is the same for a task that the owner asked for in a conversation. It is
// empty for one that he set up on its page.
func askedWith(ctx context.Context, h *Hub, id domain.TriggerID) domain.PermissionMode {
	tr, err := h.store.GetTrigger(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && tr.State.Permission == "" {
		return ""
	} else if err != nil {
		return domain.PermDefault
	}
	return stepTier(ctx, h, store.MissionMailboxItem{ThreadID: tr.Thread, Permission: tr.State.Permission})
}

// least is the narrowest of the tiers that are on record.
func least(tiers ...domain.PermissionMode) (least domain.PermissionMode) {
	for _, tier := range tiers {
		if least == "" {
			least = tier
		} else if tier != "" {
			least = lesser(least, tier)
		}
	}
	return least
}

func lesser(a, b domain.PermissionMode) domain.PermissionMode { return domain.Narrower(a, b) }

// narrower tells whether a permission allows less than another one.
func narrower(a, b domain.PermissionMode) bool {
	return domain.Narrower(a, b) != domain.NormalizePermissionMode(b)
}

// These stand in the place of a tier when a session does not work by one.
const (
	tierGranted = "granted" // the device goes by its own grant
	tierUnknown = "unknown" // its Alex is too old to know auto and takes it for ask
)

// noteTier keeps what a program really works with where that is not the tier it
// was asked for, and why. says is nil when the device does not report it.
func noteTier(ctx context.Context, h *Hub, sess domain.Session, says *domain.PermissionMode, why string) error {
	now := ""
	switch {
	// A later, explicit mode supersedes an earlier missing-report marker.
	case sess.PermissionMode == domain.PermBypass && (says == nil || *says == "" && why == protocol.TierUnreported) &&
		(sess.Harness == domain.HarnessAgy || sess.Harness == domain.HarnessCodex || sess.Harness == domain.HarnessCC):
		now = protocol.TierUnreported
	case says == nil && sess.PermissionMode == domain.PermAuto:
		now = tierUnknown
	case says != nil && *says == "":
		now = tierGranted
	case says != nil && *says != sess.PermissionMode:
		if now = string(*says); why != "" {
			now += " " + why
		}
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
	Unconfirmed bool                  `json:"unconfirmed,omitempty"`
	Mode        domain.PermissionMode `json:"mode"`
	Note        string                `json:"note"`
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
	mode, why, _ := strings.Cut(was, " ")
	name, now := feishu.FriendlyHarnessName(string(sess.Harness)), domain.PermissionMode(mode)
	switch {
	case was == protocol.TierUnreported:
		return &actualTier{Unconfirmed: true, Note: say.T("%s 没有回报实际权限。这条对话选择了「完全放开」，本轮是否生效尚未确认。", name)}
	case why == protocol.TierUnreviewed:
		return &actualTier{Mode: now, Note: say.T("Claude 的自动审查没有响应，这一轮改成逐条问你。你在 Claude 里放行过的步骤照样不问")}
	case why == protocol.TierOff || strings.HasPrefix(why, protocol.TierOff+"\n"):
		return &actualTier{Mode: now, Note: offNote(ctx, h, sess, strings.Split(why, "\n")[1:])}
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

// offNote says that the settings of Claude on the device forbid the tier, and where to change that. files are those
// that do, as the device found them. The ones a company puts there are not for the owner to change.
func offNote(ctx context.Context, h *Hub, sess domain.Session, files []string) string {
	device := say.T("这台设备")
	if n, err := h.store.GetNode(ctx, sess.NodeID); err == nil && n.Name != "" {
		device = say.T("「%s」", n.Name)
	}
	key := "disableAutoMode"
	if sess.PermissionMode == domain.PermBypass {
		key = "disableBypassPermissionsMode"
	}
	why := say.T("%s上的 Claude 设置关掉了「%s」，所以每一步都来问你，换模型没有用。", device, tierName(sess.PermissionMode))
	company := slices.IndexFunc(files, func(file string) bool {
		return strings.Contains(file, "managed-settings") || strings.HasSuffix(file, "remote-settings.json")
	})
	switch {
	case len(files) == 0:
		return why + say.T("没找到是哪个文件关的，多半是公司统一下发的设置，要改得找管理员，问 %s 这一项", key)
	case company >= 0:
		return why + say.T("这是公司统一下发的设置（%s 里的 %s），要改得找管理员", files[company], key)
	}
	return why + say.T("要恢复，在那台设备上打开 %s，删掉 %s 这一项，下一句就生效", strings.Join(files, say.T("、")), key)
}
