package hub

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"

	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

const (
	noticeDelay    = 45 * time.Second // long enough to settle it on the page first
	noticeMaxRetry = 5 * time.Minute
	noticeSinceKey = "owner_notices_since"
	noticePrefix   = "notice-"
	voidPrefix     = "void-" // before the approval, in the ID of the news that an approved step never ran
)

// ownerNotices sends the owner a private Feishu card about work that waits for
// an approval or has stopped, unless a Feishu conversation already shows it, and
// about an approval that came to nothing.
//
// Each case is one outbox row, so a restart neither forgets nor repeats it. A
// row has no text, which makes a Hub from before notices skip it, and names no
// thread, because rows decide which Feishu chat a thread belongs to.
//
// When nothing can get through, all cases wait together. A case that Feishu
// turned down for what it says waits by itself.
type ownerNotices struct {
	hub     *Hub
	misses  int // attempts in a row that nothing could have got through
	why     string
	retryAt time.Time
}

// noticeState is the payload of a row.
type noticeState struct {
	ApprovalRoute *OutboxPayload   `json:"approval_route,omitempty"`
	Finding       *scheduledAnswer `json:"finding,omitempty"`
	Why           string           `json:"why,omitempty"`  // tells the page what kept the card back
	Card          string           `json:"card,omitempty"` // the card it went out on, while nobody knows whether that arrived
	Retry         time.Time        `json:"retry,omitzero"` // Feishu turned it down and gets it again then

	Topic   domain.ThreadID `json:"notice_thread,omitempty"` // when no message or approval ID identifies the conversation
	Held    bool            `json:"quiet,omitempty"`
	SentAt  time.Time       `json:"sent_at,omitzero"`
	Owner   string          `json:"notice_owner,omitempty"`
	Message string          `json:"message_id,omitempty"` // the card in Feishu, for an owner who replies to it

	Say      domain.MessageID `json:"say,omitempty"`      // it is what this message says, see askedNews
	Words    string           `json:"words,omitempty"`    // or rather that it is there to be read
	Back     bool             `json:"back,omitempty"`     // and goes to where in Feishu he asked for it
	Schedule domain.TriggerID `json:"schedule,omitempty"` // it comes from

	Asks bool   `json:"asks,omitempty"` // the card has the buttons of a question, see settleChoiceCards
	Bot  string `json:"bot,omitempty"`  // which sent it, unless it was Alex itself
}

func (s noticeState) String() string {
	b, _ := json.Marshal(s)
	return string(b)
}

// noticeGroup is one message. Its ID makes Feishu recognise a repeat.
type noticeGroup struct {
	id    string
	cases []notice
}

type notice struct {
	kind        string // a proactive category. Empty for an answer he requested.
	destination string // a goal or another page, instead of a conversation
	id          string // the approval, or the message whose turn stopped
	label       string // what happened, in a word or two
	thread      domain.ThreadID
	title       string
	node        string
	why         string
	next        string
	detail      string
	text        string // the whole message, for news that is more than a stop
	approval    *domain.Approval
	choice      *store.Choice
	answer      string           // of a scheduled task. It is the message, and no case for the owner
	old         bool             // was already waiting when notices were first switched on
	known       string           // why the owner needs no card
	missed      domain.TriggerID // the schedule that has something later to say
	recorded    bool
	row         domain.OutboxEntry
	state       noticeState
}

// path is the page that shows it. A task that never ran has no conversation.
func (c notice) path() string {
	if c.destination != "" {
		return c.destination
	}
	if c.thread == "" {
		return "/automations"
	}
	return "/c/" + string(c.thread)
}

func (c notice) save(ctx context.Context, h *Hub) {
	_, _ = h.store.UpdateOutboxPayload(ctx, c.row.ID, c.state.String())
}

func (n *ownerNotices) run(ctx context.Context) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			n.tick(ctx)
		}
	}
}

func (n *ownerNotices) tick(ctx context.Context) {
	h := n.hub
	saved, err := h.store.GetSystemState(ctx, noticeSinceKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	}
	cfg, err := readFeishuConfig(ctx, h)
	if err != nil {
		return // unread settings must not pass for a switch turned off
	}
	news, err := askedNews(ctx, h, noticesOn(cfg))
	if err != nil {
		return
	}
	if !noticesOn(cfg) {
		if saved != "" {
			_ = h.store.SetSystemState(ctx, noticeSinceKey, "")
		}
		if feishuOwnerBinding(cfg) != "" {
			n.deliver(ctx, cfg, news, false)
		}
		return
	}
	since, err := time.Parse(time.RFC3339Nano, saved)
	if err != nil {
		since = h.now().UTC()
		if h.store.SetSystemState(ctx, noticeSinceKey, since.Format(time.RFC3339Nano)) != nil {
			return
		}
	}
	waiting, err := waitingApprovals(ctx, h, since)
	if err != nil {
		return // a case that could not be read must not look settled
	}
	choices, err := waitingChoices(ctx, h, since)
	if err != nil {
		return
	}
	settleChoiceCards(ctx, h)
	window := currentDigest(ctx, h, cfg)
	stopped, err := stoppedTurns(ctx, h, since, window.IDs...)
	if err != nil {
		return
	}
	voided, err := voidedApprovals(ctx, h, since)
	if err != nil {
		return
	}
	missed, err := missedRuns(ctx, h, since)
	if err != nil {
		return
	}
	silent, err := silentNotices(ctx, h, since)
	if err != nil {
		return
	}
	if missed, err = oncePerHang(ctx, h, missed, silent); err != nil {
		return
	}
	answers, err := taskAnswers(ctx, h, since)
	if err != nil {
		return
	}
	receipts, err := handoverReceipts(ctx, h, since)
	if err != nil {
		return
	}
	extra, err := ownerEvents(ctx, h, since, cfg)
	if err != nil {
		return
	}
	people, err := waitingMessages(ctx, h, since)
	if err != nil {
		return
	}
	done, err := finishedTurns(ctx, h, since)
	if err != nil {
		return
	}
	for kind, group := range map[string][]notice{noticeDone: done, noticeApproval: waiting, noticeChoice: choices, noticeFailure: stopped, noticeBatch: receipts, noticeSchedule: missed} {
		for i := range group {
			group[i].kind = kind
		}
	}
	for i := range voided {
		voided[i].kind = noticeApproval
	}
	all := slices.Concat(waiting, choices, stopped, voided, missed, answers, receipts, news, extra, people, done)
	n.deliver(ctx, cfg, all, true)
}

// deliver sends what is not known yet. If these are all there are, a row that is not
// among them has been settled.
func (n *ownerNotices) deliver(ctx context.Context, cfg domain.FeishuConfig, list []notice, all bool) {
	h, cases := n.hub, make(map[string]notice)
	for _, c := range list {
		cases[c.id] = c
		if c.recorded {
			continue
		}
		status := "pending"
		if c.known != "" {
			status = "canceled"
		}
		recordNotice(ctx, h, c.id, status, c.known)
	}
	rows, err := h.store.ListOutbox(ctx, "pending")
	if err != nil {
		return
	}
	quiet := noticeQuiet(cfg.NoticePreferences, h.now())
	var due []notice
	for _, row := range rows {
		id, ours := strings.CutPrefix(row.IdempotencyKey, noticePrefix)
		if !ours {
			continue
		}
		c, ok := cases[id]
		_ = json.Unmarshal([]byte(row.PayloadJSON), &c.state)
		if ok && c.kind != "" && c.state.Owner != "" && c.state.Owner != feishuOwnerBinding(cfg) {
			// A new binding must not receive the old account's deferred alerts.
			_, _ = h.store.UpdateOutboxStatus(ctx, row.ID, "canceled", row.RetryCount)
			continue
		}
		if ok && c.known == "" {
			c.row = row
			if !c.recorded && c.state.Finding != nil {
				c.save(ctx, h) // keep the original binding while Feishu is away
			}
			if c.kind != "" {
				if c.state.Owner == "" {
					c.state.Owner = feishuOwnerBinding(cfg)
					c.save(ctx, h)
				}
				if noticeMuted(cfg.NoticePreferences, c.kind) {
					continue
				}
				if quiet {
					if !c.state.Held {
						c.state.Held = true
						c.save(ctx, h)
					}
					continue
				}
				c.old = c.old || c.state.Held
			}
			if !h.now().Before(c.state.Retry) {
				due = append(due, c)
			}
		} else if ok || all && c.state.Say == "" { // news can have come in since the list was made
			_, _ = h.store.UpdateOutboxPayload(ctx, row.ID, noticeState{Why: c.known, Schedule: c.missed}.String())
			_, _ = h.store.UpdateOutboxStatus(ctx, row.ID, "canceled", row.RetryCount)
		}
	}
	h.feishuMgr.mu.Lock()
	client := h.feishuMgr.activeClient
	h.feishuMgr.mu.Unlock()
	if client == nil || len(due) == 0 {
		return
	}
	if !h.now().Before(n.retryAt) {
		window := currentDigest(ctx, h, cfg)
		n.send(ctx, client, cfg.OwnerOpenID, due, window.active(cases, cfg.NoticePreferences)...)
		return
	}
	for _, c := range due { // the next attempt can be minutes away
		if c.state.Why != n.why {
			c.state.Why = n.why
			c.save(ctx, h)
		}
	}
}

func noticesOn(cfg domain.FeishuConfig) bool {
	return feishuOwnerBinding(cfg) != "" && cfg.PrivateNoticesOn()
}

func (n *ownerNotices) send(ctx context.Context, client *feishu.OpenLarkClient, owner string, due []notice, previous ...notice) {
	h := n.hub
	target := feishu.ReplyTarget{ChatID: "open_id:" + owner, ChatType: "p2p", WebBaseURL: webBase(h), LinkOpenMode: feishu.LinkOpenSidebarSemi}
	for queue := groupNotices(due); len(queue) > 0; {
		card := queue[0]
		queue = queue[1:]
		cfg, readErr := readFeishuConfig(ctx, h)
		if readErr != nil || cfg.OwnerOpenID != owner || !stillWanted(ctx, h, cfg, card) {
			continue // a preference may have changed while the previous card was in flight
		}
		to := backTo(ctx, h, card.cases[0], target)
		for _, c := range card.cases { // even a crash must not send it as something new
			if f := c.state.Finding; f != nil {
				f.Route.ChatID, f.Route.ChatType, f.Route.ReplyTo, f.Route.FeishuThreadID = to.ChatID, to.ChatType, to.OriginMessageID, to.FeishuThreadID
			}
			c.state.Card = card.id
			c.save(ctx, h)
		}
		sent, err := dispatchNotice(ctx, h, client, cfg, to, card, previous)
		ctx := context.WithoutCancel(ctx)
		refused := turnedDown(err)
		if err == nil || refused {
			n.misses = 0
		}
		if err == nil {
			for _, c := range card.cases {
				c.state.Message, c.state.Asks = sent, c.choice != nil && card.id == c.id
				if c.kind != "" {
					c.state.SentAt, c.state.Owner = h.now(), feishuOwnerBinding(cfg)
					if c.destination != "" || strings.HasPrefix(c.id, "last-") {
						c.state.Topic = c.thread
					}
				}
				if c.approval != nil && card.id == c.id && to.ChatType == "p2p" {
					c.state.ApprovalRoute = &OutboxPayload{ChatID: to.ChatID, ChatType: to.ChatType, OwnerScope: feishuOwnerBinding(h.GetFeishuConfig(ctx))}
				}
				c.save(ctx, h)
				_, _ = h.store.UpdateOutboxStatus(ctx, c.row.ID, "sent", c.row.RetryCount)
				if c.state.Back { // he asked there and got it there, the page need not call him
					setSeen(ctx, h, c.thread)
				}
			}
			continue
		}
		if refused && len(card.cases) > 1 { // one of them is to blame, the others can still go
			for _, c := range card.cases {
				queue = append(queue, noticeGroup{c.id, []notice{c}})
			}
			continue
		}
		why := sendProblem(err)
		for _, c := range card.cases {
			c.state.Why = why
			switch {
			case refused:
				c.state.Card, c.state.Retry = "", h.now().Add(noticePause(c.row.RetryCount))
				_, _ = h.store.UpdateOutboxStatus(ctx, c.row.ID, "pending", c.row.RetryCount+1)
			case feishu.MayHaveArrived(err):
				c.state.Card = card.id
			}
			c.save(ctx, h)
		}
		if !refused {
			n.why, n.retryAt = why, h.now().Add(noticePause(n.misses))
			n.misses++
			return
		}
	}
}

// backTo is the topic or the chat in Feishu where the owner asked for something. If it
// cannot be had, because he took his message back, say, his private chat will do.
func backTo(ctx context.Context, h *Hub, c notice, private feishu.ReplyTarget) feishu.ReplyTarget {
	if p, ok := feishuRoute(ctx, h, c.thread); c.state.Back && c.state.Retry.IsZero() && ok && p.ChatType == "p2p" && p.BotScope == "" {
		private.ChatID, private.OriginMessageID, private.FeishuThreadID, private.ThreadID = p.ChatID, p.ReplyTo, p.FeishuThreadID, string(c.thread)
	}
	return private
}

func noticePause(misses int) time.Duration {
	return min(noticeMaxRetry, 10*time.Second<<min(misses, 5))
}

// groupNotices spreads cases over cards. A case stays on the card that may have
// arrived, and one that was turned down goes alone.
func groupNotices(due []notice) (out []noticeGroup) {
	var fresh, held []noticeGroup
	var all noticeGroup
	merge := false
	for _, c := range due {
		single := noticeGroup{c.id, []notice{c}}
		if i := slices.IndexFunc(held, func(g noticeGroup) bool { return g.id == c.state.Card }); i >= 0 {
			held[i].cases = append(held[i].cases, c)
		} else if c.state.Card != "" {
			held = append(held, noticeGroup{c.state.Card, single.cases})
		} else if !c.state.Retry.IsZero() || c.answer != "" {
			held = append(held, single)
		} else {
			fresh = append(fresh, single)
			all.id, all.cases = domain.ComputeHash(all.id, c.id), append(all.cases, c)
			merge = merge || c.old
		}
	}
	if len(fresh) > 3 || (merge || all.passive()) && len(fresh) > 1 {
		fresh = []noticeGroup{all}
	}
	return append(fresh, held...)
}

func sendNotice(ctx context.Context, h *Hub, client *feishu.OpenLarkClient, target feishu.ReplyTarget, card noticeGroup) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c := card.cases[0]
	if c.answer != "" {
		return sendFinding(ctx, h, client, target, c)
	}
	if card.id == c.id && c.approval != nil {
		return h.feishuLive.sendApprovalCard(ctx, h.feishuLive.trackApproval(*c.approval, client, target), c.title)
	}
	if card.id == c.id && c.choice != nil {
		return client.SendInteractiveCard(ctx, target, choiceCard(h, *c.choice, client.Brand()), noticePrefix+card.id)
	}
	return client.SendInteractiveCard(ctx, target, privateNoticeCard(card, target, client), noticePrefix+card.id)
}

func privateNoticeCard(card noticeGroup, target feishu.ReplyTarget, client *feishu.OpenLarkClient) map[string]any {
	link := func(c notice, label string) string {
		if target.WebBaseURL == "" {
			return ""
		}
		url := strings.TrimRight(target.WebBaseURL, "/") + c.path()
		return fmt.Sprintf("[%s](%s)", label, feishu.WrapAppLink(url, target.WebBaseURL, client.Brand(), target.LinkOpenMode))
	}
	for i := range card.cases {
		card.cases[i].text = feishu.RewriteMarkdownAppLinks(card.cases[i].text, target.WebBaseURL, client.Brand(), target.LinkOpenMode)
	}
	return noticeCard(card, link)
}

func noticeCard(card noticeGroup, link func(c notice, label string) string) map[string]any {
	cases := card.cases
	var elements []map[string]any
	add := func(size, text string) {
		elements = append(elements, map[string]any{"tag": "markdown", "content": text, "text_size": size, "margin": "2px 0px 2px 0px"})
	}
	summary := say.T("%s：%s", cases[0].label, feishu.TruncatePlain(cases[0].title, 64))
	open := func(c notice) string {
		if c.kind == noticeMessage {
			return link(c, say.T("看原话和建议回复"))
		}
		if strings.HasPrefix(c.destination, "/nodes/") {
			return link(c, say.T("打开设备页"))
		}
		if c.destination != "" {
			return link(c, say.T("查看进度"))
		}
		if c.thread == "" {
			return link(c, say.T("打开「自动化」页"))
		}
		return link(c, say.T("打开对话"))
	}
	if c := cases[0]; card.id == c.id && c.text != "" {
		add("normal_v2", fmt.Sprintf("**%s**  <text_tag color='neutral'>%s</text_tag>", feishu.EscapeInlineMD(feishu.TruncatePlain(c.title, 72)), c.label))
		add("normal_v2", c.text)
		if to := open(c); to != "" {
			add("normal_v2", to)
		}
	} else if card.id == c.id {
		page := say.T("在 Alex 里打开这条对话")
		if strings.HasPrefix(c.destination, "/nodes/") {
			page = say.T("在设备页")
		} else if c.destination != "" {
			page = say.T("在进度页")
		} else if c.thread == "" {
			page = say.T("在「自动化」页")
		}
		next := strings.Replace(c.next, "%s", cmp.Or(open(c), page), 1)
		add("normal_v2", fmt.Sprintf("**%s**  <text_tag color='neutral'>%s</text_tag>", feishu.EscapeInlineMD(feishu.TruncatePlain(c.title, 72)), c.label))
		add("normal_v2", say.T("原因：%s\n下一步：%s", c.why, next))
		foot := c.node
		if c.detail != "" {
			foot += " · " + c.detail
		}
		if foot != "" {
			add("x-small", "<font color='grey'>"+feishu.EscapeInlineMD(foot)+"</font>")
		}
	} else {
		finished := 0
		for _, c := range cases {
			if c.kind == noticeDone {
				finished++
			}
		}
		switch finished {
		case 0:
			summary = say.T("有 %d 件事在等你", len(cases))
		case len(cases):
			summary = say.T("%d 件事做完了", len(cases))
		default:
			summary = say.T("%d 件事做完了，%d 件在等你", finished, len(cases)-finished)
		}
		add("normal_v2", "**"+summary+"**")
		for i, c := range cases {
			if i == 10 {
				add("normal_v2", say.T("还有 %d 件，在 Alex 里看。", len(cases)-i))
				break
			}
			title, about := c.title, strings.TrimPrefix(c.node+" · "+c.why, " · ")
			if c.approval != nil {
				title, about = approvalStep(*c.approval), about+" · "+feishu.TruncatePlain(c.title, 40)
			} else if c.choice != nil {
				title, about = c.choice.Question, about+" · "+feishu.TruncatePlain(c.title, 40)
			}
			add("normal_v2", fmt.Sprintf("**%s**\n%s  %s", feishu.EscapeInlineMD(feishu.TruncatePlain(title, 72)), feishu.EscapeInlineMD(about), open(c)))
		}
		if finished < len(cases) {
			add("x-small", say.T("<font color='grey'>要批准的，在对话里点批准。要选的，在对话里选。停下的，在对话里说「继续」。</font>"))
		}
	}
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true, "width_mode": "default", "summary": map[string]any{"content": summary}},
		"body": map[string]any{
			"direction": "vertical", "vertical_spacing": feishu.CompactBodySpacing, "padding": feishu.TraceBodyPadding, "elements": elements,
		},
	}
}

// waitingApprovals lists requests that hold up a turn on a device. The turn may
// be running again when it asked for several things and got one answer. Nothing
// happens yet after answering Alex's own tools.
func waitingApprovals(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	rows, err := h.store.Reader().QueryContext(ctx, `
SELECT a.id, a.session_id, a.thread_id, a.node_id, a.kind, a.payload_json, a.created_at, a.expires_at, t.title, COALESCE(n.name, a.node_id), o.id IS NOT NULL
FROM approvals a
JOIN sessions s ON s.id=a.session_id AND s.status IN ('waiting_approval', 'running')
JOIN threads t ON t.id=a.thread_id
JOIN chats c ON c.id=t.chat_id AND c.trust_domain NOT LIKE 'ext:%'
LEFT JOIN nodes n ON n.id=a.node_id
LEFT JOIN outbox o ON o.idempotency_key='notice-'||a.id
WHERE a.status='pending' AND COALESCE(o.status,'pending')='pending'
ORDER BY a.created_at`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		c, a := notice{why: say.T("等你批准")}, domain.Approval{Status: domain.ApprovalPending}
		var asked, until string
		if err := rows.Scan(&a.ID, &a.SessionID, &a.ThreadID, &a.NodeID, &a.Kind, &a.Payload, &asked, &until, &c.title, &c.node, &c.recorded); err != nil {
			return nil, err
		}
		a.CreatedAt, _ = time.Parse(time.RFC3339Nano, asked)
		a.ExpiresAt, _ = time.Parse(time.RFC3339Nano, until)
		if isToolAsk(a.ID) || h.now().Sub(a.CreatedAt) < noticeDelay || !h.now().Before(a.ExpiresAt) {
			continue
		}
		c.id, c.thread, c.title, c.approval, c.old = string(a.ID), a.ThreadID, feishu.CleanThreadTitle(c.title), &a, a.CreatedAt.Before(since)
		out = append(out, c)
	}
	return out, rows.Err()
}

// voidedApprovals lists steps the owner approved that no device took up in time.
func voidedApprovals(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	rows, err := h.store.Reader().QueryContext(ctx, `
SELECT a.id, a.thread_id, a.kind, a.payload_json, a.resolver, a.resolved_at, t.title, COALESCE(n.name, a.node_id)
FROM outbox o
JOIN approvals a ON o.idempotency_key='notice-'||?||a.id
JOIN threads t ON t.id=a.thread_id
JOIN chats c ON c.id=t.chat_id AND c.trust_domain NOT LIKE 'ext:%'
LEFT JOIN nodes n ON n.id=a.node_id
WHERE o.status='pending'`, voidPrefix)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		c, a := notice{label: say.T("没有执行"), why: say.T("你批准后，设备没在有效期内确认收到"), next: say.T("要继续就%s直接说"), recorded: true}, domain.Approval{}
		var voided string
		if err := rows.Scan(&a.ID, &c.thread, &a.Kind, &a.Payload, &a.Resolver, &voided, &c.detail, &c.node); err != nil {
			return nil, err
		}
		if a.Resolver == "device" {
			c.why = say.T("你批准时，%s", say.T(notWaiting))
		}
		if at, _ := time.Parse(time.RFC3339Nano, voided); at.Before(since) {
			continue
		}
		c.id, c.title, c.detail = voidPrefix+string(a.ID), approvalStep(a), feishu.TruncatePlain(feishu.CleanThreadTitle(c.detail), 44)
		out = append(out, c)
	}
	return out, rows.Err()
}

// stoppedTurns lists conversations whose last request ended without a result.
// Steps a mission runs on its own are left out, and so are runs of a task the owner
// has deleted or that another one has taken the place of, and every turn already dealt with.
func stoppedTurns(ctx context.Context, h *Hub, since time.Time, include ...string) (out []notice, err error) {
	turns, err := lastTurns(ctx, h, `i.source='chat' AND i.delivery<>'left' AND t.status IN ('failed', 'paused_quota', 'outcome_unknown') AND rtrim(i.updated_at, 'Z')>=?`, sqlTime(since))
	limits, e := limitWaits(ctx, h)
	if err = cmp.Or(err, e); err != nil {
		return nil, err
	}
	for _, turn := range turns {
		c := notice{id: turn.ask, label: say.T("已停下"), thread: turn.thread, title: turn.name(), node: turn.node}
		var status, shown string
		if err := h.store.Reader().QueryRowContext(ctx, `
SELECT COALESCE((SELECT status FROM outbox WHERE idempotency_key='notice-'||m.id), ''),
  COALESCE((SELECT CASE WHEN json_extract(r.payload_json, '$.text')<>'' THEN 'text ' ELSE '' END || r.status FROM outbox r
    WHERE r.idempotency_key=`+feishu.ReplyKey+` OR r.thread_id=m.thread_id AND r.channel='feishu' AND json_extract(r.payload_json, '$.shown.turn')=m.id ORDER BY r.created_at DESC LIMIT 1), '')
FROM messages m WHERE m.id=?`, c.id).Scan(&status, &shown); err != nil {
			return nil, err
		}
		c.recorded = status != ""
		inDigest := status == "sent" && slices.Contains(include, c.id)
		if turn.seen || c.recorded && status != "pending" && !inDigest {
			continue
		}
		// It is tried again, see triedAgain, and missedRuns says so if that takes too
		// long. Unless the owner said something it did not get to.
		if again, err := turn.again(ctx, h, limits); err != nil {
			return nil, err
		} else if again || turn.deleted {
			continue
		}
		if h.now().Sub(turn.ended) < noticeDelay || shown == "text pending" {
			continue // may still be picked up again, or the reply worker is about to say it
		}
		if strings.HasSuffix(shown, "sent") {
			c.known = say.Later("飞书原对话里已经说过")
		} else if old, err := oldNews(ctx, h, c.id); err != nil {
			return nil, err
		} else if old {
			c.known = say.Later("同一件事，没有再发飞书")
		}
		c.why, c.next, c.detail = turn.words()
		if turn.job != "" && turn.kind != "once" {
			c.next += say.T("。这个任务跑成功之前，再失败不再重复提醒")
		}
		out = append(out, c)
	}
	return out, nil
}

// oldNews reports a stop that must not ring: a scheduled task that has worked
// again since, or a repeat of what the owner was told about and has not seen
// succeed. A repeat is the same scheduled task, unless he has changed it since, or
// the same words said again in the same conversation.
func oldNews(ctx context.Context, h *Hub, id string) (known bool, err error) {
	err = h.store.Reader().QueryRowContext(ctx, `
WITH me AS (SELECT m.rowid AS n, m.thread_id, m.content, json_extract(i.item, '$.firing.trigger') AS job
  FROM messages m JOIN instructions i ON json_extract(i.item, '$.input_message_id')=m.id WHERE m.id=? ORDER BY i.rowid DESC LIMIT 1),
same AS (SELECT x.rowid AS n, x.id, x.content, i.status FROM me, instructions i JOIN messages x ON x.id=json_extract(i.item, '$.input_message_id')
  WHERE CASE WHEN me.job IS NULL THEN x.thread_id=me.thread_id ELSE json_extract(i.item, '$.firing.trigger')=me.job END),
worked AS (SELECT COALESCE(MAX(n), 0) AS n FROM same WHERE status='done'),
changed AS (SELECT COALESCE((SELECT json_extract(NULLIF(state_json, ''), '$.counted') FROM me JOIN triggers t ON t.id=me.job), 0) AS n)
SELECT me.job IS NOT NULL AND worked.n>me.n OR EXISTS(SELECT 1 FROM same x JOIN outbox o ON o.idempotency_key='notice-'||x.id
  WHERE x.n>worked.n AND x.n>changed.n AND x.n<me.n AND o.status IN ('pending', 'sent') AND (me.job IS NOT NULL OR x.content=me.content))
FROM me, worked, changed`, id).Scan(&known)
	return known, err
}

func recordNotice(ctx context.Context, h *Hub, id, status, why string) {
	_, _ = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: noticePrefix + id, PayloadJSON: noticeState{Why: why}.String(), Status: status})
}

// turnedDown reports whether Feishu would not take this one card. The other
// errors would meet any card: no connection, a limit, a fault on Feishu's side,
// or an owner the bot may not write to.
func turnedDown(err error) bool {
	var api *feishu.APIError
	if !errors.As(err, &api) || api.StatusCode >= 500 || feishu.IsRetryableError(err) || feishu.IsPermDeniedError(err) || api.Code/1000 == 99991 {
		return false // 99991xxx is about the app: its token, scopes or address
	}
	switch api.Code {
	case 230013, 230029, 230034, 230036, 230038, 230049, 230053:
		return false
	}
	return true
}

func sendProblem(err error) string {
	var api *feishu.APIError
	var token larkcore.CodeError
	var dial *larkcore.DialFailedError
	var late *larkcore.ClientTimeoutError
	var gateway *larkcore.ServerTimeoutError
	var network net.Error
	quote := func(s string) string { return feishu.TruncatePlain(store.RedactAndBoundPreview(s, 400), 80) }
	switch {
	case errors.As(err, &api):
		return say.T("飞书返回「%s」（%d）", quote(api.Msg), api.Code)
	case errors.As(err, &token):
		return say.T("飞书返回「%s」（%d）", quote(token.Msg), token.Code)
	case errors.As(err, &dial), errors.As(err, &late), errors.As(err, &gateway), errors.As(err, &network), errors.Is(err, context.DeadlineExceeded):
		return say.T("飞书没连上")
	}
	return say.T("发送出错，%s", quote(err.Error()))
}

// PageNotice tells the browser whether Feishu has an item that waits for the owner.
type PageNotice struct {
	Text   string     `json:"text"`
	At     *time.Time `json:"at,omitempty"`
	Failed bool       `json:"failed,omitempty"`
}

func showNotices(ctx context.Context, h *Hub, items []ProgressItem) {
	if !h.FeishuStatus(ctx).Configured {
		return
	}
	cfg := h.GetFeishuConfig(ctx)
	h.feishuMgr.mu.Lock()
	online := h.feishuMgr.activeClient != nil
	h.feishuMgr.mu.Unlock()
	for i := range items {
		items[i].Notice = pageNotice(ctx, h, cfg, online, items[i])
	}
}

func pageNotice(ctx context.Context, h *Hub, cfg domain.FeishuConfig, online bool, it ProgressItem) *PageNotice {
	id := cmp.Or(string(it.Approval), it.choiceID(), it.Message)
	kind := noticeFailure
	switch {
	case it.Approval != "":
		kind = noticeApproval
	case it.Choice != nil:
		kind = noticeChoice
	case it.Trigger != "":
		kind = noticeSchedule
	case id == "" && it.Mission != "":
		id, kind = missionNotice(it)
	}
	if id == "" && it.Phase == string(domain.SessionOutcomeUnknown) {
		id = lastInput(ctx, h, it.Thread)
	}
	var status, why, at string
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT status, COALESCE(json_extract(payload_json, '$.why'), ''), updated_at FROM outbox WHERE idempotency_key=?`,
		noticePrefix+id).Scan(&status, &why, &at)
	switch {
	case status == "sent":
		when, _ := time.Parse(time.RFC3339Nano, at)
		return &PageNotice{Text: say.T("已发到飞书"), At: &when}
	case status == "canceled" && why != "":
		return &PageNotice{Text: say.T(why)}
	case !cfg.PrivateNoticesOn():
		return nil
	case noticeMuted(cfg.NoticePreferences, kind):
		return &PageNotice{Text: say.T("这类私聊提醒已关闭")}
	case status == "pending" && noticeQuiet(cfg.NoticePreferences, h.now()):
		return &PageNotice{Text: say.T("免打扰结束时仍需处理才会提醒")}
	case cfg.Mode != "ws":
		why = say.T("这种接入方式发不了私聊")
	case cfg.OwnerOpenID == "":
		why = say.T("没绑定你的飞书账号")
	case status != "pending":
		if h.now().Sub(it.Since) < noticeDelay+20*time.Second {
			return nil // may still be sent
		}
		return &PageNotice{Text: say.T("只在网页提醒")}
	case !online:
		why = say.T("飞书没连上")
	case why == "":
		return nil // about to be sent
	}
	return &PageNotice{Text: say.T("没送到：%s", why), Failed: true}
}

// lastInput returns the message behind a conversation's latest turn.
func lastInput(ctx context.Context, h *Hub, tid domain.ThreadID) (id string) {
	_ = h.store.Reader().QueryRowContext(ctx, `SELECT json_extract(x.item, '$.input_message_id') FROM sessions s JOIN instructions x ON x.session_id=s.id
 WHERE s.thread_id=? ORDER BY x.rowid DESC LIMIT 1`, tid).Scan(&id)
	return id
}

// webBase is the address for links the owner opens. The login domain is known
// even when no public address is set.
func webBase(h *Hub) string {
	if u := h.getPublicHubURL(); u != "" || h.cfg.PrivateWeb == nil {
		return u
	}
	return h.cfg.PrivateWeb.origin
}
