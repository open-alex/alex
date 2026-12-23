package hub

import (
	"context"

	"sort"
	"strings"
	"time"

	"github.com/open-alex/alex/internal/collab"
	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/say"
)

type sourceSession struct {
	Source, Project, ID string
	At                  int64
	Turns               int
	Matches             []sessionMatch
}
type sessionMatch struct {
	Key, Label string
	Line       int
	At         int64
	Against    bool
	Cited      bool
}

// Resolve only metadata already held for the current scope. A missing
// manifest still permits tracing earlier findings to the matching sessions.
func (s nativeJob) sessions() []sourceSession {
	out := []sourceSession{}
	for _, row := range s.Sources {
		if row.Inventory.Problem != "" {
			continue
		}
		names := map[string]string{}
		for _, p := range row.Inventory.Projects {
			names[p.ID] = p.Name
		}
		ids := map[string]int{}
		add := func(id, scope string, at int64, turns int) int {
			if i, ok := ids[id]; ok {
				out[i].Turns += turns
				out[i].At = max(out[i].At, at)
				return i
			}
			ids[id] = len(out)
			out = append(out, sourceSession{Source: row.key(), Project: names[scope], ID: id, At: at, Turns: turns})
			return len(out) - 1
		}
		for _, r := range row.Inventory.Records {
			add(r.ID, r.Scope, r.At, r.Turns)
		}
		for _, f := range s.Summaries {
			for _, e := range f.Samples {
				if e.Scope == row.key() && s.Decisions[f.Key] != "forget" {
					i := add(e.Session, "", e.At, 0)
					out[i].Matches = append(out[i].Matches, sessionMatch{Key: f.Key, Label: f.Label, At: e.At, Line: e.Line, Cited: true})
				}
			}
		}
		for _, e := range row.Inventory.Evidence {
			t, ok := collab.Lookup(e.Topic)
			if !ok || s.Decisions[e.Topic] == "forget" {
				continue
			}
			i := add(e.Session, e.Scope, e.At, 0)
			out[i].Matches = append(out[i].Matches, sessionMatch{Key: e.Topic, Label: t.Label, Line: e.Line, At: e.At, Against: e.Against})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out
}

// Only operational counts enter chat history. Owner-only evidence and profile
// text stay behind the settings authorization boundary, including after revoke.
func (h *Hub) profileReceipt(ctx context.Context, s *nativeJob, action string) error {
	mode := map[string]string{"run": say.T("生成画像"), "regenerate": say.T("重新生成画像"), "refresh": say.T("增量更新个人档案"), "retry": say.T("补读个人档案来源"), "scheduled": say.T("定时更新个人档案")}[action]
	if mode == "" {
		mode = say.T("生成画像")
	}
	nodes := map[domain.NodeID]bool{}
	for _, row := range s.Sources {
		nodes[row.Node] = true
	}
	method := say.T("本地规则")
	if len(s.Reviewers) == 2 {
		method = say.T("Codex 提炼、Claude Code 复核")
	}
	if s.Fresh {
		method += say.T("，重新读取原始记录，不复用上次分析")
	}
	text := say.T("开始按已授权范围整理最近 %d 天的会话，涉及 %d 台设备、%d 个来源。采用%s。手填内容优先，档案共用范围不变。", s.Days, len(nodes), len(s.Sources), method)
	result, err := h.receipt(ctx, SendRequest{Prompt: mode}, "", text)
	if err == nil {
		s.ThreadID = result.ThreadID
	}
	return err
}

func (h *Hub) profileProgress(ctx context.Context, s nativeJob, text string) {
	if s.ThreadID == "" {
		return
	}
	th, err := h.store.GetThread(ctx, s.ThreadID)
	if err != nil {
		return
	}
	_, err = h.store.AppendMessage(ctx, domain.Message{ChatID: th.ChatID, ThreadID: th.ID, SenderID: "Alex", SenderType: "assistant", Direction: "outbound", Content: text, CreatedAt: time.Now().UTC()})
	if err == nil {
		h.bus.Publish("mission.updated", map[string]any{"thread_id": th.ID})
	}
}

func (h *Hub) finishProfileReceipt(ctx context.Context, s nativeJob, saveErr error) {
	var parts []string
	count, turns, done, reused := 0, 0, 0, 0
	for _, row := range s.Sources {
		inv := row.Inventory
		if inv.Problem != "" || inv.Revision == "" {
			continue
		}
		done++
		count += inv.Sessions
		turns += inv.Turns
		reused += inv.Reused
	}
	parts = append(parts, say.T("读取完成 %d/%d 个来源，共 %d 个会话、%d 条有效输入，复用 %d 个文件。", done, len(s.Sources), count, turns, reused))
	if s.MaterialCount > 0 && s.Reviewed {
		parts = append(parts, say.T("本轮筛选 %d 条脱敏输入进行提炼，%d 项摘要通过模型复核与证据检查。", s.MaterialCount, len(s.Summaries)))
	}
	for _, r := range s.Receipts {
		if r.Result.Problem != "" {
			parts = append(parts, say.T("%s 未完成，%s。请在个人档案中选择其他在线设备后重新生成。", r.Harness, r.Result.Problem))
			continue
		}
		parts = append(parts, say.T("%s · %s · 输入 %d，输出 %d，采纳 %d 项。", r.Harness, r.Result.Model, r.Result.Input, r.Result.Output, len(r.Result.Accepted)))
	}
	switch {
	case saveErr != nil:
		parts = append(parts, say.T("档案写入失败，请在设置中核对。"))
	case s.Status == "stopped":
		parts = append(parts, say.T("已停止。"))
	case s.Status == "partial":
		parts = append(parts, say.T("部分来源或模型处理未完成，请在个人档案中核对。"))
	default:
		count := 0
		if p, e := h.readSettings(); e == nil {
			for k := range p.Generated {
				if !strings.HasPrefix(k, "chat-") {
					count++
				}
			}
		}
		parts = append(parts, say.T("已保存到个人档案，当前有 %d 条来自原生会话的自动内容。", count))
	}
	parts = append(parts, say.T("[查看个人档案与来源会话](/settings)"))
	h.profileProgress(ctx, s, strings.Join(parts, "\n\n"))
}
