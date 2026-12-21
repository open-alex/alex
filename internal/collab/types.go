// Package collab defines native session analysis and one-shot model synthesis.
package collab

import (
	"sort"
	"time"
)

const Method = "node.native_profile"
const ModelMethod = "node.profile_verdict"
const ReaderVersion = "profile-3"

type Query struct {
	Extract       bool `json:",omitempty"`
	DiscoveryOnce bool
	Fresh         bool `json:",omitempty"`
	Source        string
	Days          int
	Account       string
	Projects      []string
	Omit          []string
}
type Scope struct {
	ID, Name string
	Sessions int
}
type Evidence struct {
	Session, Turn, Topic, Scope string
	At                          int64
	Line                        int
	Against                     bool
}
type SessionRef struct {
	ID, Scope string
	At        int64
	Turns     int
}
type Inventory struct {
	Extracts                                            []Extract    `json:",omitempty"`
	Records                                             []SessionRef `json:",omitempty"`
	Source, Account, Revision, Problem                  string
	Files, Sessions, Skipped, Unreadable, Turns, Reused int
	Limited                                             bool
	Projects                                            []Scope
	Evidence                                            []Evidence `json:",omitempty"`
}
type Topic struct {
	Key, Kind, Label, Opposite string
	Terms                      []string
}

var Topics = []Topic{
	{"decisions", "协作", "如何做取舍与确定边界", "", nil},
	{"iteration", "协作", "处理反馈与迭代方式", "", nil},
	{"workflow", "协作", "多步骤任务的组织与衔接", "", nil},
	{"context", "偏好", "工作场景与角色分工", "", nil},
	{"writing", "偏好", "信息组织和沟通方式", "", nil},
	{"research", "偏好", "调研与选型方式", "", nil},
	{"toolchain", "工具", "本人实际反复使用的工作工具", "", nil},
	{"automation", "工具", "本人使用的自动化工具", "", nil},
	{"workspace", "关注", "项目与多设备工作环境", "", nil},
	{"concise", "偏好", "回复简洁，减少铺垫", "detail", []string{"简短", "少废话", "不要废话", "不要啰嗦", "简洁", "简单点", "精简一点", "be concise", "keep it short"}},
	{"detail", "偏好", "充分展开背景和细节", "concise", []string{"回复详细", "详细展开", "详细一些", "写详细", "in detail"}},
	{"conclusion", "偏好", "先给结论，再解释依据", "", []string{"先给结论", "结论先行", "结论优先", "先说结论", "先说结果", "先讲结论", "answer first"}},
	{"chinese", "偏好", "优先使用中文沟通", "english", []string{"用中文", "中文回答", "说中文", "中文交流", "中文回复", "in chinese"}},
	{"english", "偏好", "优先使用英文沟通", "chinese", []string{"用英文", "英文回复", "英文交流", "reply in english"}},
	{"independent", "偏好", "指出风险，独立判断", "", []string{"独立判断", "不要附和", "禁止附和", "直接指出", "批判性", "不要拍马屁", "challenge my"}},
	{"autonomy", "协作", "持续推进到交付，减少中途确认", "ask", []string{"不要反复问", "不用问我", "直接推进", "继续推进", "做到收尾", "负责到底", "不要留一半", "不需要问我", "自主推进", "别问我", "不要停", "全部做完"}},
	{"ask", "协作", "执行前先询问本人", "autonomy", []string{"先征求我", "先问我", "每次都要确认", "先得到我的同意"}},
	{"plan", "协作", "先对齐方案和验收范围", "", []string{"先出方案", "先给我方案", "先给我一套", "确认后开始", "确认后再", "先设计", "先看方案", "先给方案", "方案先行"}},
	{"evidence", "协作", "交付要有实测与可核对的证据", "", []string{"回读", "实际验证", "自己验证", "自己测", "实测", "验收标准", "给出证据", "验收证据", "验证一下"}},
	{"visual", "偏好", "用原型或图表解释方案", "", []string{"先出原型", "给我原型", "用表格", "用图", "画个图", "流程图", "mermaid"}},
	{"frontend", "关注", "界面设计与交互体验", "", []string{"交互", "界面", "前端", "动效", "布局", "配色", "原型", "设计稿", "视觉", "frontend"}},
	{"release", "关注", "发布、部署和回滚", "", []string{"上线", "部署", "灰度", "公网", "回滚", "发版", "release", "deploy"}},
	{"quality", "关注", "测试、质量与验收", "", []string{"回归", "验收", "单测", "测试用例", "单元测试", "自动返修", "测试覆盖", "playwright"}},
	{"memory", "关注", "知识管理与长期记忆", "", []string{"知识库", "记忆", "画像", "长期偏好", "sag2", "检索", "memory"}},
	{"agents", "关注", "多智能体与执行器协作", "", []string{"智能体", "多节点", "多模型", "执行器", "agent", "harness", "codex", "claude code", "mcp"}},
	{"cloud", "关注", "基础设施与可观测性", "", []string{"服务器", "网络", "集群", "监控", "告警", "运维", "kubernetes", "docker", "可观测"}},
	{"cost", "关注", "用量、缓存和性能", "", []string{"缓存", "token", "命中率", "成本", "预算", "性能", "延迟", "耗时"}},
	{"permissions", "关注", "权限和数据隔离", "", []string{"授权", "访问权限", "审批", "隔离", "权限控制", "隐私", "安全边界"}},
	{"im", "关注", "飞书与工作流自动化", "", []string{"飞书", "工作流", "自动化", "lark", "feishu", "定时任务"}},
	{"go", "工具", "Go 开发", "", []string{"golang", "go test", "go build", "go 语言", "go语言"}},
	{"python", "工具", "Python 开发", "", []string{"python", "pytest", "pip install"}},
	{"typescript", "工具", "TypeScript 与 Web 开发", "", []string{"typescript", "react", "vite", "javascript", "tsx", "vue.js"}},
	{"db", "工具", "数据库与存储", "", []string{"数据库", "sqlite", "postgresql", "mysql", "存储引擎"}},
}

func Lookup(key string) (Topic, bool) {
	for _, t := range Topics {
		if t.Key == key {
			return t, true
		}
	}
	return Topic{}, false
}

type Finding struct {
	Key, Kind, Label, Grade    string
	Sessions, Support, Against int
	First, Last                int64
	Sources                    []string
	Samples                    []Evidence
	Conflict                   bool
}
type VerdictRequest struct {
	Harness, ID string
	Materials   []Material
	Proposals   []Proposal
	Excluded    []string
}
type Verdict struct {
	Harness, Model, Problem string
	Accepted                []string
	Proposals               []Proposal `json:",omitempty"`
	Input, Output, Cached   int64
}

func Aggregate(sources map[string][]Evidence, cutoff time.Time) []Finding {
	type bucket struct {
		Finding
		turns, sessions, origins map[string]bool
	}
	group := map[string]*bucket{}
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, e := range sources[name] {
			t, ok := Lookup(e.Topic)
			if !ok || e.At < cutoff.Unix() || e.Session == "" || e.Turn == "" {
				continue
			}
			g := group[t.Key]
			if g == nil {
				g = &bucket{Finding: Finding{Key: t.Key, Kind: t.Kind, Label: t.Label, First: e.At}, turns: map[string]bool{}, sessions: map[string]bool{}, origins: map[string]bool{}}
				group[t.Key] = g
			}
			if !g.origins[name] {
				g.origins[name] = true
				g.Sources = append(g.Sources, name)
			}
			if g.turns[e.Turn] {
				continue
			}
			g.turns[e.Turn] = true
			if e.Against {
				g.Against++
			} else {
				g.Support++
				g.sessions[e.Session] = true
			}
			g.First = min(g.First, e.At)
			g.Last = max(g.Last, e.At)
			g.Sessions = len(g.sessions)
			e.Scope = name
			if len(g.Samples) < 4 || e.Against && len(g.Samples) < 6 {
				g.Samples = append(g.Samples, e)
			}
		}
	}
	out := []Finding{}
	for _, t := range Topics {
		g := group[t.Key]
		if g == nil {
			continue
		}
		opposite := group[t.Opposite]
		g.Conflict = g.Against > 0 || opposite != nil && opposite.Support > 0
		switch {
		case g.Conflict:
			g.Grade = "有分歧"
		case t.Kind == "工具":
			g.Grade = "待核对"
		case g.Sessions >= 2 && t.Kind == "关注":
			g.Grade = "近期关注"
		case g.Sessions >= 2 && g.Support >= 3 && g.Last-g.First >= 7*86400:
			g.Grade = "长期偏好"
		default:
			g.Grade = "待核对"
		}
		out = append(out, g.Finding)
	}
	return out
}
