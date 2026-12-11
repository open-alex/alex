import { useCallback, useEffect, useMemo, useState } from "react";
import { Bot, Clock, Plus, RefreshCw, Save, Trash2 } from "lucide-react";
import {
  api,
  type AgentProfileDTO,
  type ChannelInstanceDTO,
  type NodeDTO,
  type ScheduledTimerDTO,
  type SpaceDTO,
  type ThreadDTO,
} from "../../api/client";
import { findSpaceById, getSpaceToneStyle, resolveDefaultSpaceId } from "../../lib/spaces";
import { Button } from "../beautifui/Button";
import { ValuePill } from "../beautifui/ValuePill";

interface AgentsPanelProps {
  spaces?: SpaceDTO[];
  defaultSpaceId?: string;
  agents: AgentProfileDTO[];
  loading: boolean;
  nodes: NodeDTO[];
  channels: ChannelInstanceDTO[];
  onRefresh: () => Promise<void>;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

interface CapabilityItem {
  id: string;
  name: string;
  risk: string;
  tone: "green" | "orange" | "red" | "accent" | "neutral";
  desc: string;
}

interface CapabilityGroup {
  title: string;
  desc: string;
  items: CapabilityItem[];
}

const CAPABILITY_GROUPS: CapabilityGroup[] = [
  {
    title: "记忆与知识库",
    desc: "查历史、读规范、沉淀结论",
    items: [
      {
        id: "alex_context_search",
        name: "检索历史与知识库",
        risk: "只读",
        tone: "green",
        desc: "按关键词全文检索过往对话、事项与 brain/ 知识库，回答「之前怎么定的」。",
      },
      {
        id: "alex_brain_read",
        name: "读取知识库文档",
        risk: "只读",
        tone: "green",
        desc: "按路径读取 brain/ 里的 ADR、手册、架构文档与项目上下文。",
      },
      {
        id: "alex_brain_write",
        name: "写入知识库文档",
        risk: "写入",
        tone: "orange",
        desc: "把新方案、总结或文档写入 brain/ 并自动 Git 提交（通常仅授权给执行类 Agent）。",
      },
      {
        id: "alex_context_pin",
        name: "钉选关键结论",
        risk: "写入",
        tone: "orange",
        desc: "把重要业务约束钉进当前事项的 ContextPack，防止后续步骤遗忘。",
      },
      {
        id: "alex_context_pitfall",
        name: "记录踩坑教训",
        risk: "写入",
        tone: "orange",
        desc: "把排查出的真实坑点沉淀下来，避免未来其他 Agent 重复踩坑。",
      },
    ],
  },
  {
    title: "任务派发与定时跟进",
    desc: "把重活交给后台，或约定时间自动巡检",
    items: [
      {
        id: "alex_open_matter",
        name: "派发后台事项",
        risk: "编排",
        tone: "accent",
        desc: "前厅管家核心能力：遇到编码/排查/长耗时任务时，自动开独立事项交给隔离 Worker。",
      },
      {
        id: "alex_plan_steps",
        name: "拆解多步执行计划",
        risk: "编排",
        tone: "accent",
        desc: "在一个事项内生成有依赖关系的 Step DAG（适合研发 Worker，管家通常不需要）。",
      },
      {
        id: "alex_schedule_wakeup",
        name: "预约定时唤醒",
        risk: "定时",
        tone: "neutral",
        desc: "设置「30 分钟后看下 CI」或固定时间自动唤醒当前话题继续推进。",
      },
      {
        id: "alex_list_timers",
        name: "查看已有定时任务",
        risk: "只读",
        tone: "green",
        desc: "列出当前或全局生效的提醒与巡检计划。",
      },
      {
        id: "alex_cancel_timer",
        name: "取消定时任务",
        risk: "定时",
        tone: "neutral",
        desc: "撤销不再需要的等待或定时提醒。",
      },
    ],
  },
  {
    title: "交付物发布",
    desc: "面向人类的可视化输出",
    items: [
      {
        id: "alex_publish_html",
        name: "发布可交互 HTML 页面",
        risk: "交付",
        tone: "accent",
        desc: "把报告、原型或仪表盘发布成独立的 /p/{id} 可分享网页链接。",
      },
      {
        id: "alex_post_update",
        name: "分段发送自然消息",
        risk: "交互",
        tone: "accent",
        desc: "在当前会话即时发出一条无外框的自然进展/结论消息，与后续审批卡片或收尾回复天然分段（自动去重）。",
      },
    ],
  },
  {
    title: "空间与拓扑自管理",
    desc: "查看或管理当前空间的节点、项目、目录与仓库及非敏感渠道路由",
    items: [
      {
        id: "alex_list_nodes",
        name: "查看计算节点状态",
        risk: "只读",
        tone: "green",
        desc: "查看各节点在线状态、槽位、版本及 Harness 熔断健康度。",
      },
      {
        id: "alex_list_projects",
        name: "查看空间项目",
        risk: "只读",
        tone: "green",
        desc: "列出当前空间内的项目及其关联的目录与仓库。",
      },
      {
        id: "alex_list_repositories",
        name: "查看目录与仓库",
        risk: "只读",
        tone: "green",
        desc: "列出当前空间已登记的目录与仓库、主机绑定路径及反向关联项目。",
      },
      {
        id: "alex_inspect_node_path",
        name: "探测节点路径",
        risk: "只读",
        tone: "green",
        desc: "无副作用探测节点绝对路径是否为 Git 仓库或普通目录。",
      },
      {
        id: "alex_list_channels",
        name: "查看渠道实例",
        risk: "只读",
        tone: "green",
        desc: "查看当前空间关联渠道的路由模式与运行状态（绝不返回密钥）。",
      },
      {
        id: "alex_create_project",
        name: "新建空间项目",
        risk: "写入",
        tone: "orange",
        desc: "在当前空间新建项目，并可同事务关联已有目录或仓库。",
      },
      {
        id: "alex_register_repository",
        name: "注册目录或仓库",
        risk: "写入",
        tone: "orange",
        desc: "登记本地目录或托管 Git 镜像并绑定主机（复用敏感路径与节点边界守卫）。",
      },
      {
        id: "alex_link_project_repository",
        name: "关联仓库到项目",
        risk: "写入",
        tone: "orange",
        desc: "将当前空间已有目录或仓库挂载到指定项目。",
      },
      {
        id: "alex_unlink_project_repository",
        name: "解除项目仓库关联",
        risk: "写入",
        tone: "orange",
        desc: "解除项目引用，保留空间池记录且绝不删宿主机文件。",
      },
      {
        id: "alex_verify_repo_binding",
        name: "校验仓库节点绑定",
        risk: "写入",
        tone: "neutral",
        desc: "重新探活指定主机上的目录或 Git 远端状态。",
      },
      {
        id: "alex_update_channel_routing",
        name: "调整渠道路由模式",
        risk: "高危",
        tone: "red",
        desc: "仅在非群聊私密会话内切换 p2p_mode、重置私聊绑定或启停实例（禁改密钥）。",
      },
    ],
  },
  {
    title: "Vault 密钥（敏感）",
    desc: "默认关闭，仅在确有自动化凭据需求时按最小权限开启",
    items: [
      {
        id: "alex_secret_list",
        name: "查看可用密钥名",
        risk: "只读",
        tone: "neutral",
        desc: "仅返回 Vault 中已存密钥的名称清单，绝不返回明文值。",
      },
      {
        id: "alex_secret_use",
        name: "向沙箱注入密钥",
        risk: "高危",
        tone: "red",
        desc: "在目标 Node 执行环境按环境变量一次性注入密钥（切勿授权给对外接待分身）。",
      },
    ],
  },
];

const ROUTER_DEFAULT_TOOLS = [
  "alex_context_search",
  "alex_brain_read",
  "alex_open_matter",
  "alex_post_update",
  "alex_schedule_wakeup",
  "alex_cancel_timer",
  "alex_list_timers",
  "alex_list_nodes",
  "alex_list_projects",
  "alex_list_repositories",
  "alex_inspect_node_path",
  "alex_list_channels",
  "alex_create_project",
  "alex_register_repository",
  "alex_link_project_repository",
  "alex_unlink_project_repository",
  "alex_verify_repo_binding",
  "alex_update_channel_routing",
];

const WORKER_DEFAULT_TOOLS = [
  "alex_context_search",
  "alex_brain_read",
  "alex_brain_write",
  "alex_plan_steps",
  "alex_context_pin",
  "alex_context_pitfall",
  "alex_publish_html",
  "alex_post_update",
  "alex_schedule_wakeup",
  "alex_cancel_timer",
  "alex_list_timers",
];

const MINIMAL_READONLY_TOOLS = ["alex_context_search", "alex_brain_read"];

type AgentEditorTab = "caps" | "basic" | "persona";

export function AgentsPanel({
  spaces = [],
  defaultSpaceId = "",
  agents,
  loading,
  nodes,
  channels,
  onRefresh,
  onNotify,
}: AgentsPanelProps) {
  const fallbackSpace = defaultSpaceId || resolveDefaultSpaceId(spaces);
  const [selectedId, setSelectedId] = useState<string>("");
  const [creating, setCreating] = useState(false);
  const [editorTab, setEditorTab] = useState<AgentEditorTab>("caps");
  const [docTab, setDocTab] = useState<"soul" | "memory">("soul");
  const [saving, setSaving] = useState(false);
  const [deleting, setDeleting] = useState(false);

  // Form fields
  const [slugId, setSlugId] = useState("");
  const [spaceId, setSpaceId] = useState(fallbackSpace);
  const [name, setName] = useState("");
  const [role, setRole] = useState<"router" | "worker">("router");
  const [description, setDescription] = useState("");
  const [defaultHarness, setDefaultHarness] = useState("");
  const [defaultModel, setDefaultModel] = useState("");
  const [defaultEffort, setDefaultEffort] = useState("");
  const [defaultNodeId, setDefaultNodeId] = useState("");
  const [defaultWorkdir, setDefaultWorkdir] = useState("");
  const [delegateWorkerId, setDelegateWorkerId] = useState("");
  const [readonlyDefault, setReadonlyDefault] = useState(true);
  const [enabled, setEnabled] = useState(true);
  const [allowedTools, setAllowedTools] = useState<string[]>(ROUTER_DEFAULT_TOOLS);
  const [soulMarkdown, setSoulMarkdown] = useState("");
  const [memoryMarkdown, setMemoryMarkdown] = useState("");
  const [quickWiringId, setQuickWiringId] = useState<string | null>(null);

  const routerAgents = useMemo(() => agents.filter((a) => a.role === "router"), [agents]);
  const workerAgents = useMemo(() => agents.filter((a) => a.role === "worker"), [agents]);
  const callersByWorker = useMemo(() => {
    const m = new Map<string, AgentProfileDTO[]>();
    for (const r of routerAgents) {
      if (!r.delegate_worker_id) continue;
      const list = m.get(r.delegate_worker_id) ?? [];
      list.push(r);
      m.set(r.delegate_worker_id, list);
    }
    return m;
  }, [routerAgents]);

  const harnessOptions = useMemo(() => {
    const set = new Set<string>(["agy", "claude-code", "codex"]);
    for (const n of nodes) {
      for (const h of n.harness_instances ?? []) set.add(h);
    }
    return Array.from(set);
  }, [nodes]);

  const hydrateFromProfile = useCallback((p: AgentProfileDTO) => {
    setSlugId(p.id);
    setSpaceId(p.space_id || fallbackSpace);
    setName(p.name);
    setRole(p.role);
    setDescription(p.description ?? "");
    setDefaultHarness(p.default_harness ?? "");
    setDefaultModel(p.default_model ?? "");
    setDefaultEffort(p.default_effort ?? "");
    setDefaultNodeId(p.default_node_id ?? "");
    setDefaultWorkdir(p.default_workdir ?? "");
    setDelegateWorkerId(p.delegate_worker_id ?? "");
    setReadonlyDefault(p.readonly_default);
    setEnabled(p.enabled);
    setAllowedTools(p.allowed_tools ?? []);
    setSoulMarkdown(p.soul_markdown ?? "");
    setMemoryMarkdown(p.memory_markdown ?? "");
  }, [fallbackSpace]);

  useEffect(() => {
    if (creating) return;
    if (agents.length === 0) {
      setSelectedId("");
      return;
    }
    const existing = agents.find((a) => a.id === selectedId) ?? agents[0];
    if (existing) {
      if (existing.id !== selectedId) setSelectedId(existing.id);
      hydrateFromProfile(existing);
    }
  }, [agents, creating, selectedId, hydrateFromProfile]);

  const startCreate = () => {
    setCreating(true);
    setSelectedId("");
    setEditorTab("basic");
    setDocTab("soul");
    setSlugId("");
    setSpaceId(fallbackSpace);
    setName("");
    setRole("router");
    setDescription("");
    setDefaultHarness("agy");
    setDefaultModel("");
    setDefaultEffort("");
    setDefaultNodeId(nodes[0]?.id ?? "");
    setDefaultWorkdir("");
    setDelegateWorkerId(workerAgents[0]?.id ?? "");
    setReadonlyDefault(true);
    setEnabled(true);
    setAllowedTools(ROUTER_DEFAULT_TOOLS);
    setSoulMarkdown(
      "# 人格与边界\n- 结论先行，简洁直接。\n- 耗时编码或跨仓库任务请调用 `alex_open_matter` 交给隔离 Worker。",
    );
    setMemoryMarkdown("# 瘦记忆索引\n- 仅记录外部查不到的稳定偏好与关键路径指针");
  };

  const toggleTool = (toolName: string) => {
    setAllowedTools((prev) =>
      prev.includes(toolName) ? prev.filter((t) => t !== toolName) : [...prev, toolName],
    );
  };

  const applyToolPreset = (kind: "router" | "worker" | "minimal") => {
    if (kind === "router") {
      setAllowedTools(ROUTER_DEFAULT_TOOLS);
      onNotify("info", "已套用「前厅管家推荐」6 项只读与编排能力（记得保存）");
    } else if (kind === "worker") {
      setAllowedTools(WORKER_DEFAULT_TOOLS);
      onNotify("info", "已套用「研发 Worker 推荐」7 项读写与交付能力（记得保存）");
    } else {
      setAllowedTools(MINIMAL_READONLY_TOOLS);
      onNotify("info", "已套用「极简只读」2 项基础能力（记得保存）");
    }
  };

  const handleSave = async () => {
    if (saving) return;
    const cleanName = name.trim();
    if (!cleanName) {
      onNotify("error", "请填写显示名称");
      return;
    }
    setSaving(true);
    try {
      if (creating) {
        const cleanId = slugId.trim().toLowerCase();
        if (!cleanId) {
          onNotify("error", "请填写英文档案 ID（如 personal-alex）");
          setSaving(false);
          return;
        }
        const created = await api.createAgentProfile({
          id: cleanId,
          space_id: spaceId.trim() || fallbackSpace || undefined,
          name: cleanName,
          role,
          description: description.trim() || undefined,
          default_harness: defaultHarness || undefined,
          default_model: defaultModel.trim() || undefined,
          default_effort: defaultEffort || undefined,
          default_node_id: defaultNodeId || undefined,
          default_workdir: defaultWorkdir.trim() || undefined,
          delegate_worker_id: role === "router" ? delegateWorkerId || undefined : "",
          allowed_tools: allowedTools,
          readonly_default: readonlyDefault,
          enabled,
          soul_markdown: soulMarkdown,
          memory_markdown: memoryMarkdown,
        });
        setCreating(false);
        setSelectedId(created.id);
        onNotify("success", `已创建 Agent 档案「${created.name}」`);
      } else if (selectedId) {
        const updated = await api.updateAgentProfile(selectedId, {
          space_id: spaceId.trim() || fallbackSpace || undefined,
          name: cleanName,
          role,
          description: description.trim(),
          default_harness: defaultHarness,
          default_model: defaultModel.trim(),
          default_effort: defaultEffort,
          default_node_id: defaultNodeId,
          default_workdir: defaultWorkdir.trim(),
          delegate_worker_id: role === "router" ? delegateWorkerId : "",
          allowed_tools: allowedTools,
          readonly_default: readonlyDefault,
          enabled,
          soul_markdown: soulMarkdown,
          memory_markdown: memoryMarkdown,
        });
        onNotify("success", `已保存「${updated.name}」（同步写入 brain/agents/${updated.id}/）`);
      }
      await onRefresh();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存 Agent 档案失败");
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async () => {
    if (!selectedId || deleting) return;
    if (!window.confirm(`确定删除 Agent 档案「${name || selectedId}」？`)) return;
    setDeleting(true);
    try {
      await api.deleteAgentProfile(selectedId);
      setSelectedId("");
      onNotify("info", `已删除 Agent 档案 ${selectedId}`);
      await onRefresh();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "删除失败");
    } finally {
      setDeleting(false);
    }
  };

  const boundChannelsByAgent = useMemo(() => {
    const map = new Map<string, ChannelInstanceDTO[]>();
    for (const ch of channels) {
      if (!ch.agent_id) continue;
      const list = map.get(ch.agent_id) ?? [];
      list.push(ch);
      map.set(ch.agent_id, list);
    }
    return map;
  }, [channels]);

  const activeBoundChannels = selectedId ? boundChannelsByAgent.get(selectedId) ?? [] : [];

  const handleQuickDelegateChange = async (routerProfile: AgentProfileDTO, nextWorkerId: string) => {
    setQuickWiringId(routerProfile.id);
    try {
      await api.updateAgentProfile(routerProfile.id, {
        delegate_worker_id: nextWorkerId,
      });
      if (selectedId === routerProfile.id) {
        setDelegateWorkerId(nextWorkerId);
      }
      const targetName =
        workerAgents.find((w) => w.id === nextWorkerId)?.name || nextWorkerId || "不自动派工";
      onNotify("success", `已更新「${routerProfile.name}」默认派工执行器 → ${targetName}`);
      await onRefresh();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "更新派工关系失败");
    } finally {
      setQuickWiringId(null);
    }
  };

  return (
    <div key="tab-agents" className="ade-tab-enter space-y-5">
      {/* Page Header */}
      <div className="flex flex-wrap items-end justify-between gap-3 border-b border-line pb-3.5">
        <div className="min-w-0">
          <h2 className="text-[17px] font-semibold tracking-tight text-ink">Agent 分工体系</h2>
          <p className="mt-1 text-[12.5px] text-ink-3">
            彻底分清两类角色：<strong>「接待分身」</strong>是你直接对话的入口；<strong>「后台执行器」</strong>是接待分身遇到写代码/长耗时任务时自动叫来干活的专职工种。
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button variant="secondary" size="xs" disabled={loading} onClick={() => void onRefresh()}>
            <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
            刷新
          </Button>
          <Button variant="primary" size="xs" onClick={startCreate}>
            <Plus className="size-3.5" />
            新建 Agent
          </Button>
        </div>
      </div>

      {agents.length === 0 && !creating ? (
        <div className="ade-card flex flex-col items-center justify-center gap-2 px-6 py-10 text-center text-[12.5px] text-ink-3">
          <Bot className="size-6 opacity-50" />
          <p>尚未创建 Agent 档案，点击右上角「新建 Agent」开始配置。</p>
        </div>
      ) : (
        <div className="space-y-4">
          {/* TIER 1: RECEPTIONISTS (DIRECTLY BOUND TO USER CHANNELS) */}
          <div className="space-y-3 rounded-[11px] border border-line bg-inset/50 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-[13.5px] font-semibold text-ink">
                <ValuePill tone="accent">第一层</ValuePill>
                <span>接待分身（直接跟你对话 · {routerAgents.length} 位）</span>
              </div>
              <span className="text-[11.5px] text-ink-3">
                规则：1 个外部 Bot 固定绑定 1 位接待分身；Web 与多个 Bot 可共用同一位
              </span>
            </div>

            {routerAgents.length === 0 ? (
              <div className="rounded-[8px] border border-dashed border-line px-4 py-5 text-center text-[12px] text-ink-3">
                暂无接待分身。
              </div>
            ) : (
              <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                {routerAgents.map((a) => {
                  const active = !creating && a.id === selectedId;
                  const boundList = boundChannelsByAgent.get(a.id) ?? [];
                  const sp = findSpaceById(spaces, a.space_id);
                  const spTone = getSpaceToneStyle(sp?.tone);
                  const spLabel =
                    a.space_id === "shared" ? "跨空间共享" : sp?.name || a.space_id || "默认空间";
                  const isDefaultSpaceRouter = Boolean(sp?.is_default);
                  const entrances = [
                    ...(isDefaultSpaceRouter ? ["Web 总台"] : []),
                    ...boundList.map((c) => c.display_name),
                  ];
                  return (
                    <div
                      key={a.id}
                      onClick={() => {
                        setCreating(false);
                        setSelectedId(a.id);
                      }}
                      className={`flex cursor-pointer flex-col gap-2.5 rounded-[9px] border p-3.5 transition-colors ${
                        active
                          ? "border-accent bg-accent-tint/45"
                          : "border-line bg-surface hover:border-line-strong"
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span className="truncate text-[14px] font-semibold text-ink">{a.name}</span>
                        <span
                          className={`inline-flex shrink-0 items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium ${spTone.pillClass}`}
                        >
                          <span className={`size-1.5 rounded-full ${spTone.dotClass}`} />
                          <span>
                            {spLabel}
                            {a.readonly_default ? " · 只读" : ""}
                          </span>
                        </span>
                      </div>
                      <p className="line-clamp-2 text-[12px] leading-relaxed text-ink-2">
                        {a.description || "只读接待与任务派发入口"}
                      </p>
                      <div className="rounded-[7px] bg-inset/80 px-2.5 py-1.5 text-[11.5px] text-ink-2">
                        <strong className="text-ink">承接入口：</strong>
                        {entrances.length > 0 ? entrances.join(" + ") : "暂未绑定渠道"}
                      </div>
                      <div
                        className="flex flex-wrap items-center justify-between gap-2 rounded-[7px] bg-inset/80 px-2.5 py-1.5 text-[11.5px] text-ink-2"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <strong className="text-ink">遇到重活自动派给：</strong>
                        <select
                          value={a.delegate_worker_id ?? ""}
                          disabled={quickWiringId === a.id}
                          onChange={(e) => void handleQuickDelegateChange(a, e.target.value)}
                          className="ade-input h-7 w-auto max-w-[190px] py-0 text-[11.5px]"
                        >
                          <option value="">不自动派工（仅提醒我）</option>
                          {workerAgents.map((w) => (
                            <option key={w.id} value={w.id}>
                              {w.name} ({w.id})
                            </option>
                          ))}
                        </select>
                      </div>
                      <div className="flex items-center justify-between pt-0.5 font-mono text-[11px] text-ink-3">
                        <span>
                          {a.default_node_id || "自动调度"} · {a.default_harness || "默认"} ·{" "}
                          {a.allowed_tools?.length ?? 0} 项权限
                        </span>
                        <span className="font-sans text-[11.5px] text-accent">
                          {active ? "编辑中" : "点击编辑"}
                        </span>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>

          {/* TIER 2: BACKGROUND WORKERS (EXPLICIT TRIGGER EXPLANATION & REVERSE CALLERS) */}
          <div className="space-y-3 rounded-[11px] border border-line bg-inset/50 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-[13.5px] font-semibold text-ink">
                <ValuePill tone="green">第二层</ValuePill>
                <span>后台执行器（不直接绑定聊天机器人 · {workerAgents.length} 个）</span>
              </div>
              <span className="text-[11.5px] text-ink-3">
                触发时机：① 接待分身派发后台事项或命中派工规则时自动接管；② 话题内手动切入读写执行
              </span>
            </div>

            {workerAgents.length === 0 ? (
              <div className="rounded-[8px] border border-dashed border-line px-4 py-5 text-center text-[12px] text-ink-3">
                暂无后台执行器，可在右上角新建 role = 后台执行器。
              </div>
            ) : (
              <div className="space-y-2.5">
                {workerAgents.map((w) => {
                  const active = !creating && w.id === selectedId;
                  const callers = callersByWorker.get(w.id) ?? [];
                  return (
                    <div
                      key={w.id}
                      onClick={() => {
                        setCreating(false);
                        setSelectedId(w.id);
                      }}
                      className={`flex cursor-pointer flex-col gap-2 rounded-[9px] border p-3.5 transition-colors ${
                        active
                          ? "border-accent bg-accent-tint/45"
                          : "border-line bg-surface hover:border-line-strong"
                      }`}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-[14px] font-semibold text-ink">{w.name}</span>
                          <ValuePill tone="green">
                            {w.readonly_default ? "只读执行器" : "隔离 Worktree 读写"}
                          </ValuePill>
                          <span className="font-mono text-[11px] text-ink-3">{w.id}</span>
                        </div>
                        <span className="text-[11.5px] text-accent">
                          {active ? "编辑中" : "点击编辑详情"}
                        </span>
                      </div>
                      <p className="text-[12px] leading-relaxed text-ink-2">
                        {w.description || "专职后台改代码、跑测试、修 Bug 与交付报告"}
                      </p>
                      <div className="flex flex-wrap items-center gap-2 rounded-[7px] bg-inset/80 px-2.5 py-1.5 text-[11.5px] text-ink-2">
                        <strong className="text-ink">当前被谁调用：</strong>
                        {callers.length > 0 ? (
                          callers.map((c) => (
                            <ValuePill key={c.id} tone="accent">
                              {c.name} 遇重活时自动委派
                            </ValuePill>
                          ))
                        ) : (
                          <span className="text-ink-3">暂未绑定自动委派（可在上方接待分身卡片指定，或在总台规则中派工）</span>
                        )}
                        <span className="text-ink-3">·</span>
                        <span className="font-mono text-ink-3">
                          {w.default_node_id || "自动调度"} · {w.default_harness || "默认"} ·{" "}
                          {w.allowed_tools?.length ?? 0} 项权限
                        </span>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Focused Single-Agent Editor with 3 Sub-Tabs */}
      {(creating || selectedId) && (
        <section className="ade-card overflow-hidden p-5">
          {/* Card Header */}
          <div className="flex flex-wrap items-start justify-between gap-3 pb-3.5">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="text-[15px] font-semibold text-ink">
                  {creating ? "新建 Agent 档案" : name || selectedId}
                </h3>
                <ValuePill tone={role === "router" ? "accent" : "green"}>
                  {role === "router"
                    ? "前厅管家 · 只读保护"
                    : readonlyDefault
                      ? "执行 Worker · 只读"
                      : "后台执行器 · 隔离读写"}
                </ValuePill>
                {!creating && <span className="font-mono text-[11.5px] text-ink-3">{selectedId}</span>}
              </div>
              <p className="mt-1 text-[12px] text-ink-3">
                {creating
                  ? "英文档案 ID 将用于 brain/agents/<id>/ 目录命名，创建后不可修改。"
                  : description || "尚未填写职责说明"}
              </p>
            </div>
            <div className="flex items-center gap-2">
              {creating ? (
                <Button variant="secondary" size="xs" onClick={() => setCreating(false)}>
                  取消
                </Button>
              ) : (
                <Button
                  variant="secondary"
                  size="xs"
                  disabled={deleting}
                  onClick={() => void handleDelete()}
                  className="text-red hover:bg-red-tint"
                >
                  <Trash2 className="size-3.5" />
                  删除
                </Button>
              )}
              <Button variant="primary" size="xs" disabled={saving} onClick={() => void handleSave()}>
                <Save className="size-3.5" />
                {saving ? "保存中…" : creating ? "创建档案" : "保存修改"}
              </Button>
            </div>
          </div>

          {/* 3 Clear Sub-Tabs */}
          <div className="mb-4 flex flex-wrap gap-1 border-b border-line">
            <button
              type="button"
              onClick={() => setEditorTab("caps")}
              className={`-mb-px border-b-2 px-3.5 py-2 text-[12.5px] font-medium transition-colors ${
                editorTab === "caps"
                  ? "border-accent font-semibold text-ink"
                  : "border-transparent text-ink-3 hover:text-ink"
              }`}
            >
              能力权限（{allowedTools.length} 项已开）
            </button>
            <button
              type="button"
              onClick={() => setEditorTab("basic")}
              className={`-mb-px border-b-2 px-3.5 py-2 text-[12.5px] font-medium transition-colors ${
                editorTab === "basic"
                  ? "border-accent font-semibold text-ink"
                  : "border-transparent text-ink-3 hover:text-ink"
              }`}
            >
              身份与执行环境
            </button>
            <button
              type="button"
              onClick={() => setEditorTab("persona")}
              className={`-mb-px border-b-2 px-3.5 py-2 text-[12.5px] font-medium transition-colors ${
                editorTab === "persona"
                  ? "border-accent font-semibold text-ink"
                  : "border-transparent text-ink-3 hover:text-ink"
              }`}
            >
              人格与记忆文档
            </button>
          </div>

          {/* Sub-tab 1: Grouped Human-Readable Capabilities */}
          {editorTab === "caps" && (
            <div className="space-y-3.5">
              <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-[8px] border border-line bg-inset/70 px-3.5 py-2.5 text-[12px] text-ink-2">
                <div className="min-w-0 flex-1 leading-relaxed">
                  <strong className="text-ink">这里控制的是 Alex 内置 MCP 工具权限</strong>
                  （并非编码框架里的 Prompt Skill）。未开启的能力在{" "}
                  <code className="font-mono">/mcp</code> 网关层<strong>直接不可见且物理禁止调用</strong>。
                </div>
                <div className="flex flex-wrap items-center gap-1.5">
                  <Button variant="secondary" size="xs" onClick={() => applyToolPreset("router")}>
                    套用管家推荐 (6)
                  </Button>
                  <Button variant="secondary" size="xs" onClick={() => applyToolPreset("worker")}>
                    套用研发推荐 (7)
                  </Button>
                  <Button variant="secondary" size="xs" onClick={() => applyToolPreset("minimal")}>
                    极简只读 (2)
                  </Button>
                </div>
              </div>

              {CAPABILITY_GROUPS.map((group) => {
                const onCount = group.items.filter((it) => allowedTools.includes(it.id)).length;
                return (
                  <div key={group.title} className="overflow-hidden rounded-[9px] border border-line">
                    <div className="flex items-center justify-between gap-2 border-b border-line bg-inset/70 px-3.5 py-2 text-[12px]">
                      <span className="font-semibold text-ink-2">
                        {group.title}{" "}
                        <span className="font-normal text-ink-3">· {group.desc}</span>
                      </span>
                      <span className="text-[11.5px] text-ink-3">
                        {onCount}/{group.items.length} 已开启
                      </span>
                    </div>
                    <div className="divide-y divide-line">
                      {group.items.map((item) => {
                        const on = allowedTools.includes(item.id);
                        return (
                          <div
                            key={item.id}
                            role="switch"
                            aria-checked={on}
                            tabIndex={0}
                            onClick={() => toggleTool(item.id)}
                            onKeyDown={(e) => {
                              if (e.key === " " || e.key === "Enter") {
                                e.preventDefault();
                                toggleTool(item.id);
                              }
                            }}
                            className="flex cursor-pointer items-start justify-between gap-3.5 px-3.5 py-2.5 transition-colors hover:bg-hover/40"
                          >
                            <div className="min-w-0">
                              <div className="flex flex-wrap items-center gap-1.5 text-[13px] font-medium text-ink">
                                <span>{item.name}</span>
                                <ValuePill tone={item.tone}>{item.risk}</ValuePill>
                                <span className="font-mono text-[11px] text-ink-3">{item.id}</span>
                              </div>
                              <p className="mt-0.5 text-[12px] text-ink-3">{item.desc}</p>
                            </div>
                            <span
                              className={`relative mt-0.5 inline-flex h-5 w-9 shrink-0 rounded-full transition-colors ${
                                on ? "bg-accent" : "bg-line-strong"
                              }`}
                            >
                              <span
                                className={`mt-0.5 size-4 rounded-full bg-white shadow-sm transition-transform ${
                                  on ? "translate-x-4.5" : "translate-x-0.5"
                                }`}
                              />
                            </span>
                          </div>
                        );
                      })}
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          {/* Sub-tab 2: Identity & Execution Environment */}
          {editorTab === "basic" && (
            <div className="space-y-4">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                {creating && (
                  <label className="flex flex-col gap-1 text-[12px] text-ink-2">
                    <span>档案 ID（英文 slug）</span>
                    <input
                      type="text"
                      value={slugId}
                      onChange={(e) => setSlugId(e.target.value)}
                      placeholder="personal-alex"
                      className="ade-input font-mono text-[12.5px]"
                    />
                  </label>
                )}
                <label className="flex flex-col gap-1 text-[12px] text-ink-2">
                  <span>显示名称</span>
                  <input
                    type="text"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="Alex 主助理"
                    className="ade-input text-[12.5px]"
                  />
                </label>
                <label className="flex flex-col gap-1 text-[12px] text-ink-2">
                  <span>所属空间</span>
                  <select
                    value={spaceId || fallbackSpace}
                    onChange={(e) => setSpaceId(e.target.value)}
                    className="ade-input text-[12.5px]"
                  >
                    {spaceId && spaceId !== "shared" && !spaces.some((s) => s.id === spaceId) && (
                      <option value={spaceId}>{spaceId}</option>
                    )}
                    {spaces.map((s) => (
                      <option key={s.id} value={s.id}>
                        {s.name} ({s.id})
                      </option>
                    ))}
                    <option value="shared">shared（跨空间共享 Worker）</option>
                  </select>
                </label>
                <label className="flex flex-col gap-1 text-[12px] text-ink-2">
                  <span>角色定位</span>
                  <select
                    value={role}
                    onChange={(e) => {
                      const next = e.target.value as "router" | "worker";
                      setRole(next);
                      if (next === "router") setReadonlyDefault(true);
                    }}
                    className="ade-input text-[12.5px]"
                  >
                    <option value="router">前厅管家（Router · 默认只读，重活派发给 Worker）</option>
                    <option value="worker">后台执行器（Worker · 允许在隔离 Worktree 读写代码）</option>
                  </select>
                </label>
                <label className="flex flex-col gap-1 text-[12px] text-ink-2 sm:col-span-2">
                  <span>职责说明（展示在档案分工卡片与渠道绑定选择器中）</span>
                  <input
                    type="text"
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder="说明该分身的职责边界与典型场景"
                    className="ade-input text-[12.5px]"
                  />
                </label>
                <label className="flex flex-col gap-1 text-[12px] text-ink-2">
                  <span>默认执行节点</span>
                  <select
                    value={defaultNodeId}
                    onChange={(e) => setDefaultNodeId(e.target.value)}
                    className="ade-input font-mono text-[12px]"
                  >
                    <option value="">自动调度</option>
                    {nodes.map((n) => (
                      <option key={n.id} value={n.id}>
                        {n.id} ({n.state})
                      </option>
                    ))}
                  </select>
                </label>
                <label className="flex flex-col gap-1 text-[12px] text-ink-2">
                  <span>默认 Harness</span>
                  <select
                    value={defaultHarness}
                    onChange={(e) => setDefaultHarness(e.target.value)}
                    className="ade-input font-mono text-[12px]"
                  >
                    <option value="">跟随会话选择</option>
                    {harnessOptions.map((h) => (
                      <option key={h} value={h}>
                        {h}
                      </option>
                    ))}
                  </select>
                </label>
                <label className="flex flex-col gap-1 text-[12px] text-ink-2 sm:col-span-2">
                  <span>默认工作目录</span>
                  <input
                    type="text"
                    value={defaultWorkdir}
                    onChange={(e) => setDefaultWorkdir(e.target.value)}
                    placeholder="留空表示按话题动态指定（如 /path/to/repo）"
                    className="ade-input font-mono text-[12px]"
                  />
                </label>
              </div>

              {!creating && (
                <div className="flex flex-wrap items-center gap-2 rounded-[8px] bg-inset/70 px-3.5 py-2.5 text-[12px] text-ink-2">
                  {activeBoundChannels.length > 0 ? (
                    <>
                      <span>已绑定入口渠道：</span>
                      {activeBoundChannels.map((c) => (
                        <ValuePill key={c.id} tone="accent">
                          {c.display_name}
                        </ValuePill>
                      ))}
                    </>
                  ) : (
                    <span className="text-ink-3">
                      {role === "worker"
                        ? "不直接对外接客：由前厅管家调用「派发后台事项」后自动调度此执行器。"
                        : "暂未绑定外部渠道（可在左侧「消息渠道」中指定绑定到此档案）。"}
                    </span>
                  )}
                </div>
              )}

              <details className="rounded-[8px] border border-line bg-inset/50 px-3.5 py-2.5">
                <summary className="cursor-pointer text-[12px] font-medium text-ink-2 select-none">
                  高级运行选项：默认模型 · 思考强度 · 只读与启用开关
                </summary>
                <div className="mt-3 grid grid-cols-1 gap-3 border-t border-line/70 pt-3 sm:grid-cols-3">
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                    <span>默认模型</span>
                    <input
                      type="text"
                      value={defaultModel}
                      onChange={(e) => setDefaultModel(e.target.value)}
                      placeholder="留空用 Harness 默认"
                      className="ade-input font-mono text-[12px]"
                    />
                  </label>
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-3">
                    <span>默认思考强度</span>
                    <select
                      value={defaultEffort}
                      onChange={(e) => setDefaultEffort(e.target.value)}
                      className="ade-input font-mono text-[12px]"
                    >
                      <option value="">默认</option>
                      <option value="low">low</option>
                      <option value="medium">medium</option>
                      <option value="high">high</option>
                    </select>
                  </label>
                  <div className="flex flex-col justify-end gap-2 text-[12px] text-ink-2">
                    <label className="flex cursor-pointer items-center gap-2 select-none">
                      <input
                        type="checkbox"
                        checked={readonlyDefault}
                        onChange={(e) => setReadonlyDefault(e.target.checked)}
                        className="accent-[var(--accent)]"
                      />
                      <span>默认只读保护</span>
                    </label>
                    <label className="flex cursor-pointer items-center gap-2 select-none">
                      <input
                        type="checkbox"
                        checked={enabled}
                        onChange={(e) => setEnabled(e.target.checked)}
                        className="accent-[var(--accent)]"
                      />
                      <span>启用此档案</span>
                    </label>
                  </div>
                </div>
              </details>
            </div>
          )}

          {/* Sub-tab 3: Soul & Memory Docs */}
          {editorTab === "persona" && (
            <div className="space-y-3">
              <div className="rounded-[8px] border border-line bg-inset/70 px-3.5 py-2.5 text-[12px] leading-relaxed text-ink-2">
                <strong className="text-ink">两份文档怎么区分？</strong>{" "}
                <code className="font-mono">soul.md</code> 定义性格、回复风格与处事边界；{" "}
                <code className="font-mono">MEMORY.md</code> 是瘦索引（≤ 4000 字），只存外部搜不到的长期偏好与关键目录指针。两份均由 Git 托管在{" "}
                <code className="font-mono">brain/agents/&lt;id&gt;/</code>。
              </div>

              <div className="flex flex-wrap items-center gap-1.5">
                <Button
                  variant={docTab === "soul" ? "primary" : "secondary"}
                  size="xs"
                  onClick={() => setDocTab("soul")}
                >
                  soul.md（人格与边界）
                </Button>
                <Button
                  variant={docTab === "memory" ? "primary" : "secondary"}
                  size="xs"
                  onClick={() => setDocTab("memory")}
                >
                  MEMORY.md（长期偏好索引）
                </Button>
              </div>

              <textarea
                rows={10}
                value={docTab === "soul" ? soulMarkdown : memoryMarkdown}
                onChange={(e) =>
                  docTab === "soul"
                    ? setSoulMarkdown(e.target.value)
                    : setMemoryMarkdown(e.target.value)
                }
                placeholder={
                  docTab === "soul"
                    ? "描述该分身的性格、边界、委派规则…"
                    : "仅记录外部查不到的稳定偏好与关键目录指针（≤ 4000 字）…"
                }
                className="ade-input w-full resize-y font-mono text-[12px] leading-relaxed"
              />
            </div>
          )}
        </section>
      )}
    </div>
  );
}

interface TimersPanelProps {
  threads: ThreadDTO[];
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
  onTimersCountChange?: (count: number) => void;
}

export function TimersPanel({ threads, onNotify, onTimersCountChange }: TimersPanelProps) {
  const [timers, setTimers] = useState<ScheduledTimerDTO[]>([]);
  const [loading, setLoading] = useState(false);
  const [showCreate, setShowCreate] = useState(false);
  const [targetThreadId, setTargetThreadId] = useState("");
  const [delayMinutes, setDelayMinutes] = useState("30");
  const [cronExpr, setCronExpr] = useState("");
  const [reason, setReason] = useState("");
  const [prompt, setPrompt] = useState("");
  const [markWaiting, setMarkWaiting] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  const loadTimers = useCallback(async () => {
    setLoading(true);
    try {
      const list = await api.listScheduledTimers();
      setTimers(list);
      onTimersCountChange?.(list.length);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "加载定时任务失败");
    } finally {
      setLoading(false);
    }
  }, [onNotify, onTimersCountChange]);

  useEffect(() => {
    void loadTimers();
  }, [loadTimers]);

  useEffect(() => {
    if (!targetThreadId && threads.length > 0) {
      const main = threads.find((t) => t.kind === "main") ?? threads[0];
      if (main) setTargetThreadId(main.id);
    }
  }, [threads, targetThreadId]);

  const threadLabelById = useMemo(() => {
    const map = new Map<string, string>();
    for (const t of threads) {
      map.set(t.id, t.kind === "main" ? "总台主对话" : t.title || t.id.slice(0, 8));
    }
    return map;
  }, [threads]);

  const countByThread = useMemo(() => {
    const map = new Map<string, number>();
    for (const tm of timers) {
      map.set(tm.thread_id, (map.get(tm.thread_id) ?? 0) + 1);
    }
    return Array.from(map.entries());
  }, [timers]);

  const handleSchedule = async () => {
    const trimmedCron = cronExpr.trim();
    const mins = Number.parseFloat(delayMinutes);
    if (!targetThreadId || !prompt.trim() || (!trimmedCron && (Number.isNaN(mins) || mins <= 0))) {
      onNotify("error", "请选择目标话题、填写唤醒指令，并设置延迟分钟数或 5 段 Cron 表达式");
      return;
    }
    setSubmitting(true);
    try {
      await api.scheduleWakeupTimer({
        thread_id: targetThreadId,
        prompt: prompt.trim(),
        reason: reason.trim() || undefined,
        ...(trimmedCron
          ? {
              cron_expr: trimmedCron,
              timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || undefined,
            }
          : { delay_seconds: Math.max(10, Math.round(mins * 60)) }),
        mark_waiting_external: markWaiting || undefined,
      });
      setPrompt("");
      setReason("");
      setCronExpr("");
      setShowCreate(false);
      onNotify("success", trimmedCron ? `已创建周期定时计划（${trimmedCron}）` : "已预约持久化唤醒任务");
      await loadTimers();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "预约失败");
    } finally {
      setSubmitting(false);
    }
  };

  const handleCancel = async (id: string) => {
    try {
      await api.cancelScheduledTimer(id);
      onNotify("info", "已取消定时唤醒");
      await loadTimers();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "取消失败");
    }
  };

  return (
    <div key="tab-timers" className="ade-tab-enter space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3 border-b border-line pb-3.5">
        <div className="min-w-0">
          <h2 className="text-[17px] font-semibold tracking-tight text-ink">定时唤醒</h2>
          <p className="mt-1 text-[12.5px] text-ink-3">
            由总台或 Agent 通过「预约定时唤醒」创建的持久化提醒与巡检计划，0 Token 休眠、重启不丢失（单话题上限 8 条防风暴）。
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button variant="secondary" size="xs" disabled={loading} onClick={() => void loadTimers()}>
            <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
            刷新
          </Button>
          <Button variant="primary" size="xs" onClick={() => setShowCreate((v) => !v)}>
            <Plus className="size-3.5" />
            新增唤醒
          </Button>
        </div>
      </div>

      {showCreate && (
        <div className="ade-card space-y-3 p-4">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <label className="flex flex-col gap-1 text-[12px] text-ink-2">
              <span>所属话题流</span>
              <select
                value={targetThreadId}
                onChange={(e) => setTargetThreadId(e.target.value)}
                className="ade-input text-[12.5px]"
              >
                {threads.map((t) => (
                  <option key={t.id} value={t.id}>
                    {t.kind === "main" ? "总台主对话" : t.title || t.id.slice(0, 8)}
                  </option>
                ))}
              </select>
            </label>
            <label className="flex flex-col gap-1 text-[12px] text-ink-2">
              <span>周期 Cron（可选，5 段）</span>
              <input
                type="text"
                value={cronExpr}
                onChange={(e) => setCronExpr(e.target.value)}
                placeholder="如：0 9 * * *（留空走单次延迟）"
                className="ade-input font-mono text-[12.5px]"
              />
            </label>
            <label className="flex flex-col gap-1 text-[12px] text-ink-2">
              <span>单次延迟（分钟）</span>
              <input
                type="number"
                min={1}
                disabled={Boolean(cronExpr.trim())}
                value={delayMinutes}
                onChange={(e) => setDelayMinutes(e.target.value)}
                className="ade-input font-mono text-[12.5px] disabled:opacity-50"
              />
            </label>
            <label className="flex flex-col gap-1 text-[12px] text-ink-2">
              <span>原因摘要（可选）</span>
              <input
                type="text"
                value={reason}
                onChange={(e) => setReason(e.target.value)}
                placeholder="如：每日早报巡检"
                className="ade-input text-[12.5px]"
              />
            </label>
          </div>
          <label className="flex flex-col gap-1 text-[12px] text-ink-2">
            <span>唤醒时自动投递的指令</span>
            <textarea
              rows={2}
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              placeholder="例如：检查最新构建与线上状态，若通过则提醒我确认发布。"
              className="ade-input text-[12.5px]"
            />
          </label>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="flex cursor-pointer items-center gap-2 text-[12px] text-ink-2 select-none">
              <input
                type="checkbox"
                checked={markWaiting}
                onChange={(e) => setMarkWaiting(e.target.checked)}
                className="accent-[var(--accent)]"
              />
              <span>若为进行中事项，同步切入「等待外部」直到准点唤醒</span>
            </label>
            <div className="flex items-center gap-2">
              <Button variant="secondary" size="xs" onClick={() => setShowCreate(false)}>
                取消
              </Button>
              <Button
                variant="primary"
                size="xs"
                disabled={submitting}
                onClick={() => void handleSchedule()}
              >
                {submitting ? "提交中…" : "确认预约"}
              </Button>
            </div>
          </div>
        </div>
      )}

      {timers.length === 0 ? (
        <div className="ade-card flex flex-col items-center justify-center gap-2 px-6 py-12 text-center text-[12.5px] text-ink-3">
          <Clock className="size-5 opacity-50" />
          <p>当前 0 个待触发定时唤醒（100% 休眠 0 Token）。</p>
        </div>
      ) : (
        <div className="space-y-3">
          {timers.map((tm) => (
            <div
              key={tm.id}
              className="ade-card flex items-start justify-between gap-3 px-4 py-3.5"
            >
              <div className="min-w-0 flex-1 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-[13.5px] font-semibold text-ink">
                    {tm.reason || "定时唤醒"}
                  </span>
                  <ValuePill tone="accent">
                    {new Date(tm.fire_at).toLocaleString([], {
                      month: "2-digit",
                      day: "2-digit",
                      hour: "2-digit",
                      minute: "2-digit",
                    })}
                  </ValuePill>
                  {tm.cron_expr && (
                    <ValuePill tone="neutral">
                      ↻ {tm.cron_expr}
                      {tm.run_count ? ` · 已执行 ${tm.run_count} 次` : ""}
                    </ValuePill>
                  )}
                </div>
                <p className="text-[12.5px] text-ink-2">{tm.prompt}</p>
                <div className="flex flex-wrap gap-x-2 text-[11.5px] text-ink-3">
                  <span>所属话题流：{threadLabelById.get(tm.thread_id) ?? tm.thread_id.slice(0, 8)}</span>
                  {tm.cancel_on_key && (
                    <>
                      <span>·</span>
                      <span className="font-mono">key: {tm.cancel_on_key}</span>
                    </>
                  )}
                </div>
              </div>
              <Button
                variant="secondary"
                size="xs"
                onClick={() => void handleCancel(tm.id)}
                className="shrink-0 text-red hover:bg-red-tint"
              >
                取消
              </Button>
            </div>
          ))}

          {countByThread.length > 0 && (
            <details className="rounded-[8px] border border-line bg-inset/50 px-3.5 py-2.5">
              <summary className="cursor-pointer text-[12px] font-medium text-ink-2 select-none">
                各话题水位统计（上限 8 条 / 话题）
              </summary>
              <div className="mt-2.5 grid grid-cols-1 gap-2 border-t border-line/70 pt-2.5 sm:grid-cols-2">
                {countByThread.map(([tid, cnt]) => {
                  const pct = Math.min(100, Math.round((cnt / 8) * 100));
                  const atCap = cnt >= 8;
                  return (
                    <div key={tid} className="rounded-[8px] bg-surface p-2.5">
                      <div className="flex items-center justify-between gap-2 text-[12px]">
                        <span className="truncate font-medium text-ink">
                          {threadLabelById.get(tid) ?? tid.slice(0, 8)}
                        </span>
                        <ValuePill tone={atCap ? "orange" : "neutral"}>{cnt} / 8</ValuePill>
                      </div>
                      <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-inset">
                        <div
                          className={`h-full rounded-full ${atCap ? "bg-orange" : "bg-accent"}`}
                          style={{ width: `${pct}%` }}
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            </details>
          )}
        </div>
      )}
    </div>
  );
}
