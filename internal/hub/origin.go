package hub

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/store"
)

// originOf tells whose idea the conversation is that a turn begins, and which
// one it was opened from. What the owner asked Alex to see to is his idea, no
// matter who begins it.
func originOf(ctx context.Context, h *Hub, req SendRequest) store.Origin {
	from := req.begun
	switch {
	case from.By != "":
	case ownWords(ctx, h, req), req.ownerEntry != "", req.coordinator:
		from.By = store.ByOwner.By
	case req.Channel == "trigger":
		from.By = store.BySchedule.By
	default:
		from.By = store.ByOther.By
	}
	if from.From == "" && req.missionItemID != "" { // the goal goes on in a conversation of its own
		if before, err := h.store.ListMissionThreads(ctx, req.MissionID); err == nil && len(before) > 0 {
			from.From = before[0].ID
		}
	}
	return from
}

// beginThread opens a conversation. Those that belong with it show one more from now on, and
// none of them names it yet. So the page is told of none in particular, and reads what it shows.
func beginThread(ctx context.Context, h *Hub, th domain.Thread, from store.Origin) (domain.Thread, error) {
	th, err := h.store.CreateThread(ctx, th, from)
	if err != nil {
		return th, err
	}
	if joined, err := h.store.Topics(ctx, []domain.ThreadID{th.ID}); err != nil || joined[th.ID] != nil || from.From != "" {
		h.bus.Publish("topic.updated", nil)
	}
	return th, nil
}

// whoseConversation gives a step of a goal what the owner's next sentence there
// would have: his profile, his instructions and with them the same session. It
// goes by where he last spoke.
func whoseConversation(ctx context.Context, h *Hub, id domain.ThreadID) (binding, said string) {
	if id == "" {
		return webOwner, "web"
	}
	th, err := h.store.GetThread(ctx, id)
	if err != nil || !h.localProfileAllowed(ctx, th) {
		return "", ""
	}
	if entry, account, err := h.store.LastOwnerWord(ctx, id); err == nil && account != "" && h.verifiedOwner(ctx, account) {
		return account, entry
	}
	return webOwner, "web"
}

// whoseTask does the same for a run of a task that is his. One that reports to Feishu
// goes by that: it is where its words are read, and where he answers them. It holds for
// whoever goes on with the run as well. He says nothing in it, so nothing else that comes
// of his word does.
func whoseTask(ctx context.Context, h *Hub, by speaker, th domain.Thread) (binding, said string) {
	chat, err := h.store.GetChat(ctx, th.ChatID)
	if err != nil || chat.Channel != "trigger" || by.Name != itself {
		return "", ""
	}
	tr, err := h.store.GetTrigger(ctx, domain.TriggerID(strings.TrimPrefix(chat.ExternalChatID, "trigger:")))
	if err != nil {
		return "", ""
	}
	if account := feishuOwnerBinding(h.GetFeishuConfig(ctx)); tr.Report == entryFeishu && account != "" {
		return account, entryFeishu
	}
	return whoseConversation(ctx, h, tr.Thread)
}

// openedFrom names the conversation another one was opened from.
type openedFrom struct {
	ID    domain.ThreadID `json:"id"`
	Title string          `json:"title"`
}

// A topic keeps the name of its first conversation after it is archived.
// A link back to that conversation and permission to show its name differ.
type originView struct {
	from  *openedFrom
	topic *store.Topic
}

func originsOf(ctx context.Context, h *Hub, list []domain.Thread) map[domain.ThreadID]store.Origin {
	begun, _ := h.store.Origins(ctx, numbersOf(list))
	return begun
}

func numbersOf(list []domain.Thread) []domain.ThreadID {
	ids := make([]domain.ThreadID, len(list))
	for i, th := range list {
		ids[i] = th.ID
	}
	return ids
}

// A generic link must never bring the parent's title back after a recall
// or a rebind. For parallel work require the same evidence as parallelViews.
// Resolve both ends of all the other links together, also for a page of 200.
func cameFrom(ctx context.Context, h *Hub, begun map[domain.ThreadID]store.Origin, topics map[domain.ThreadID]*store.Topic, ownerPage bool) map[domain.ThreadID]originView {
	views := map[domain.ThreadID]originView{}
	var children []domain.ThreadID
	for id, origin := range begun {
		if topic := topics[id]; origin.From != "" || topic != nil && topic.ID != id {
			children = append(children, id)
		} else if topic != nil {
			views[id] = originView{topic: topic}
		}
	}
	if !ownerPage || len(children) == 0 {
		return views
	}
	ids, err := json.Marshal(children)
	if err != nil {
		return nil
	}
	// The ticket is an index hint, not proof of a relationship. Even a
	// recalled control still identifies a branch. Before dispatch the only
	// other owner children on trigger/main are the private interview threads.
	// A manually grouped conversation need not have a parent. Its topic can
	// supply a name, but never prove a parallel branch or create a backlink.
	rows, err := h.store.Reader().QueryContext(ctx, `SELECT t.id,p.id,p.title,t.came_from,t.archived_at<>'' OR p.archived_at<>'',
 t.chat_id,c.channel,c.trust_domain,p.chat_id,pc.channel,pc.trust_domain,
 m.id IS NOT NULL OR (c.channel='trigger' AND c.external_chat_id='main' AND t.begun_by='owner'
  AND NOT EXISTS (SELECT 1 FROM system_state WHERE key='history-thread:'||t.id)),
 coalesce(job.value,'')
 FROM threads t JOIN threads p ON p.id=coalesce(nullif(t.came_from,''),t.topic_id)
 JOIN chats c ON c.id=t.chat_id JOIN chats pc ON pc.id=p.chat_id
 LEFT JOIN messages m ON m.rowid=(
   SELECT x.rowid FROM messages x WHERE x.thread_id=t.id AND x.sender_type='system'
   AND x.sender_id='hub-control' AND x.external_msg_id GLOB 'parallel:*:[0-3]' ORDER BY x.created_at LIMIT 1)
 LEFT JOIN system_state job ON m.id IS NOT NULL AND job.key IN (
   ?2||p.id,?3||p.id||':'||substr(m.external_msg_id,10,length(m.external_msg_id)-11))
 WHERE t.id IN (SELECT value FROM json_each(?1))`,
		string(ids), liveFlowPrefix, "parallel-done:")
	if err != nil {
		return nil
	}
	links := map[domain.ThreadID]*openedFrom{}
	nameOnly := map[domain.ThreadID]bool{}
	feishuChats := map[domain.ThreadID]domain.ChatID{}
	branches := map[domain.ThreadID]bool{}
	var jobs []parallelWork
	seen := map[string]bool{}
	for rows.Next() {
		var child, parent, origin domain.ThreadID
		var chat, parentChat domain.ChatID
		var title, channel, trust, parentChannel, parentTrust, raw string
		var branch, archived bool
		if rows.Scan(&child, &parent, &title, &origin, &archived, &chat, &channel, &trust, &parentChat,
			&parentChannel, &parentTrust, &branch, &raw) != nil {
			_ = rows.Close()
			return nil
		}
		if origin != begun[child].From || domain.IsExternalTrustDomain(trust) || domain.IsExternalTrustDomain(parentTrust) {
			continue
		}
		if origin == "" && (topics[child] == nil || topics[child].ID != parent) {
			continue
		}
		if archived || origin == "" {
			if branch {
				continue
			}
			nameOnly[child] = true
		}
		if channel == "feishu" {
			feishuChats[child] = chat
		}
		if parentChannel == "feishu" {
			feishuChats[parent] = parentChat
		}
		links[child] = &openedFrom{ID: parent, Title: feishu.CleanThreadTitle(title)}
		if branch {
			branches[child] = true
			var job parallelWork
			if json.Unmarshal([]byte(raw), &job) == nil && job.Flow.Root == parent && !seen[job.Flow.ID] {
				seen[job.Flow.ID] = true
				jobs = append(jobs, job)
			}
		}
	}
	_ = rows.Close()
	if rows.Err() != nil {
		return nil
	}
	// Legacy Feishu conversations can mix destinations. Reuse the binding
	// check once per distinct endpoint, after releasing the rows above.
	hidden := map[domain.ThreadID]bool{}
	for id, chat := range feishuChats {
		hidden[id] = !h.localProfileAllowed(ctx, domain.Thread{ID: id, ChatID: chat})
	}
	for child, from := range links {
		if hidden[child] || hidden[from.ID] {
			delete(links, child)
		}
	}
	jobs = slices.DeleteFunc(jobs, func(j parallelWork) bool { return hidden[j.Flow.Root] })
	for _, flow := range verifiedParallelViews(ctx, h, jobs) {
		for _, part := range flow.Parts {
			if from := links[part.Thread]; from != nil && from.ID == flow.Root {
				delete(branches, part.Thread)
			}
		}
	}
	for id, from := range links {
		if branches[id] {
			continue
		}
		if nameOnly[id] {
			from = nil
		}
		views[id] = originView{from: from, topic: topics[id]}
	}
	return views
}
