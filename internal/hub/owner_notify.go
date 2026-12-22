package hub

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/domain"
)

const (
	noticeDelay    = 45 * time.Second // long enough to settle it on the page first
	noticeMaxRetry = 5 * time.Minute
	noticeSinceKey = "owner_notices_since"
	noticePrefix   = "notice-"
)

// ownerNotices sends the owner a private Feishu card about work that waits for
// an approval, unless a Feishu conversation already shows it.
//
// Each case is one outbox row, so a restart neither forgets nor repeats it. A
// row has no text, which makes a Hub from before notices skip it, and names no
// thread, because rows decide which Feishu chat a thread belongs to.
type ownerNotices struct {
	hub     *Hub
	misses  int // rounds with a failed send, in a row
	retryAt time.Time
}

type notice struct {
	id       string // the approval
	thread   domain.ThreadID
	title    string
	node     string
	why      string
	approval *domain.Approval
	old      bool // was already waiting when notices were first switched on
	recorded bool
	row      domain.OutboxEntry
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
	cfg := h.GetFeishuConfig(ctx)
	if feishuOwnerBinding(cfg) == "" {
		if saved != "" {
			_ = h.store.SetSystemState(ctx, noticeSinceKey, "")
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
	open := make(map[string]notice)
	for _, c := range waiting {
		open[c.id] = c
		if !c.recorded {
			recordNotice(ctx, h, c.id, "pending")
		}
	}
	rows, err := h.store.ListOutbox(ctx, "pending")
	if err != nil {
		return
	}
	var due []notice
	for _, row := range rows {
		id, ours := strings.CutPrefix(row.IdempotencyKey, noticePrefix)
		if !ours {
			continue
		}
		if c, ok := open[id]; ok {
			c.row = row
			due = append(due, c)
		} else {
			_, _ = h.store.UpdateOutboxStatus(ctx, row.ID, "canceled", row.RetryCount)
		}
	}
	h.feishuMgr.mu.Lock()
	client := h.feishuMgr.activeClient
	h.feishuMgr.mu.Unlock()
	if client != nil && len(due) > 0 && !h.now().Before(n.retryAt) {
		n.send(ctx, client, cfg.OwnerOpenID, due)
	}
}

func (n *ownerNotices) send(ctx context.Context, client *OpenLarkFeishuClient, owner string, due []notice) {
	h := n.hub
	merge := len(due) > 3
	for _, c := range due {
		merge = merge || c.old && len(due) > 1
	}
	cards := [][]notice{due}
	if !merge {
		cards = nil
		for _, c := range due {
			cards = append(cards, []notice{c})
		}
	}
	target := FeishuReplyTarget{ChatID: "open_id:" + owner, ChatType: "p2p", WebBaseURL: webBase(h), LinkOpenMode: feishuLinkOpenSidebarSemi}
	missed := false
	for _, cases := range cards {
		if err := sendNotice(ctx, h, client, target, cases); err != nil {
			missed = true
			for _, c := range cases {
				_, _ = h.store.UpdateOutboxStatus(ctx, c.row.ID, "pending", c.row.RetryCount+1)
			}
			continue
		}
		for _, c := range cases {
			_, _ = h.store.UpdateOutboxStatus(context.WithoutCancel(ctx), c.row.ID, "sent", c.row.RetryCount)
		}
	}
	if !missed {
		n.misses, n.retryAt = 0, time.Time{}
		return
	}
	n.retryAt = h.now().Add(min(noticeMaxRetry, 10*time.Second<<min(n.misses, 5)))
	n.misses++
}

func sendNotice(ctx context.Context, h *Hub, client *OpenLarkFeishuClient, target FeishuReplyTarget, cases []notice) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if c := cases[0]; len(cases) == 1 {
		return h.feishuLive.sendApprovalCard(ctx, h.feishuLive.trackApproval(*c.approval, client, target), c.title)
	}
	key := noticePrefix
	for _, c := range cases {
		key += c.id
	}
	link := func(c notice, label string) string {
		if target.WebBaseURL == "" {
			return ""
		}
		url := strings.TrimRight(target.WebBaseURL, "/") + "/c/" + string(c.thread)
		return fmt.Sprintf("[%s](%s)", label, wrapFeishuAppLink(url, target.WebBaseURL, client.Brand(), target.LinkOpenMode))
	}
	_, err := client.SendInteractiveCard(ctx, target, noticeCard(cases, link), key)
	return err
}

func noticeCard(cases []notice, link func(c notice, label string) string) map[string]any {
	var elements []map[string]any
	add := func(size, text string) {
		elements = append(elements, map[string]any{"tag": "markdown", "content": text, "text_size": size, "margin": "2px 0px 2px 0px"})
	}
	summary := fmt.Sprintf("有 %d 件事在等你", len(cases))
	add("normal_v2", "**"+summary+"**")
	for i, c := range cases {
		if i == 10 {
			add("normal_v2", fmt.Sprintf("还有 %d 件，在 Alex 里看。", len(cases)-i))
			break
		}
		add("normal_v2", fmt.Sprintf("**%s**\n%s  %s", feishuEscapeInlineMD(feishuTruncatePlain(approvalStep(*c.approval), 72)), feishuEscapeInlineMD(c.node+" · "+c.why+" · "+feishuTruncatePlain(c.title, 40)), link(c, "打开对话")))
	}
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{"update_multi": true, "width_mode": "default", "summary": map[string]any{"content": summary}},
		"body": map[string]any{
			"direction": "vertical", "vertical_spacing": feishuCompactBodySpacing, "padding": feishuTraceBodyPadding, "elements": elements,
		},
	}
}

// waitingApprovals lists requests that hold up a turn on a device. Nothing
// happens yet after answering Alex's own tools or a patrol suggestion.
func waitingApprovals(ctx context.Context, h *Hub, since time.Time) (out []notice, err error) {
	rows, err := h.store.Reader().QueryContext(ctx, `
SELECT a.id, a.session_id, a.thread_id, a.node_id, a.kind, a.payload_json, a.created_at, a.expires_at, t.title, COALESCE(n.name, a.node_id), o.id IS NOT NULL
FROM approvals a
JOIN sessions s ON s.id=a.session_id AND s.status='waiting_approval'
JOIN threads t ON t.id=a.thread_id
JOIN chats c ON c.id=t.chat_id AND c.trust_domain NOT LIKE 'ext:%'
LEFT JOIN nodes n ON n.id=a.node_id
LEFT JOIN outbox o ON o.idempotency_key='notice-'||a.id
WHERE a.status='pending' AND a.kind<>? AND COALESCE(o.status,'pending')='pending'
ORDER BY a.created_at`, ApprovalKindRSIProposal)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		c, a := notice{why: "等你批准"}, domain.Approval{Status: domain.ApprovalPending}
		var asked, until string
		if err := rows.Scan(&a.ID, &a.SessionID, &a.ThreadID, &a.NodeID, &a.Kind, &a.Payload, &asked, &until, &c.title, &c.node, &c.recorded); err != nil {
			return nil, err
		}
		a.CreatedAt, _ = time.Parse(time.RFC3339Nano, asked)
		a.ExpiresAt, _ = time.Parse(time.RFC3339Nano, until)
		if isToolAsk(a.ID) || h.now().Sub(a.CreatedAt) < noticeDelay || !h.now().Before(a.ExpiresAt) {
			continue
		}
		c.id, c.thread, c.title, c.approval, c.old = string(a.ID), a.ThreadID, cleanThreadTitle(c.title), &a, a.CreatedAt.Before(since)
		out = append(out, c)
	}
	return out, rows.Err()
}

func recordNotice(ctx context.Context, h *Hub, id, status string) {
	_, _ = h.store.CreateOutbox(ctx, domain.OutboxEntry{Channel: "feishu", IdempotencyKey: noticePrefix + id, PayloadJSON: "{}", Status: status})
}

// webBase is the address for links the owner opens. The login domain is known
// even when no public address is set.
func webBase(h *Hub) string {
	if u := h.getPublicHubURL(); u != "" || h.cfg.PrivateWeb == nil {
		return u
	}
	return h.cfg.PrivateWeb.origin
}
