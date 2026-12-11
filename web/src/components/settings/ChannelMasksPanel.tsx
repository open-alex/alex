import { useCallback, useMemo, useState } from "react";
import { ArrowUpRight, Plus, RefreshCw, Save, Shield, Trash2, X } from "lucide-react";
import {
  api,
  type CapabilityProfileDTO,
  type ChannelInstanceDTO,
  type ChannelMaskDTO,
  type SpaceDTO,
} from "../../api/client";
import { resolveDefaultSpaceId } from "../../lib/spaces";
import { Button } from "../beautifui/Button";
import { ValuePill } from "../beautifui/ValuePill";

interface ChannelMasksPanelProps {
  spaces?: SpaceDTO[];
  defaultSpaceId?: string;
  masks: ChannelMaskDTO[];
  capabilities: CapabilityProfileDTO[];
  channels: ChannelInstanceDTO[];
  loading: boolean;
  onRefresh: () => Promise<void>;
  onChannelUpdated: (updated: ChannelInstanceDTO) => void;
  onOpenOwnerProfile?: () => void;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

interface ToolItem {
  id: string;
  name: string;
  risk: string;
  tone: "green" | "orange" | "red" | "accent" | "neutral";
  desc: string;
}

interface ToolGroup {
  title: string;
  desc: string;
  items: ToolItem[];
}

const TOOL_GROUPS: ToolGroup[] = [
  {
    title: "记忆与知识库",
    desc: "统一共享 Alex 的长期档案与空间知识（对外角色不再单独维护 MEMORY.md）",
    items: [
      { id: "alex_context_search", name: "检索历史与知识库", risk: "只读", tone: "green", desc: "按可见性边界检索过往对话、事项与 brain/ 知识。" },
      { id: "alex_brain_read", name: "读取知识库文档", risk: "只读", tone: "green", desc: "读取允许范围内的方案、ADR 与运行手册。" },
      { id: "alex_brain_write", name: "写入知识库文档", risk: "写入", tone: "orange", desc: "将结论写入空间 brain/ 并提交 Git。" },
      { id: "alex_context_pin", name: "钉选关键结论", risk: "写入", tone: "orange", desc: "把核心约束钉进事项 ContextPack。" },
      { id: "alex_context_pitfall", name: "记录踩坑教训", risk: "写入", tone: "orange", desc: "沉淀失败路径，避免后续步骤重复踩坑。" },
    ],
  },
  {
    title: "动态调度、编排与唤醒",
    desc: "按需查询在线能力池，并将跨节点或多阶段任务拆解为子事项 / Step DAG",
    items: [
      { id: "alex_list_capabilities", name: "查看能力画像与在线节点", risk: "只读", tone: "green", desc: "按需读取启用的 Harness+Model 能力画像、在线/冷却节点与空间默认节点。" },
      { id: "alex_list_nodes", name: "查看原始节点健康度", risk: "只读", tone: "green", desc: "查看各节点槽位、版本、标签与熔断冷却详情。" },
      { id: "alex_open_matter", name: "开启跟踪事项", risk: "编排", tone: "accent", desc: "派生独立子事项并单调继承当前边界限制（支持最多 3 层委托）。" },
      { id: "alex_plan_steps", name: "拆解多步异构 DAG", risk: "编排", tone: "accent", desc: "为不同步骤声明 capability_id / prefer_tags / preferred_node_id。" },
      { id: "alex_schedule_wakeup", name: "预约定时唤醒", risk: "定时", tone: "neutral", desc: "设置一次性延迟唤醒或 Cron 巡检。" },
      { id: "alex_list_timers", name: "查看定时任务", risk: "只读", tone: "green", desc: "列出活跃唤醒与巡检计划。" },
      { id: "alex_cancel_timer", name: "取消定时任务", risk: "定时", tone: "neutral", desc: "撤销不再需要的定时提醒。" },
    ],
  },
  {
    title: "交互交付",
    desc: "分段回复与可分享交付物",
    items: [
      { id: "alex_post_update", name: "分段发送自然消息", risk: "交互", tone: "accent", desc: "在当前会话即时发送一段独立进展或结论消息。" },
      { id: "alex_publish_html", name: "发布 HTML 页面", risk: "交付", tone: "accent", desc: "渲染不可变 HTML 页面到 /p/{id}。" },
    ],
  },
  {
    title: "空间拓扑与渠道自管理",
    desc: "在当前空间内查看或维护项目、目录与仓库及非敏感渠道路由",
    items: [
      { id: "alex_list_projects", name: "查看空间项目", risk: "只读", tone: "green", desc: "列出项目及关联仓库。" },
      { id: "alex_list_repositories", name: "查看目录与仓库", risk: "只读", tone: "green", desc: "列出空间池仓库、绑定路径与反查项目。" },
      { id: "alex_inspect_node_path", name: "探测节点路径", risk: "只读", tone: "green", desc: "探测指定节点绝对路径是否为 Git 仓库或目录。" },
      { id: "alex_probe_repo_remote", name: "宿主侧探测远端仓库", risk: "只读", tone: "green", desc: "在目标节点宿主侧（沙箱外）非交互探测 Git 远端可达性与默认分支，不暴露私钥。" },
      { id: "alex_list_channels", name: "查看渠道实例", risk: "只读", tone: "green", desc: "查看脱敏后的渠道绑定与状态（不返回密钥）。" },
      { id: "alex_create_project", name: "新建空间项目", risk: "写入", tone: "orange", desc: "新建项目并可关联已有仓库。" },
      { id: "alex_register_repository", name: "注册目录或仓库", risk: "写入", tone: "orange", desc: "登记本地目录或 Git 仓库并绑定主机。" },
      { id: "alex_link_project_repository", name: "关联仓库到项目", risk: "写入", tone: "orange", desc: "将空间仓库挂载到指定项目。" },
      { id: "alex_unlink_project_repository", name: "解除项目仓库关联", risk: "写入", tone: "orange", desc: "仅解绑引用，不删除宿主机文件。" },
      { id: "alex_verify_repo_binding", name: "校验仓库绑定", risk: "写入", tone: "neutral", desc: "重新探活节点上的目录或仓库状态。" },
      { id: "alex_update_channel_routing", name: "调整渠道路由", risk: "高危", tone: "red", desc: "仅私聊内切换 p2p_mode、重置绑定或启停实例（禁改密钥）。" },
    ],
  },
  {
    title: "Vault 密钥（敏感）",
    desc: "对外或群聊角色请保持关闭",
    items: [
      { id: "alex_secret_list", name: "查看密钥名列表", risk: "只读", tone: "neutral", desc: "仅返回 Vault 密钥名称，绝不返回明文。" },
      { id: "alex_secret_use", name: "申请注入密钥", risk: "高危", tone: "red", desc: "经审批后向目标 Node 一次性注入环境变量密钥。" },
    ],
  },
];

const VISIBILITY_META: Record<
  ChannelMaskDTO["visibility"],
  { label: string; tone: "green" | "accent" | "orange"; hint: string }
> = {
  private: { label: "private · 私有全量", tone: "accent", hint: "可访问个人 L0 档案与当前空间上下文，适合本人通道。" },
  space: { label: "space · 空间隔离", tone: "green", hint: "屏蔽私有事件，仅可见当前空间内资料，适合团队协作或答疑通道。" },
  external_safe: { label: "external_safe · 对外安全", tone: "orange", hint: "最高隔离，禁止读取 me/profile.md 与私有工具，适合外部访客或高风险群。" },
};

const DEFAULT_READONLY_TOOLS = [
  "alex_context_search",
  "alex_brain_read",
  "alex_list_capabilities",
  "alex_list_nodes",
  "alex_post_update",
];

function channelSpaceId(ch: ChannelInstanceDTO, fallbackSpace: string): string {
  const raw = ch.config?.default_space_id;
  if (typeof raw === "string" && raw.trim()) {
    return raw.trim();
  }
  return fallbackSpace;
}

export function ChannelMasksPanel({
  spaces = [],
  defaultSpaceId = "",
  masks,
  capabilities,
  channels,
  loading,
  onRefresh,
  onChannelUpdated,
  onOpenOwnerProfile,
  onNotify,
}: ChannelMasksPanelProps) {
  const fallbackSpace = defaultSpaceId || resolveDefaultSpaceId(spaces);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [editingId, setEditingId] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [description, setDescription] = useState("");
  const [visibility, setVisibility] = useState<ChannelMaskDTO["visibility"]>("private");
  const [readonlyDefault, setReadonlyDefault] = useState(false);
  const [passRulesToSteps, setPassRulesToSteps] = useState(true);
  const [enabled, setEnabled] = useState(true);
  const [defaultCapabilityId, setDefaultCapabilityId] = useState("");
  const [toolsRestricted, setToolsRestricted] = useState(false);
  const [allowedTools, setAllowedTools] = useState<string[]>([]);
  const [soulMarkdown, setSoulMarkdown] = useState("");
  const [agentsMarkdown, setAgentsMarkdown] = useState("");
  const [saving, setSaving] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [bindingBusyId, setBindingBusyId] = useState<string | null>(null);

  const channelsByRole = useMemo(() => {
    const map = new Map<string, ChannelInstanceDTO[]>();
    for (const ch of channels) {
      const key = ch.mask_id?.trim() || "";
      const list = map.get(key) ?? [];
      list.push(ch);
      map.set(key, list);
    }
    return map;
  }, [channels]);

  const openCreate = useCallback(() => {
    setCreating(true);
    setEditingId("");
    setDisplayName("");
    setDescription("");
    setVisibility("space");
    setReadonlyDefault(true);
    setPassRulesToSteps(true);
    setEnabled(true);
    setDefaultCapabilityId("");
    setToolsRestricted(true);
    setAllowedTools([...DEFAULT_READONLY_TOOLS]);
    setSoulMarkdown("");
    setAgentsMarkdown("");
    setDrawerOpen(true);
  }, []);

  const openEdit = useCallback((m: ChannelMaskDTO) => {
    setCreating(false);
    setEditingId(m.id);
    setDisplayName(m.display_name);
    setDescription(m.description ?? "");
    setVisibility(m.visibility);
    setReadonlyDefault(m.readonly_default);
    setPassRulesToSteps(m.pass_rules_to_steps);
    setEnabled(m.enabled);
    setDefaultCapabilityId(m.default_capability_id ?? "");
    setToolsRestricted(m.allowed_tools_restricted);
    setAllowedTools([...(m.allowed_tools ?? [])]);
    setSoulMarkdown(m.soul_markdown ?? "");
    setAgentsMarkdown(m.agents_markdown ?? "");
    setDrawerOpen(true);
  }, []);

  const toggleTool = (id: string) => {
    setAllowedTools((prev) =>
      prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id],
    );
  };

  const handleSave = async () => {
    if (saving) return;
    const cleanId = editingId.trim().toLowerCase();
    if (!cleanId || !displayName.trim()) {
      onNotify("error", "请填写角色 ID 与对外显示名");
      return;
    }
    if (creating && cleanId === "default") {
      onNotify("error", "default 为内置默认角色保留 ID，请使用其他标识");
      return;
    }
    setSaving(true);
    try {
      if (creating) {
        await api.createChannelMask({
          id: cleanId,
          display_name: displayName.trim(),
          description: description.trim() || undefined,
          visibility,
          readonly_default: readonlyDefault,
          allowed_tools_restricted: toolsRestricted,
          allowed_tools: toolsRestricted ? allowedTools : [],
          default_capability_id: defaultCapabilityId.trim() || undefined,
          pass_rules_to_steps: passRulesToSteps,
          enabled,
          soul_markdown: soulMarkdown,
          agents_markdown: agentsMarkdown,
        });
        onNotify("success", `已创建对外角色「${displayName.trim()}」`);
      } else {
        await api.updateChannelMask(cleanId, {
          display_name: displayName.trim(),
          description: description.trim(),
          visibility,
          readonly_default: readonlyDefault,
          allowed_tools_restricted: toolsRestricted,
          allowed_tools: toolsRestricted ? allowedTools : [],
          default_capability_id: defaultCapabilityId.trim(),
          pass_rules_to_steps: passRulesToSteps,
          enabled,
          soul_markdown: soulMarkdown,
          agents_markdown: agentsMarkdown,
        });
        onNotify("success", `已更新对外角色「${displayName.trim()}」（新回合自动生效且保持缓存前缀隔离）`);
      }
      await onRefresh();
      setDrawerOpen(false);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存对外角色失败");
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async () => {
    if (creating || !editingId || deleting) return;
    if (!window.confirm(`确认删除对外角色「${displayName || editingId}」？已绑定该角色的渠道将自动切回 default。`)) {
      return;
    }
    setDeleting(true);
    try {
      await api.deleteChannelMask(editingId);
      onNotify("success", `已删除对外角色 ${editingId}`);
      await onRefresh();
      setDrawerOpen(false);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "删除失败");
    } finally {
      setDeleting(false);
    }
  };

  const handleChannelSpaceBind = async (ch: ChannelInstanceDTO, nextSpaceId: string) => {
    if (bindingBusyId === ch.id) return;
    setBindingBusyId(ch.id);
    try {
      const nextCfg = { ...(ch.config ?? {}), default_space_id: nextSpaceId };
      const updated = await api.updateChannelInstance(ch.id, { config: nextCfg });
      onChannelUpdated(updated);
      const label = spaces.find((s) => s.id === nextSpaceId)?.name || nextSpaceId;
      onNotify("success", `已将「${ch.display_name}」归属空间切换为 ${label} (${nextSpaceId})`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "切换归属空间失败");
    } finally {
      setBindingBusyId(null);
    }
  };

  const handleChannelRoleBind = async (ch: ChannelInstanceDTO, nextRoleId: string) => {
    if (bindingBusyId === ch.id) return;
    setBindingBusyId(ch.id);
    try {
      const updated = await api.updateChannelInstance(ch.id, { mask_id: nextRoleId });
      onChannelUpdated(updated);
      const label = nextRoleId
        ? masks.find((m) => m.id === nextRoleId)?.display_name || nextRoleId
        : "default";
      onNotify("success", `已将「${ch.display_name}」对外角色切换为：${label}`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "切换对外角色失败");
    } finally {
      setBindingBusyId(null);
    }
  };

  const defaultBoundChannels = channelsByRole.get("") ?? [];

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 flex-1 space-y-1">
          <h2 className="text-[16px] font-semibold tracking-tight text-ink">对外角色</h2>
          <p className="text-[12.5px] leading-relaxed text-ink-3">
            仅定义该渠道对外的称呼、<code className="font-mono text-[11.5px]">agents.md</code> 渠道规则、<code className="font-mono text-[11.5px]">soul.md</code> 语气及硬权限边界，底层仍由统一的 <span className="font-medium text-ink">Alex</span> 执行与调度。角色全局可复用；空间归属在渠道侧先绑定，执行节点与模型由「能力画像与调度」决定。
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <Button variant="secondary" size="sm" onClick={() => void onRefresh()} disabled={loading}>
            <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
            刷新
          </Button>
          <Button variant="primary" size="sm" onClick={openCreate}>
            <Plus className="size-3.5" />
            新建角色
          </Button>
        </div>
      </div>

      {/* Prefix-Cache invariant strip */}
      <div className="flex flex-wrap items-center gap-2 rounded-card border border-line bg-inset/70 px-3.5 py-2.5 text-[11.5px] text-ink-2">
        <Shield className="size-3.5 shrink-0 text-accent" />
        <span className="font-medium text-ink">L0 缓存前缀顺序：</span>
        <span className="rounded bg-surface px-1.5 py-0.5 font-mono text-[11px] shadow-hairline">1. Alex Base</span>
        <span className="text-ink-3">→</span>
        <span className="rounded bg-surface px-1.5 py-0.5 font-mono text-[11px] shadow-hairline">2. 角色 agents.md</span>
        <span className="text-ink-3">→</span>
        <span className="rounded bg-surface px-1.5 py-0.5 font-mono text-[11px] shadow-hairline">3. 角色 soul.md（仅对话层）</span>
      </div>

      {/* Channel -> 1. Space -> 2. External Role binding table */}
      {channels.length > 0 && (
        <section className="space-y-2 rounded-card border border-line bg-surface p-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="text-[13px] font-semibold text-ink">渠道绑定（先归属空间，再选对外角色）</h3>
            <span className="text-[11px] text-ink-3">切换角色会自动隔离原生续跑会话，不中途串语气</span>
          </div>
          <div className="divide-y divide-line">
            {channels.map((ch) => {
              const curSpace = channelSpaceId(ch, fallbackSpace);
              const busy = bindingBusyId === ch.id;
              return (
                <div
                  key={ch.id}
                  className="flex flex-col gap-2.5 py-3 lg:flex-row lg:items-center lg:justify-between"
                >
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="truncate text-[13px] font-medium text-ink">{ch.display_name}</span>
                      <span className="font-mono text-[11px] text-ink-3">
                        {ch.plugin_id}:{ch.instance_key}
                      </span>
                    </div>
                  </div>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:w-[420px] lg:shrink-0">
                    <label className="flex flex-col gap-0.5 text-[10.5px] text-ink-3">
                      <span>1. 归属空间</span>
                      <select
                        aria-label={`为 ${ch.display_name} 选择归属空间`}
                        value={curSpace}
                        disabled={busy || spaces.length === 0}
                        onChange={(e) => void handleChannelSpaceBind(ch, e.target.value)}
                        className="ade-input text-[12px]"
                      >
                        {curSpace && !spaces.some((s) => s.id === curSpace) && (
                          <option value={curSpace}>{curSpace}</option>
                        )}
                        {spaces.map((sp) => (
                          <option key={sp.id} value={sp.id}>
                            {sp.name} ({sp.id})
                          </option>
                        ))}
                      </select>
                    </label>
                    <label className="flex flex-col gap-0.5 text-[10.5px] text-ink-3">
                      <span>2. 对外角色</span>
                      <select
                        aria-label={`为 ${ch.display_name} 选择对外角色`}
                        value={ch.mask_id ?? ""}
                        disabled={busy}
                        onChange={(e) => void handleChannelRoleBind(ch, e.target.value)}
                        className="ade-input text-[12px]"
                      >
                        <option value="">default</option>
                        {masks.map((m) => (
                          <option key={m.id} value={m.id}>
                            {m.display_name} ({m.id} · {m.visibility})
                          </option>
                        ))}
                      </select>
                    </label>
                  </div>
                </div>
              );
            })}
          </div>
        </section>
      )}

      {/* Role card grid (built-in default always first) */}
      <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
        <button
          type="button"
          onClick={() => onOpenOwnerProfile?.()}
          className="flex flex-col gap-2.5 rounded-card border border-line bg-surface p-4 text-left transition-colors hover:border-line-strong hover:bg-hover/40"
        >
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="truncate font-mono text-[14px] font-semibold text-ink">default</span>
                <ValuePill tone="neutral">内置默认</ValuePill>
              </div>
              <p className="mt-0.5 text-[12px] text-ink-3">
                直接使用 Alex 的 L0 档案与内置策略，不叠加额外渠道规则；运行态默认可写，空间知识库正常更新。
              </p>
            </div>
            {onOpenOwnerProfile && (
              <span className="inline-flex shrink-0 items-center gap-0.5 text-[11px] text-accent">
                编辑档案
                <ArrowUpRight className="size-3" />
              </span>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            <ValuePill tone="accent">private</ValuePill>
            <ValuePill tone="neutral">默认可写</ValuePill>
            <ValuePill tone="neutral">全量可见工具</ValuePill>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-2 text-[11px] text-ink-3">
            <span>
              {defaultBoundChannels.length > 0
                ? `已绑定：${defaultBoundChannels.map((b) => b.display_name).join("、")}`
                : "Web 主会话及未指定角色的渠道默认使用"}
            </span>
            <span>不可删除</span>
          </div>
        </button>

        {masks.map((m) => {
          const vis = VISIBILITY_META[m.visibility] ?? VISIBILITY_META.private;
          const bound = channelsByRole.get(m.id) ?? [];
          return (
            <button
              key={m.id}
              type="button"
              onClick={() => openEdit(m)}
              className="flex flex-col gap-2.5 rounded-card border border-line bg-surface p-4 text-left transition-colors hover:border-line-strong hover:bg-hover/40"
            >
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="truncate text-[14px] font-semibold text-ink">{m.display_name}</span>
                    <span className="font-mono text-[11px] text-ink-3">{m.id}</span>
                  </div>
                  {m.description && (
                    <p className="mt-0.5 line-clamp-2 text-[12px] text-ink-3">{m.description}</p>
                  )}
                </div>
                {!m.enabled && <ValuePill tone="neutral">已停用</ValuePill>}
              </div>

              <div className="flex flex-wrap items-center gap-1.5">
                <ValuePill tone={vis.tone}>{m.visibility}</ValuePill>
                <ValuePill tone={m.readonly_default ? "green" : "neutral"}>
                  {m.readonly_default ? "只读沙箱" : "默认可写"}
                </ValuePill>
                <ValuePill tone="neutral">
                  {m.allowed_tools_restricted ? `限 ${m.allowed_tools.length} 工具` : "全量可见工具"}
                </ValuePill>
                {m.default_capability_id && (
                  <ValuePill tone="accent">偏好: {m.default_capability_id}</ValuePill>
                )}
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line pt-2 text-[11px] text-ink-3">
                <span>
                  {bound.length > 0
                    ? `已绑定：${bound.map((b) => b.display_name).join("、")}`
                    : "未绑定渠道（全局可复用）"}
                </span>
                <span>{m.pass_rules_to_steps ? "子步共享 rules" : "子步仅 Base"}</span>
              </div>
            </button>
          );
        })}
      </div>

      {/* Slide-over modal editor */}
      {drawerOpen && (
        <div
          className="fixed inset-0 z-50 flex justify-end bg-black/45 backdrop-blur-[1px]"
          onClick={() => !saving && setDrawerOpen(false)}
        >
          <div
            className="flex h-full w-full max-w-2xl flex-col border-l border-line bg-surface shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-3 border-b border-line px-5 py-3.5">
              <div className="min-w-0">
                <h3 className="truncate text-[15px] font-semibold text-ink">
                  {creating ? "新建对外角色" : `编辑对外角色 · ${displayName || editingId}`}
                </h3>
                <p className="text-[11.5px] text-ink-3">
                  全局可复用，仅定义对外身份、渠道规则与硬安全边界；空间与执行节点均不在此绑定
                </p>
              </div>
              <button
                type="button"
                onClick={() => !saving && setDrawerOpen(false)}
                className="rounded-md p-1.5 text-ink-3 hover:bg-hover hover:text-ink"
                aria-label="关闭"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="min-h-0 flex-1 space-y-5 overflow-y-auto px-5 py-4">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>角色 ID（对应 brain/masks/&lt;id&gt;/）</span>
                  <input
                    type="text"
                    value={editingId}
                    disabled={!creating}
                    onChange={(e) => setEditingId(e.target.value)}
                    placeholder="如：oncall-duty（不可用 default）"
                    className="ade-input font-mono text-[12px]"
                  />
                </label>
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>对外显示名</span>
                  <input
                    type="text"
                    value={displayName}
                    onChange={(e) => setDisplayName(e.target.value)}
                    placeholder="如：Oncall 值班助手"
                    className="ade-input text-[12.5px]"
                  />
                </label>
              </div>

              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <span>用途说明</span>
                <input
                  type="text"
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                  placeholder="一句话说明该对外角色用于哪类渠道或群聊场景"
                  className="ade-input text-[12.5px]"
                />
              </label>

              {/* Hard boundaries */}
              <div className="space-y-3 rounded-card border border-line bg-page/60 p-3.5">
                <div className="text-[12px] font-semibold text-ink">硬安全边界（由 Hub 代码强制执行，子任务单调收敛）</div>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                    <span>可见性上限（Visibility）</span>
                    <select
                      value={visibility}
                      onChange={(e) => setVisibility(e.target.value as ChannelMaskDTO["visibility"])}
                      className="ade-input text-[12px]"
                    >
                      <option value="private">{VISIBILITY_META.private.label}</option>
                      <option value="space">{VISIBILITY_META.space.label}</option>
                      <option value="external_safe">{VISIBILITY_META.external_safe.label}</option>
                    </select>
                  </label>
                  <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                    <span>软偏好能力画像（可选）</span>
                    <select
                      value={defaultCapabilityId}
                      onChange={(e) => setDefaultCapabilityId(e.target.value)}
                      className="ade-input text-[12px]"
                    >
                      <option value="">自动使用默认能力画像</option>
                      {capabilities.map((cp) => (
                        <option key={cp.id} value={cp.id}>
                          {cp.name} ({cp.harness_instance_id})
                        </option>
                      ))}
                    </select>
                  </label>
                </div>
                <p className="text-[11px] text-ink-3">{VISIBILITY_META[visibility].hint}</p>

                <div className="flex flex-col gap-2 pt-1 text-[12px] text-ink-2">
                  <label className="inline-flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={readonlyDefault}
                      onChange={(e) => setReadonlyDefault(e.target.checked)}
                    />
                    <span>默认只读沙箱（readonly_default，子步骤不可提权为可写）</span>
                  </label>
                  <label className="inline-flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={passRulesToSteps}
                      onChange={(e) => setPassRulesToSteps(e.target.checked)}
                    />
                    <span>后台子 Step 共享 Block 2 渠道规则（保持与对话回合 L0 前缀字节一致）</span>
                  </label>
                  <label className="inline-flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={enabled}
                      onChange={(e) => setEnabled(e.target.checked)}
                    />
                    <span>启用该对外角色</span>
                  </label>
                </div>
              </div>

              {/* Block 2: agents.md */}
              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <div className="flex flex-wrap items-center justify-between gap-1">
                  <span className="font-medium text-ink">渠道行为规则（agents.md · Block 2）</span>
                  <span className="font-mono text-[10.5px] text-ink-3">独立于用户代码仓库 AGENTS.md</span>
                </div>
                <textarea
                  rows={5}
                  value={agentsMarkdown}
                  onChange={(e) => setAgentsMarkdown(e.target.value)}
                  placeholder="例如：群聊答疑先给结论与排查依据；涉及生产变更必须走审批门禁，禁止直接泄露内部路径。"
                  className="ade-input font-mono text-[12px] leading-relaxed"
                />
              </label>

              {/* Block 3: soul.md */}
              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <div className="flex flex-wrap items-center justify-between gap-1">
                  <span className="font-medium text-ink">对外人格与语气（soul.md · Block 3）</span>
                  <span className="font-mono text-[10.5px] text-ink-3">置于前缀末尾，后台子步不注入</span>
                </div>
                <textarea
                  rows={5}
                  value={soulMarkdown}
                  onChange={(e) => setSoulMarkdown(e.target.value)}
                  placeholder="例如：对外称呼、回复风格、简洁度约定。"
                  className="ade-input font-mono text-[12px] leading-relaxed"
                />
              </label>

              {/* Hard MCP tool allowlist */}
              <div className="space-y-3 rounded-card border border-line bg-page/60 p-3.5">
                <label className="flex items-center justify-between gap-2 text-[12px]">
                  <span className="font-semibold text-ink">限制可用 MCP 工具白名单</span>
                  <input
                    type="checkbox"
                    checked={toolsRestricted}
                    onChange={(e) => setToolsRestricted(e.target.checked)}
                  />
                </label>
                {!toolsRestricted ? (
                  <p className="text-[11.5px] text-ink-3">
                    未开启白名单限制时，按上方 Visibility 边界开放全部对应可见性的内置工具。
                  </p>
                ) : (
                  <div className="space-y-3">
                    {TOOL_GROUPS.map((grp) => (
                      <div key={grp.title} className="space-y-1.5">
                        <div className="text-[11.5px] font-medium text-ink">{grp.title}</div>
                        <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                          {grp.items.map((item) => {
                            const checked = allowedTools.includes(item.id);
                            return (
                              <label
                                key={item.id}
                                className={`flex cursor-pointer items-start gap-2 rounded-lg border px-2.5 py-2 text-[11.5px] transition-colors ${
                                  checked
                                    ? "border-accent/60 bg-accent-tint/30"
                                    : "border-line bg-surface hover:bg-hover/40"
                                }`}
                              >
                                <input
                                  type="checkbox"
                                  className="mt-0.5 shrink-0"
                                  checked={checked}
                                  onChange={() => toggleTool(item.id)}
                                />
                                <div className="min-w-0 flex-1">
                                  <div className="flex items-center justify-between gap-1">
                                    <span className="truncate font-medium text-ink">{item.name}</span>
                                    <ValuePill tone={item.tone}>{item.risk}</ValuePill>
                                  </div>
                                  <p className="mt-0.5 text-[10.5px] leading-snug text-ink-3">{item.desc}</p>
                                </div>
                              </label>
                            );
                          })}
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </div>

            <div className="flex items-center justify-between gap-2 border-t border-line px-5 py-3">
              <div>
                {!creating && (
                  <Button variant="ghost" size="sm" onClick={() => void handleDelete()} disabled={deleting || saving}>
                    <Trash2 className="size-3.5 text-red-500" />
                    删除
                  </Button>
                )}
              </div>
              <div className="flex items-center gap-2">
                <Button variant="secondary" size="sm" onClick={() => setDrawerOpen(false)} disabled={saving}>
                  取消
                </Button>
                <Button variant="primary" size="sm" onClick={() => void handleSave()} disabled={saving}>
                  <Save className="size-3.5" />
                  {saving ? "保存中…" : "保存角色"}
                </Button>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
