package hub

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/feishu"
	"github.com/open-alex/alex/internal/say"
	"github.com/open-alex/alex/internal/store"
)

// mention is a conversation, project or device the owner picked by "@" or "#" while
// he wrote. The words carry its name, and this carries which one that is.
type mention struct {
	Kind string `json:"kind"` // thread, project or device
	ID   string `json:"id"`
	Name string `json:"name,omitempty"` // as it stands in the words
}

const mostMentions = 20

func mentionKey(message string) string { return "mentions:" + message }

// mentionsOnPage has the executor told which ones are meant. It points at them and
// decides nothing: where the sentence goes and runs is told by the rest of it.
func mentionsOnPage(ctx context.Context, h *Hub, req *SendRequest) error {
	if len(req.Mentions) == 0 {
		return nil
	}
	if len(req.Mentions) > mostMentions {
		return feishu.RefusalError(say.T("一句话最多点名 %d 个，去掉几个再发", mostMentions))
	}
	if !ownWords(ctx, h, *req) {
		return feishu.RefusalError(say.T("只有本人能在这里点名会话、项目和设备"))
	}
	words, gone, err := mentioned(ctx, h, req.Mentions)
	if err != nil {
		return err
	}
	if gone != "" {
		return feishu.RefusalError(say.T("你点名的「%s」找不到了，去掉它再发一次", gone))
	}
	if req.ExternalMsgID != "" { // moved to another conversation, the words start from the message again
		raw, _ := json.Marshal(req.Mentions)
		if err := h.store.SetSystemState(ctx, mentionKey(req.ExternalMsgID), string(raw)); err != nil {
			return err
		}
	}
	if req.modelPrompt == "" {
		req.modelPrompt = req.Prompt
	}
	req.modelPrompt += words
	return nil
}

// mentionedWith repeats what was picked in messages that are said again elsewhere,
// under another number, as far as it is still there.
func mentionedWith(ctx context.Context, h *Hub, again string, messages ...string) string {
	var list []mention
	for _, m := range messages {
		var some []mention
		if raw, err := h.store.GetSystemState(ctx, mentionKey(m)); m != "" && err == nil && json.Unmarshal([]byte(raw), &some) == nil {
			list = append(list, some...)
		}
	}
	if len(list) == 0 {
		return ""
	}
	raw, _ := json.Marshal(list)
	_ = h.store.SetSystemState(ctx, mentionKey(again), string(raw))
	words, _, _ := mentioned(ctx, h, list)
	return words
}

// mentioned looks them up. gone is the first that is not there, or not his to see.
func mentioned(ctx context.Context, h *Hub, list []mention) (words, gone string, err error) {
	var projects []store.Project
	var lines []string
	for _, m := range list {
		name := plainLabel(m.Name, 60)
		line := ""
		switch m.Kind {
		case "thread":
			if th, err := h.store.GetThread(ctx, domain.ThreadID(m.ID)); err == nil && h.localProfileAllowed(ctx, th) {
				line = "- " + name + " 是对话《" + plainLabel(feishu.CleanThreadTitle(th.Title), 60) + "》，thread_id=" + string(th.ID) + "。要看经过，用 " + recapTool + " 传这个 thread_id。"
			}
		case "project":
			if projects == nil {
				if projects, err = h.store.ListProjects(ctx); err != nil {
					return "", "", err
				}
			}
			if k := slices.IndexFunc(projects, func(p store.Project) bool { return p.ID == m.ID }); k >= 0 {
				line = "- " + name + " 是项目「" + plainLabel(projects[k].Name, 60) + "」，project_id=" + projects[k].ID + "。要看仓库和目录，用 alex_get_project_meta 传这个 project_id。"
			}
		case "device":
			if node, err := h.store.GetNode(ctx, domain.NodeID(m.ID)); err == nil {
				line = "- " + name + " 是设备「" + plainLabel(node.Name, 60) + "」，node_id=" + string(node.ID) + "。要看它在不在线，用 alex_device_list。"
			}
		}
		if line == "" {
			if gone == "" {
				gone = name
			}
			continue
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "", gone, nil
	}
	return "\n\n[Alex 的记录] 本人写这句时，从列表里选中了下面这些，编号是准的，不要再按名字猜：\n" + strings.Join(lines, "\n") +
		"\n这只说明他指的是哪个。换设备、换目录或改到那条对话里做，要他在话里这么说才算。", gone, nil
}
