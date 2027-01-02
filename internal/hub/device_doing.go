package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/open-alex/alex/internal/domain"
	"github.com/open-alex/alex/internal/protocol"
	"github.com/open-alex/alex/internal/say"
)

// at is all that a device is at, as it tells. An older one does not, and for that it is
// what the Hub itself has asked of it and no answer has come to. Callers hold mu.
func (nh *NodeHub) at(c *nodeConn) (out []protocol.Activity) {
	if c.tells {
		return c.activities
	}
	for _, w := range nh.pendingRPC {
		if w.nodeID == c.nodeID && w.work != nil {
			out = append(out, *w.work)
		}
	}
	return out
}

// noteWork keeps what an older device was asked for until it answers.
func (nh *NodeHub) noteWork(call *rpcCall, params any) {
	if w := protocol.Works[call.method]; w == "" || w == protocol.WorkLooks {
		return
	}
	raw, _ := json.Marshal(params)
	a := protocol.Activity{Kind: call.method, Class: protocol.ClassOf(call.method, raw), Since: nh.clock()}
	if q, ok := params.(protocol.AskOnceParams); ok {
		a.For = q.For
	}
	nh.mu.Lock()
	defer nh.mu.Unlock()
	if w, there := nh.pendingRPC[call.id]; there && !call.conn.tells && a.Class != protocol.WorkLooks {
		w.work = &a
		nh.pendingRPC[call.id] = w
	}
}

// isAt takes over what a device says it is at, and tells whether the page has to show
// something else for it. Turns have their own news. Callers hold mu.
func (c *nodeConn) isAt(now []protocol.Activity) bool {
	kinds := func(of []protocol.Activity) (out []string) {
		for _, w := range worksOf(of) {
			out = append(out, w.Kind)
		}
		return out
	}
	was := kinds(c.activities)
	c.activities = now
	return !slices.Equal(was, kinds(now))
}

// doingPause joins what begins and ends in a row to one piece of news.
const doingPause = time.Second

func (nh *NodeHub) tellDoing(c *nodeConn) {
	nh.mu.Lock()
	defer nh.mu.Unlock()
	if c.telling || nh.onDoing == nil {
		return
	}
	c.telling = true
	time.AfterFunc(doingPause, func() {
		nh.mu.Lock()
		c.telling = false
		nh.mu.Unlock()
		nh.onDoing(c.nodeID)
	})
}

// turnsAt lists the turns that a device says it runs. Callers hold mu.
func (c *nodeConn) turnsAt() []domain.SessionID {
	if !c.tells {
		return c.reportedActive
	}
	var out []domain.SessionID
	for _, a := range c.activities {
		if a.Class == protocol.WorkGoesOn {
			out = append(out, a.For)
		}
	}
	return out
}

// holding lists what a device has to finish before its program may end.
func (nh *NodeHub) holding(id domain.NodeID) (out []domain.NodeWork) {
	nh.mu.RLock()
	defer nh.mu.RUnlock()
	if c := nh.conns[id]; c != nil {
		out = slices.DeleteFunc(worksOf(nh.at(c)), func(w domain.NodeWork) bool { return !w.Holds })
	}
	return out
}

// worksOf puts what a device is at apart from its turns into one line for each kind, and
// first what has to be finished.
func worksOf(list []protocol.Activity) (out []domain.NodeWork) {
	for _, a := range list {
		if a.Class == protocol.WorkGoesOn {
			continue
		}
		kind, name := workName(a)
		i := slices.IndexFunc(out, func(w domain.NodeWork) bool { return w.Kind == kind })
		if i < 0 {
			out = append(out, domain.NodeWork{Kind: kind, Name: name, Holds: a.Class == protocol.WorkFinishes, Since: a.Since})
			i = len(out) - 1
		}
		out[i].Count++
		if a.Since.Before(out[i].Since) {
			out[i].Since = a.Since
		}
	}
	slices.SortFunc(out, func(a, b domain.NodeWork) int {
		if a.Holds != b.Holds {
			if a.Holds {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Kind, b.Kind)
	})
	return out
}

// workName is what the owner reads. A question is known by what it was for.
func workName(a protocol.Activity) (kind, name string) {
	if a.Kind == protocol.MethodAskOnce {
		switch a.For {
		case writingKey:
			return writingKey, say.T("整理知识")
		case titleKey:
			return titleKey, say.T("起标题")
		case classifierKey:
			return classifierKey, say.T("判断一句话该归到哪")
		case archivePurpose:
			return string(archivePurpose), say.T("整理飞书聊天记录")
		case watchPurpose:
			return string(watchPurpose), say.T("看新来的飞书消息")
		}
		return a.Kind, say.T("回答后台的小问题")
	}
	if name = workNames()[a.Kind+" "+a.Class]; name == "" {
		name = say.T("后台的活")
	}
	return a.Kind + " " + a.Class, name
}

// workNames has every request that is not over in a moment, by what becomes of it.
func workNames() map[string]string {
	again, finishes := " "+protocol.WorkAgain, " "+protocol.WorkFinishes
	return map[string]string{
		protocol.MethodAnswerOutsider + again:      say.T("替别人回答"),
		protocol.MethodRepoScan + again:            say.T("扫描仓库"),
		protocol.MethodRepositoryMap + again:       say.T("盘点仓库目录"),
		protocol.MethodDeviceSessions + again:      say.T("读取这台设备上以前的对话"),
		protocol.MethodSessionWords + again:        say.T("读取这台设备上以前的对话"),
		protocol.MethodProjectJob + again:          say.T("项目检查"),
		protocol.MethodProjectJob + finishes:       say.T("提交或发布改动"),
		protocol.MethodSpareRepo + again:           say.T("同步备用仓库"),
		protocol.MethodSpareRepo + finishes:        say.T("打开或收回备用仓库的目录"),
		protocol.MethodProjectDir + finishes:       say.T("新建项目目录"),
		protocol.MethodRepositoryChange + finishes: say.T("移动或删除仓库目录"),
		protocol.MethodTurnUndo + finishes:         say.T("撤回改动"),
		protocol.MethodPutBack + finishes:          say.T("把副本里的改动放回目录"),
		protocol.MethodDropCopy + finishes:         say.T("清理用完的副本"),
		protocol.MethodNodeFSWrite + finishes:      say.T("写文件"),
		protocol.MethodLeaveSession + finishes:     say.T("收尾一条对话"),
		protocol.MethodLeaveOutsider + finishes:    say.T("收尾一条替别人回答的对话"),
		protocol.MethodTerminalOpen + finishes:     say.T("打开终端"),
		protocol.MethodDesktopSet + finishes:       say.T("设置远程桌面"),
		protocol.MethodBrowserTake + finishes:      say.T("接手浏览器"),
		protocol.MethodBrowserBring + finishes:     say.T("导入浏览器资料"),
		protocol.MethodMarket + again:              say.T("读取扩展市场"),
		protocol.MethodMarket + finishes:           say.T("安装或更新扩展"),
		protocol.MethodMarketRun + finishes:        say.T("运行扩展"),
		protocol.MethodConnector + finishes:        say.T("连接外部服务"),
	}
}

// tellMore adds to the lines on the page what the Hub knows of a kind of work.
func tellMore(ctx context.Context, h *Hub, works []domain.NodeWork) {
	for i := range works {
		if works[i].Kind != writingKey {
			continue
		}
		if c, err := learningCounts(ctx, h); err == nil {
			works[i].Detail = say.T("今天 %d / %d 次 · 还有 %d 条", c.Calls, learningConfig(ctx, h).Limit, c.Pending)
		}
	}
}
