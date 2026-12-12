import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Play,
  Plus,
  RefreshCw,
  Save,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";
import {
  api,
  type CapabilityProfileDTO,
  type HarnessDescriptorDTO,
  type LocalModelStatsDTO,
  type ModelCatalogResponse,
  type ModelIntelDTO,
  type NodeDTO,
  type SimulateScheduleResponse,
  type SpaceDTO,
  type StarterCapabilityRecommendationDTO,
} from "../../api/client";
import { resolveDefaultSpaceId } from "../../lib/spaces";
import { Button } from "../beautifui/Button";
import { SelectPopover, type SelectOption } from "../beautifui/SelectPopover";
import { ToggleSwitch } from "../beautifui/ToggleSwitch";

interface CapabilitiesPanelProps {
  spaces?: SpaceDTO[];
  defaultSpaceId?: string;
  capabilities: CapabilityProfileDTO[];
  nodes: NodeDTO[];
  loading: boolean;
  onRefresh: () => Promise<void>;
  onSpaceUpdated?: (updated: SpaceDTO) => void;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

const CUSTOM_SENTINEL = "__custom__";

interface RoleDef {
  id: string;
  label: string;
  short: string;
  desc: string;
  tags: string[];
}

const ROLE_DEFS: RoleDef[] = [
  {
    id: "architect",
    label: "架构规划（SOTA）",
    short: "架构规划",
    desc: "顶级前沿模型：出全局架构规划、关键拍板与顶层拆解",
    tags: ["architect", "sota", "planning"],
  },
  {
    id: "coding",
    label: "日常编码与细化设计",
    short: "编码·细化",
    desc: "主力模型：按架构框架填充细节设计、主力开发与复杂排错",
    tags: ["coding", "design", "refactor", "debug"],
  },
  {
    id: "docs",
    label: "世界知识与文档",
    short: "知识·文档",
    desc: "资料调研、方案撰写、文档润色、多模态读图与日常问答",
    tags: ["docs", "general", "knowledge", "multimodal"],
  },
  {
    id: "review",
    label: "评审与验收",
    short: "评审·验收",
    desc: "独立 Code Review、边界测试补齐与命令行质量把关",
    tags: ["review", "testing", "verification", "cli"],
  },
  {
    id: "worker",
    label: "低成本实现 Worker",
    short: "低成本实现",
    desc: "按已定细化设计专注写代码、批量实现与后台代码画像（省主力额度）",
    tags: ["worker", "implement", "profiling", "fast"],
  },
];

const HARNESS_LABELS: Record<string, string> = {
  "claude-code": "Claude Code",
  codex: "Codex",
  agy: "Antigravity (AGY)",
  acp: "ACP",
  mock: "Mock",
};

function harnessLabel(id: string): string {
  return HARNESS_LABELS[id] || id;
}

function effortLabel(effort: string): string {
  switch (effort) {
    case "low":
      return "轻思考";
    case "medium":
      return "中思考";
    case "high":
      return "深思考";
    case "xhigh":
      return "极深思考";
    case "max":
      return "极限思考";
    default:
      return "";
  }
}

function formatContextLimit(limit?: number): string {
  if (!limit || limit <= 0) return "";
  if (limit >= 1_000_000) return `${Math.round(limit / 100_000) / 10}M`;
  if (limit >= 1_000) return `${Math.round(limit / 1_000)}K`;
  return String(limit);
}

function formatPricePerM(input?: number, output?: number): string {
  if (!input && !output) return "";
  const fmt = (n: number) => (n >= 10 ? n.toFixed(0) : n >= 1 ? n.toFixed(1) : n.toFixed(2));
  return `$${fmt(input ?? 0)}/$${fmt(output ?? 0)}`;
}

function formatLocalStatLine(stat?: LocalModelStatsDTO): string {
  if (!stat || stat.runs_30d <= 0) return "";
  const pct = Math.round(stat.success_rate * 100);
  const dur = stat.avg_duration_sec > 0 ? ` · 均耗时 ${Math.round(stat.avg_duration_sec)}s` : "";
  return `本机近 30 天 ${stat.runs_30d} 次${dur} · 成功率 ${pct}%`;
}

function inferRolesFromTags(tags: string[]): string[] {
  const lower = new Set(tags.map((t) => t.toLowerCase()));
  const matched: string[] = [];
  for (const role of ROLE_DEFS) {
    if (role.tags.some((t) => lower.has(t))) {
      matched.push(role.id);
    }
  }
  return matched.length > 0 ? matched : ["docs"];
}

function tagsFromRoles(roles: string[], extraTags: string[] = []): string[] {
  const out: string[] = [];
  const seen = new Set<string>();
  const add = (t: string) => {
    const clean = t.trim().toLowerCase();
    if (!clean || seen.has(clean)) return;
    seen.add(clean);
    out.push(clean);
  };
  for (const rid of roles) {
    const def = ROLE_DEFS.find((r) => r.id === rid);
    if (def) {
      for (const t of def.tags) add(t);
    }
  }
  for (const t of extraTags) add(t);
  return out;
}

function generateSlug(name: string, harness: string, nodeId: string): string {
  const raw = `${nodeId || "pool"}-${harness}-${name}`
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 44);
  if (raw && /^[a-z0-9]/.test(raw)) {
    return `${raw}-${Date.now().toString(36).slice(-4)}`;
  }
  return `rule-${Date.now().toString(36)}`;
}

interface NodeCheckResult {
  node: NodeDTO;
  ok: boolean;
  tone: "ok" | "warn" | "off" | "bad";
  reason: string;
}

/** Mirrors backend fail-closed ScheduleJoint compatibility check for a rule against one Node. */
function checkNodeSupport(
  node: NodeDTO,
  nodeScopeId: string,
  harnessId: string,
  model: string,
): NodeCheckResult {
  const pinned = nodeScopeId.trim();
  const cleanHarness = harnessId.trim();
  const cleanModel = model.trim();
  if (pinned && node.id !== pinned) {
    return { node, ok: false, tone: "off", reason: "非指定机器" };
  }
  if (!cleanHarness) {
    return { node, ok: false, tone: "bad", reason: "未选工具" };
  }
  const descs = node.harness_descriptors ?? [];
  const desc = descs.find((d) => d.id === cleanHarness);
  const instances = node.harness_instances ?? [];
  const hasHarness =
    desc !== undefined ||
    instances.includes(cleanHarness) ||
    (instances.length === 0 && descs.length === 0);
  if (!hasHarness) {
    return { node, ok: false, tone: "bad", reason: `未安装 ${harnessLabel(cleanHarness)}` };
  }
  if (cleanModel) {
    const models = desc?.available_models ?? [];
    if (models.length === 0) {
      return { node, ok: false, tone: "warn", reason: "未探测到模型列表" };
    }
    if (!models.includes(cleanModel)) {
      return { node, ok: false, tone: "bad", reason: `该机器不含 ${cleanModel}` };
    }
  }
  if (node.state !== "online") {
    return { node, ok: false, tone: "off", reason: "机器离线" };
  }
  const hh = (node.harness_health ?? []).find((h) => h.harness_instance_id === cleanHarness);
  if (hh && (hh.state === "rate_limited" || hh.state === "quota_exhausted")) {
    return {
      node,
      ok: false,
      tone: "warn",
      reason: hh.state === "quota_exhausted" ? "额度冷却中" : "限流冷却中",
    };
  }
  return { node, ok: true, tone: "ok", reason: "就绪" };
}

function getNodeDescriptor(node: NodeDTO, harnessId: string): HarnessDescriptorDTO | undefined {
  return (node.harness_descriptors ?? []).find((d) => d.id === harnessId);
}

function lookupCatalogIntel(
  catalog: ModelCatalogResponse | null,
  model: string,
): ModelIntelDTO | null {
  const clean = model.trim();
  if (!clean || !catalog?.models) return null;
  if (catalog.models[clean]) return catalog.models[clean];
  const base = clean.replace(/-(low|medium|high|xhigh|max)$/i, "");
  if (catalog.models[base]) return catalog.models[base];
  return null;
}

export function CapabilitiesPanel({
  spaces = [],
  defaultSpaceId = "",
  capabilities,
  nodes,
  loading,
  onRefresh,
  onSpaceUpdated,
  onNotify,
}: CapabilitiesPanelProps) {
  const initialSpaceId = defaultSpaceId || resolveDefaultSpaceId(spaces);
  const [selectedSpaceId, setSelectedSpaceId] = useState(initialSpaceId);
  const activeSpace = useMemo(
    () => spaces.find((s) => s.id === (selectedSpaceId || initialSpaceId)) ?? spaces[0] ?? null,
    [spaces, selectedSpaceId, initialSpaceId],
  );
  const [savingDefaultNode, setSavingDefaultNode] = useState(false);

  // Page view & machine strip state
  const [viewMode, setViewMode] = useState<"role" | "machine">("role");
  const [machinesExpanded, setMachinesExpanded] = useState(false);
  const [catalog, setCatalog] = useState<ModelCatalogResponse | null>(null);
  const [refreshingAll, setRefreshingAll] = useState(false);

  // 3-step modal state
  const [modalOpen, setModalOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [capId, setCapId] = useState("");
  const [name, setName] = useState("");
  const [scopeMode, setScopeMode] = useState<"pinned" | "portable">("pinned");
  const [nodeId, setNodeId] = useState("");
  const [harnessId, setHarnessId] = useState("claude-code");
  const [model, setModel] = useState("");
  const [customModelMode, setCustomModelMode] = useState(false);
  const [effort, setEffort] = useState("");
  const [selectedRoles, setSelectedRoles] = useState<string[]>(["coding"]);
  const [extraTags, setExtraTags] = useState<string[]>([]);
  const [whenToUse, setWhenToUse] = useState("");
  const [fallbacks, setFallbacks] = useState<string[]>([]);
  const [costTier, setCostTier] = useState("medium");
  const [speedTier, setSpeedTier] = useState("medium");
  const [supportsVision, setSupportsVision] = useState(false);
  const [priority, setPriority] = useState("100");
  const [isDefault, setIsDefault] = useState(false);
  const [enabled, setEnabled] = useState(true);
  const [autoFillToast, setAutoFillToast] = useState("");
  const [saving, setSaving] = useState(false);
  const [deleting, setDeleting] = useState(false);

  // 1-click starter recommendations modal
  const [starterOpen, setStarterOpen] = useState(false);
  const [starterLoading, setStarterLoading] = useState(false);
  const [starterRecs, setStarterRecs] = useState<StarterCapabilityRecommendationDTO[]>([]);
  const [starterPicked, setStarterPicked] = useState<Set<string>>(new Set());
  const [starterApplying, setStarterApplying] = useState(false);

  // Collapsible dry-run simulator
  const [simOpen, setSimOpen] = useState(false);
  const [simPrompt, setSimPrompt] = useState("");
  const [simRole, setSimRole] = useState("coding");
  const [simPreferredNode, setSimPreferredNode] = useState("");
  const [simVision, setSimVision] = useState(false);
  const [simRunning, setSimRunning] = useState(false);
  const [simResult, setSimResult] = useState<SimulateScheduleResponse | null>(null);

  const loadCatalog = useCallback(async (force = false) => {
    try {
      const snap = await api.getModelCatalog({ refresh: force });
      setCatalog(snap);
    } catch {
      // Graceful offline fallback: UI works seamlessly without external catalog.
    }
  }, []);

  useEffect(() => {
    void loadCatalog(false);
  }, [loadCatalog]);

  const sortedNodes = useMemo(
    () =>
      [...nodes].sort((a, b) => {
        const ao = a.state === "online" ? 0 : 1;
        const bo = b.state === "online" ? 0 : 1;
        if (ao !== bo) return ao - bo;
        return a.id.localeCompare(b.id);
      }),
    [nodes],
  );

  const nodeNameMap = useMemo(() => {
    const m = new Map<string, string>();
    for (const n of nodes) m.set(n.id, n.name?.trim() || n.id);
    return m;
  }, [nodes]);

  const capNameMap = useMemo(() => {
    const m = new Map<string, string>();
    for (const c of capabilities) m.set(c.id, c.name || c.id);
    return m;
  }, [capabilities]);

  const onlineNodes = useMemo(
    () => sortedNodes.filter((n) => n.state === "online"),
    [sortedNodes],
  );

  const degradedClaudeOrCodex = useMemo(() => {
    let count = 0;
    for (const n of onlineNodes) {
      for (const d of n.harness_descriptors ?? []) {
        if (d.kind !== "mock" && d.models_probed === false && (d.available_models?.length ?? 0) === 0) {
          count++;
        }
      }
    }
    return count;
  }, [onlineNodes]);

  // Scoped nodes inside the 3-step modal
  const modalScopedNodes = useMemo(() => {
    if (scopeMode === "pinned") {
      const found = sortedNodes.find((n) => n.id === nodeId) ?? sortedNodes[0];
      return found ? [found] : [];
    }
    return sortedNodes;
  }, [scopeMode, nodeId, sortedNodes]);

  // Harnesses strictly installed on modalScopedNodes
  const modalHarnesses = useMemo(() => {
    const map = new Map<
      string,
      {
        id: string;
        onlineCount: number;
        totalCount: number;
        sampleDesc?: HarnessDescriptorDTO;
        healthWarn?: string;
      }
    >();
    for (const n of modalScopedNodes) {
      const descs = n.harness_descriptors ?? [];
      const ids =
        descs.length > 0
          ? descs.map((d) => d.id)
          : (n.harness_instances ?? []);
      for (const hid of ids) {
        if (hid === "mock") continue;
        const cur = map.get(hid) ?? {
          id: hid,
          onlineCount: 0,
          totalCount: 0,
          sampleDesc: descs.find((d) => d.id === hid),
        };
        cur.totalCount += 1;
        if (n.state === "online") cur.onlineCount += 1;
        if (!cur.sampleDesc) cur.sampleDesc = descs.find((d) => d.id === hid);
        const hh = (n.harness_health ?? []).find((h) => h.harness_instance_id === hid);
        if (hh && (hh.state === "rate_limited" || hh.state === "quota_exhausted")) {
          cur.healthWarn = hh.state === "quota_exhausted" ? "额度冷却中" : "限流中";
        }
        map.set(hid, cur);
      }
    }
    return Array.from(map.values()).sort((a, b) => a.id.localeCompare(b.id));
  }, [modalScopedNodes]);

  // Real probed models strictly for modalScopedNodes x harnessId
  const modalModelInventory = useMemo(() => {
    const byModel = new Map<string, NodeDTO[]>();
    let defaultModel = "";
    const sources = new Set<string>();
    const effortsSet = new Set<string>();
    let anyProbed = false;

    for (const n of modalScopedNodes) {
      const desc = getNodeDescriptor(n, harnessId);
      if (!desc) continue;
      if (desc.default_model && !defaultModel) defaultModel = desc.default_model;
      if (desc.probe_source) sources.add(desc.probe_source);
      for (const ef of desc.supported_efforts ?? []) {
        if (ef) effortsSet.add(ef);
      }
      const models = desc.available_models ?? [];
      if (models.length > 0) {
        anyProbed = true;
        for (const m of models) {
          const clean = m.trim();
          if (!clean) continue;
          const list = byModel.get(clean) ?? [];
          if (!list.some((x) => x.id === n.id)) list.push(n);
          byModel.set(clean, list);
        }
      }
    }

    return {
      byModel,
      defaultModel,
      sources: Array.from(sources),
      efforts: Array.from(effortsSet),
      anyProbed,
    };
  }, [modalScopedNodes, harnessId]);

  const effectiveModalModel = useMemo(
    () => model.trim() || (scopeMode === "pinned" ? modalModelInventory.defaultModel : ""),
    [model, scopeMode, modalModelInventory.defaultModel],
  );

  const modalIntel = useMemo(
    () => lookupCatalogIntel(catalog, effectiveModalModel),
    [catalog, effectiveModalModel],
  );

  const modalLocalStat = useMemo(() => {
    if (!catalog?.local_stats || !effectiveModalModel) return undefined;
    if (scopeMode === "pinned" && nodeId) {
      return catalog.local_stats[`${nodeId}|${harnessId}|${effectiveModalModel}`];
    }
    for (const n of modalScopedNodes) {
      const hit = catalog.local_stats[`${n.id}|${harnessId}|${effectiveModalModel}`];
      if (hit) return hit;
    }
    return undefined;
  }, [catalog, effectiveModalModel, scopeMode, nodeId, harnessId, modalScopedNodes]);

  const modalChecks = useMemo(() => {
    const scoped = scopeMode === "pinned" ? modalScopedNodes : sortedNodes;
    return scoped.map((n) =>
      checkNodeSupport(n, scopeMode === "pinned" ? nodeId : "", harnessId, model),
    );
  }, [scopeMode, modalScopedNodes, sortedNodes, nodeId, harnessId, model]);

  const modalEligibleCount = useMemo(
    () => modalChecks.filter((c) => c.ok).length,
    [modalChecks],
  );

  // Handlers
  const handleRefreshAll = async () => {
    setRefreshingAll(true);
    try {
      await Promise.all([onRefresh(), loadCatalog(true)]);
      onNotify("info", "已刷新节点实测状态与模型目录");
    } finally {
      setRefreshingAll(false);
    }
  };

  const openCreate = useCallback(
    (preselectNodeId?: string) => {
      const initialNode =
        preselectNodeId ||
        onlineNodes[0]?.id ||
        sortedNodes[0]?.id ||
        "";
      const nodeObj = sortedNodes.find((n) => n.id === initialNode);
      const firstHarness =
        (nodeObj?.harness_descriptors ?? []).find((d) => d.id !== "mock")?.id ||
        (nodeObj?.harness_instances ?? []).find((id) => id !== "mock") ||
        "claude-code";
      setCreating(true);
      setCapId("");
      setName("");
      setScopeMode(initialNode ? "pinned" : "portable");
      setNodeId(initialNode);
      setHarnessId(firstHarness);
      setModel("");
      setCustomModelMode(false);
      setEffort("");
      setSelectedRoles(["coding"]);
      setExtraTags([]);
      setWhenToUse("");
      setFallbacks([]);
      setCostTier("medium");
      setSpeedTier("medium");
      setSupportsVision(false);
      setPriority("100");
      setIsDefault(false);
      setEnabled(true);
      setAutoFillToast("");
      setModalOpen(true);
    },
    [onlineNodes, sortedNodes],
  );

  const openEdit = useCallback(
    (cap: CapabilityProfileDTO) => {
      const pinnedId = (cap.node_id || "").trim();
      const roles = inferRolesFromTags(cap.tags ?? []);
      const roleTagSet = new Set(tagsFromRoles(roles));
      const extras = (cap.tags ?? []).filter((t) => !roleTagSet.has(t.toLowerCase()));
      setCreating(false);
      setCapId(cap.id);
      setName(cap.name);
      setScopeMode(pinnedId ? "pinned" : "portable");
      setNodeId(pinnedId || onlineNodes[0]?.id || sortedNodes[0]?.id || "");
      setHarnessId(cap.harness_instance_id);
      setModel(cap.model || "");
      setCustomModelMode(false);
      setEffort(cap.reasoning_effort || "");
      setSelectedRoles(roles);
      setExtraTags(extras);
      setWhenToUse(cap.when_to_use || "");
      setFallbacks(cap.fallback_ids ?? []);
      setCostTier(cap.cost_tier || "medium");
      setSpeedTier(cap.speed_tier || "medium");
      setSupportsVision(cap.supports_vision);
      setPriority(String(cap.priority || 100));
      setIsDefault(cap.is_default);
      setEnabled(cap.enabled);
      setAutoFillToast("");
      setModalOpen(true);
    },
    [onlineNodes, sortedNodes],
  );

  const handleAutoFillRecommendation = async () => {
    const targetModel = effectiveModalModel;
    if (!targetModel) {
      onNotify("info", "请先选择一个具体模型，再使用自动推荐");
      return;
    }
    let intel = modalIntel;
    if (!intel) {
      try {
        const snap = await api.getModelCatalog({ model: targetModel });
        setCatalog((prev) => ({
          ...(prev ?? snap),
          ...snap,
          models: { ...(prev?.models ?? {}), ...snap.models },
          local_stats: { ...(prev?.local_stats ?? {}), ...snap.local_stats },
        }));
        intel = lookupCatalogIntel(snap, targetModel);
      } catch {
        // ignore
      }
    }
    if (!intel) {
      onNotify("info", "未获取到该模型的目录信息，请手动填写适用场景");
      return;
    }
    const roles =
      intel.recommended_roles && intel.recommended_roles.length > 0
        ? intel.recommended_roles.filter((r) => ROLE_DEFS.some((d) => d.id === r))
        : ["docs"];
    setSelectedRoles(roles.length > 0 ? roles : ["docs"]);
    setCostTier(intel.recommended_cost_tier || "medium");
    setSpeedTier(intel.recommended_speed_tier || "medium");
    setSupportsVision(Boolean(intel.supports_vision));
    if (intel.recommended_effort) setEffort(intel.recommended_effort);
    setWhenToUse(intel.recommended_when_to_use || intel.description || "");
    if (!name.trim()) {
      const roleShort = ROLE_DEFS.find((r) => r.id === (roles[0] || "general"))?.short || "执行";
      const shortModel = targetModel.includes("/")
        ? targetModel.slice(targetModel.lastIndexOf("/") + 1)
        : targetModel;
      const prefix =
        scopeMode === "pinned" && nodeId ? `${nodeNameMap.get(nodeId) || nodeId} ` : "";
      setName(`${prefix}${roleShort} · ${shortModel}`);
    }
    setAutoFillToast(
      intel.found_in_catalog ? "已按 models.dev 规格自动填充" : "未收录于公开目录，已按本地特征给出保守建议",
    );
  };

  const handleSave = async () => {
    const cleanHarness = harnessId.trim();
    if (!cleanHarness) {
      onNotify("error", "请选择命令行工具");
      return;
    }
    const cleanName = name.trim() || `${harnessLabel(cleanHarness)} 规则`;
    const resolvedNodeId = scopeMode === "pinned" ? nodeId.trim() : "";
    const cleanId = creating
      ? capId.trim().toLowerCase() || generateSlug(cleanName, cleanHarness, resolvedNodeId)
      : capId.trim();
    const tags = tagsFromRoles(selectedRoles, extraTags);
    const parsedPriority = Number.parseInt(priority, 10) || 100;

    setSaving(true);
    try {
      if (creating) {
        await api.createCapability({
          id: cleanId,
          name: cleanName,
          node_id: resolvedNodeId || undefined,
          harness_instance_id: cleanHarness,
          model: model.trim() || undefined,
          reasoning_effort: effort.trim() || undefined,
          tags,
          when_to_use: whenToUse.trim(),
          cost_tier: costTier,
          speed_tier: speedTier,
          supports_vision: supportsVision,
          fallback_ids: fallbacks,
          priority: parsedPriority,
          is_default: isDefault,
          enabled,
        });
        onNotify("success", `已保存规则「${cleanName}」`);
      } else {
        await api.updateCapability(cleanId, {
          name: cleanName,
          node_id: resolvedNodeId,
          harness_instance_id: cleanHarness,
          model: model.trim(),
          reasoning_effort: effort.trim(),
          tags,
          when_to_use: whenToUse.trim(),
          cost_tier: costTier,
          speed_tier: speedTier,
          supports_vision: supportsVision,
          fallback_ids: fallbacks,
          priority: parsedPriority,
          is_default: isDefault,
          enabled,
        });
        onNotify("success", `已更新规则「${cleanName}」`);
      }
      setModalOpen(false);
      await onRefresh();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存派工规则失败");
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async () => {
    if (creating || !capId) return;
    setDeleting(true);
    try {
      await api.deleteCapability(capId);
      setModalOpen(false);
      await onRefresh();
      onNotify("info", `已删除规则「${name || capId}」`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "删除规则失败");
    } finally {
      setDeleting(false);
    }
  };

  // 1-click starter recommendations
  const handleOpenStarter = async () => {
    setStarterOpen(true);
    setStarterLoading(true);
    try {
      const list = await api.listCapabilityRecommendations();
      setStarterRecs(list);
      setStarterPicked(new Set(list.map((r) => r.id)));
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "生成推荐分工失败");
      setStarterOpen(false);
    } finally {
      setStarterLoading(false);
    }
  };

  const handleApplyStarter = async () => {
    const chosen = starterRecs.filter((r) => starterPicked.has(r.id));
    if (chosen.length === 0) return;
    setStarterApplying(true);
    try {
      const existingIds = new Set(capabilities.map((c) => c.id));
      for (const rec of chosen) {
        if (existingIds.has(rec.id)) {
          await api.updateCapability(rec.id, {
            name: rec.name,
            node_id: rec.node_id ?? "",
            harness_instance_id: rec.harness_instance_id,
            model: rec.model ?? "",
            reasoning_effort: rec.reasoning_effort ?? "",
            tags: rec.tags,
            when_to_use: rec.when_to_use,
            cost_tier: rec.cost_tier,
            speed_tier: rec.speed_tier,
            supports_vision: rec.supports_vision,
            fallback_ids: rec.fallback_ids,
            priority: rec.priority,
            is_default: rec.is_default,
            enabled: true,
          });
        } else {
          await api.createCapability({
            id: rec.id,
            name: rec.name,
            node_id: rec.node_id || undefined,
            harness_instance_id: rec.harness_instance_id,
            model: rec.model || undefined,
            reasoning_effort: rec.reasoning_effort || undefined,
            tags: rec.tags,
            when_to_use: rec.when_to_use,
            cost_tier: rec.cost_tier,
            speed_tier: rec.speed_tier,
            supports_vision: rec.supports_vision,
            fallback_ids: rec.fallback_ids,
            priority: rec.priority,
            is_default: rec.is_default,
            enabled: true,
          });
        }
      }
      setStarterOpen(false);
      await onRefresh();
      onNotify("success", `已导入 ${chosen.length} 条推荐派工规则`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "应用推荐分工失败");
    } finally {
      setStarterApplying(false);
    }
  };

  const handleUpdateDefaultNode = async (nextNodeId: string) => {
    if (!activeSpace) return;
    setSavingDefaultNode(true);
    try {
      const updated = await api.updateSpace(activeSpace.id, { default_node_id: nextNodeId });
      onSpaceUpdated?.(updated);
      onNotify(
        "success",
        nextNodeId
          ? `已设置优先机器：${nodeNameMap.get(nextNodeId) || nextNodeId}`
          : "已改为自动综合评分选择机器",
      );
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "更新默认机器失败");
    } finally {
      setSavingDefaultNode(false);
    }
  };

  const handleRunSimulate = async () => {
    setSimRunning(true);
    try {
      const roleDef = ROLE_DEFS.find((r) => r.id === simRole);
      const res = await api.simulateSchedule({
        space_id: activeSpace?.id || undefined,
        prompt: simPrompt.trim() || undefined,
        prefer_tags: roleDef ? roleDef.tags.slice(0, 2) : undefined,
        preferred_node_id: simPreferredNode || undefined,
        needs_vision: simVision,
      });
      setSimResult(res);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "派工测试失败");
    } finally {
      setSimRunning(false);
    }
  };

  // Custom SelectPopover option builders
  const machineOptions = useMemo<SelectOption[]>(
    () =>
      sortedNodes.map((n) => {
        const harnesses = (n.harness_descriptors ?? [])
          .filter((d) => d.id !== "mock")
          .map((d) => harnessLabel(d.id));
        return {
          value: n.id,
          dot: n.state === "online" ? "ok" : "off",
          label: n.name?.trim() || n.id,
          subtitle:
            harnesses.length > 0
              ? `${n.state === "online" ? "在线" : "离线"} · 已装 ${harnesses.join("、")}`
              : n.state === "online"
                ? "在线"
                : "离线",
        };
      }),
    [sortedNodes],
  );

  const harnessOptions = useMemo<SelectOption[]>(
    () =>
      modalHarnesses.map((entry) => ({
        value: entry.id,
        dot: entry.healthWarn ? "warn" : entry.onlineCount > 0 ? "ok" : "off",
        label: harnessLabel(entry.id),
        right: entry.healthWarn ? (
          <span className="rounded-full bg-orange-tint px-2 py-0.5 text-[10.5px] font-medium text-orange">
            {entry.healthWarn}
          </span>
        ) : scopeMode === "portable" ? (
          <span className="rounded-full bg-inset px-2 py-0.5 font-mono text-[10.5px] text-ink-3">
            {entry.onlineCount}/{entry.totalCount} 在线
          </span>
        ) : undefined,
        subtitle:
          scopeMode === "pinned"
            ? entry.sampleDesc?.default_model
              ? `默认 ${entry.sampleDesc.default_model}${entry.sampleDesc.probe_source ? ` · ${entry.sampleDesc.probe_source}` : ""}`
              : entry.sampleDesc?.probe_source || "已安装"
            : `在 ${entry.onlineCount} 台在线机器上可用`,
      })),
    [modalHarnesses, scopeMode],
  );

  const modelOptions = useMemo<SelectOption[]>(() => {
    const def = modalModelInventory.defaultModel;
    const opts: SelectOption[] = [
      {
        value: "",
        label:
          scopeMode === "pinned" && def ? `跟随机器默认（${def}）` : "跟随机器默认",
        subtitle: def ? `当前机器默认运行 ${def}` : "交由目标机器上的工具自行决定",
      },
    ];
    for (const [m, nlist] of modalModelInventory.byModel.entries()) {
      const intel = lookupCatalogIntel(catalog, m);
      const stat =
        scopeMode === "pinned" && nodeId
          ? catalog?.local_stats?.[`${nodeId}|${harnessId}|${m}`]
          : nlist
              .map((n) => catalog?.local_stats?.[`${n.id}|${harnessId}|${m}`])
              .find(Boolean);
      const ctxBadge = formatContextLimit(intel?.context_limit);
      const onlineMatches = nlist.filter((n) => n.state === "online").length;
      const subParts = [
        intel?.found_in_catalog ? intel.description || intel.recommended_when_to_use : "节点自有/内部模型",
        formatLocalStatLine(stat),
        scopeMode === "portable" ? `支持机器：${nlist.map((n) => n.name || n.id).join("、")}` : "",
      ].filter(Boolean);

      opts.push({
        value: m,
        mono: true,
        label: m,
        keywords: `${intel?.display_name ?? ""} ${(intel?.recommended_tags ?? []).join(" ")}`,
        right: (
          <span className="flex items-center gap-1">
            {ctxBadge && (
              <span className="rounded-full bg-inset px-1.5 py-0.5 font-mono text-[10px] text-ink-2">
                {ctxBadge}
              </span>
            )}
            {intel?.supports_vision && (
              <span className="rounded-full bg-green-tint px-1.5 py-0.5 text-[10px] font-medium text-green">
                读图
              </span>
            )}
            {scopeMode === "portable" && (
              <span className="rounded-full bg-accent-tint px-1.5 py-0.5 font-mono text-[10px] text-accent">
                {onlineMatches} 台在线
              </span>
            )}
          </span>
        ),
        subtitle: subParts.join(" · "),
      });
    }
    opts.push({
      value: CUSTOM_SENTINEL,
      label: "手动填写其他模型名…",
      subtitle: "用于节点未自动列出的自定义网关模型",
    });
    return opts;
  }, [modalModelInventory, scopeMode, catalog, nodeId, harnessId]);

  const fallbackOptions = useMemo<SelectOption[]>(
    () =>
      capabilities
        .filter((c) => c.id !== capId && !fallbacks.includes(c.id))
        .map((c) => ({
          value: c.id,
          label: c.name || c.id,
          subtitle: `${
            c.node_id ? `仅 ${nodeNameMap.get(c.node_id) || c.node_id}` : "任意支持该模型的机器"
          } · ${harnessLabel(c.harness_instance_id)} · ${c.model || "跟随默认"}`,
        })),
    [capabilities, capId, fallbacks, nodeNameMap],
  );

  const defaultNodeOptions = useMemo<SelectOption[]>(
    () => [
      { value: "", label: "自动综合评分（不偏向单机）", subtitle: "按仓库绑定、负载与规则优先级决定" },
      ...sortedNodes.map((n) => ({
        value: n.id,
        dot: (n.state === "online" ? "ok" : "off") as "ok" | "off",
        label: n.name?.trim() || n.id,
        triggerLabel: `${n.name?.trim() || n.id} (${n.state === "online" ? "在线" : "离线"})`,
      })),
    ],
    [sortedNodes],
  );

  const renderRuleCard = (cap: CapabilityProfileDTO) => {
    const pinnedNodeId = (cap.node_id || "").trim();
    const scopedNodes = pinnedNodeId
      ? sortedNodes.filter((n) => n.id === pinnedNodeId)
      : sortedNodes;
    const checks = scopedNodes.map((n) =>
      checkNodeSupport(n, pinnedNodeId, cap.harness_instance_id, cap.model || ""),
    );
    const okCount = checks.filter((c) => c.ok).length;
    const warnCount = checks.filter((c) => c.tone === "warn").length;
    const pinnedLabel = pinnedNodeId ? nodeNameMap.get(pinnedNodeId) || pinnedNodeId : "";

    let statusBadge = (
      <span className="shrink-0 rounded-full bg-green-tint px-2 py-0.5 text-[11px] font-medium text-green">
        就绪
      </span>
    );
    if (!cap.enabled) {
      statusBadge = (
        <span className="shrink-0 rounded-full bg-inset px-2 py-0.5 text-[11px] text-ink-3">
          已停用
        </span>
      );
    } else if (okCount === 0) {
      statusBadge = (
        <span className="shrink-0 rounded-full bg-red-tint px-2 py-0.5 text-[11px] font-medium text-red">
          {(cap.fallback_ids?.length ?? 0) > 0 ? "暂不可用 · 自动接替" : "暂不可用"}
        </span>
      );
    } else if (cap.is_default) {
      statusBadge = (
        <span className="shrink-0 rounded-full bg-accent-tint px-2 py-0.5 text-[11px] font-medium text-accent">
          默认
        </span>
      );
    } else if (warnCount > 0) {
      statusBadge = (
        <span className="shrink-0 rounded-full bg-orange-tint px-2 py-0.5 text-[11px] font-medium text-orange">
          部分机器受限
        </span>
      );
    }

    const efLabel = effortLabel(cap.reasoning_effort || "");
    const fbNames = (cap.fallback_ids ?? []).map((fid) => capNameMap.get(fid) || fid);

    return (
      <button
        key={cap.id}
        type="button"
        onClick={() => openEdit(cap)}
        className={`flex w-full flex-col gap-2.5 rounded-[12px] border border-line bg-surface p-4 text-left shadow-hairline transition-colors hover:border-line-strong hover:bg-hover/35 ${
          !cap.enabled || okCount === 0 ? "opacity-75" : ""
        }`}
      >
        {/* Line 1: Human title + single status badge */}
        <div className="flex items-center justify-between gap-2">
          <span className="truncate text-[14px] font-semibold text-ink">{cap.name}</span>
          {statusBadge}
        </div>

        {/* Line 2: Where + Which tool & model */}
        <div className="flex flex-wrap items-center gap-1.5 text-[12px] text-ink-2">
          {pinnedNodeId ? (
            <span className="inline-flex items-center rounded-[6px] bg-accent-tint px-2 py-0.5 text-[11.5px] font-medium text-accent">
              仅 {pinnedLabel}
            </span>
          ) : (
            <span className="inline-flex items-center rounded-[6px] bg-inset px-2 py-0.5 text-[11.5px] text-ink-2">
              {okCount}/{scopedNodes.length} 台可用
            </span>
          )}
          <span>{harnessLabel(cap.harness_instance_id)}</span>
          <span className="opacity-40">·</span>
          <span className="font-mono text-[11.5px] text-ink">
            {cap.model || "跟随机器默认"}
          </span>
          {efLabel && <span className="text-[11.5px] text-ink-3">· {efLabel}</span>}
        </div>

        {/* Line 3: Concise plain description + Chinese fallback names */}
        <div className="space-y-1.5">
          {cap.when_to_use && (
            <p className="line-clamp-2 text-[12px] leading-relaxed text-ink-3">
              {cap.when_to_use}
            </p>
          )}
          <div className="flex items-center justify-between gap-2 border-t border-line pt-2 text-[11.5px] text-ink-3">
            <span className="truncate">
              {fbNames.length > 0 ? `不可用时接替：${fbNames.join(" → ")}` : "未设置接替规则"}
            </span>
            {cap.supports_vision && <span className="shrink-0">支持看图</span>}
          </div>
        </div>
      </button>
    );
  };

  return (
    <div className="space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-[17px] font-semibold tracking-tight text-ink">模型与派工规则</h2>
          <p className="mt-1 max-w-[600px] text-[12.5px] leading-relaxed text-ink-3">
            告诉 Alex 不同任务优先派哪台机器、用什么模型，以及额度用完或离线时由谁接替。每台机器的模型按实测独立发现，互不假设相同。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void handleOpenStarter()}
            disabled={onlineNodes.length === 0}
          >
            <Sparkles className="size-3.5 text-accent" />
            <span>自动推荐分工</span>
          </Button>
          <Button variant="primary" size="sm" onClick={() => openCreate()}>
            <Plus className="size-3.5" />
            <span>新增派工规则</span>
          </Button>
        </div>
      </div>

      {/* Honest degraded probing banner (only shown when real online nodes lack probed models) */}
      {degradedClaudeOrCodex > 0 && (
        <div className="rounded-[10px] border border-orange/30 bg-orange-tint/45 px-3.5 py-2.5 text-[12px] leading-relaxed text-ink">
          <strong className="font-semibold text-orange">提示：</strong>
          有 {degradedClaudeOrCodex} 个在线工具尚未探测到本地模型列表。为防止派错模型，指定了具体模型的规则不会盲目派发给未探测到的机器，可检查该机器 CLI 配置或改为「跟随机器默认」。
        </div>
      )}

      {/* Quiet collapsible online machines inventory + optional space default node */}
      <div className="overflow-hidden rounded-[11px] border border-line bg-surface shadow-hairline">
        <button
          type="button"
          onClick={() => setMachinesExpanded((v) => !v)}
          className="flex w-full flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-left transition-colors hover:bg-hover/40"
        >
          <span className="flex items-center gap-2 text-[12.5px] text-ink">
            <span
              className={`size-2 shrink-0 rounded-full ${
                onlineNodes.length > 0 ? "bg-green" : "bg-ink-3"
              }`}
            />
            <span className="font-medium">
              已连接 {onlineNodes.length}/{sortedNodes.length} 台机器
            </span>
            <span className="text-ink-3">· 各机器模型已独立实测</span>
          </span>
          <span className="inline-flex items-center gap-1 text-[11.5px] text-ink-3">
            <span>{machinesExpanded ? "收起各机器模型清单" : "查看每台机器有什么模型"}</span>
            {machinesExpanded ? (
              <ChevronDown className="size-3.5" />
            ) : (
              <ChevronRight className="size-3.5" />
            )}
          </span>
        </button>

        {machinesExpanded && (
          <div className="space-y-3 border-t border-line bg-page p-3.5">
            <div className="grid grid-cols-1 gap-2.5 md:grid-cols-2">
              {sortedNodes.map((n) => {
                const descs = (n.harness_descriptors ?? []).filter((d) => d.id !== "mock");
                return (
                  <div
                    key={n.id}
                    className="space-y-1.5 rounded-[9px] border border-line bg-surface p-3"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="flex items-center gap-2 text-[12.5px] font-semibold text-ink">
                        <span
                          className={`size-2 rounded-full ${
                            n.state === "online" ? "bg-green" : "bg-ink-3/60"
                          }`}
                        />
                        <span>{n.name || n.id}</span>
                        <span className="font-mono text-[11px] font-normal text-ink-3">
                          {n.id}
                        </span>
                      </span>
                      <span
                        className={`rounded-full px-2 py-0.5 text-[10.5px] font-medium ${
                          n.state === "online"
                            ? "bg-green-tint text-green"
                            : "bg-inset text-ink-3"
                        }`}
                      >
                        {n.state === "online" ? "在线" : "离线"}
                      </span>
                    </div>
                    {descs.length === 0 ? (
                      <div className="text-[11.5px] text-ink-3">暂无工具上报</div>
                    ) : (
                      <div className="space-y-1 text-[11.5px] text-ink-2">
                        {descs.map((d) => {
                          const models = d.available_models ?? [];
                          const preview = models.slice(0, 4).join("、");
                          return (
                            <div key={d.id} className="leading-snug">
                              <span className="font-medium text-ink">{harnessLabel(d.id)}：</span>
                              {models.length > 0 ? (
                                <span className="font-mono text-[11px]">
                                  {preview}
                                  {models.length > 4 ? ` 等 ${models.length} 个` : ""}
                                </span>
                              ) : d.default_model ? (
                                <span className="font-mono text-[11px]">
                                  默认 {d.default_model}
                                </span>
                              ) : (
                                <span className="text-orange">未探测到模型列表</span>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>

            {activeSpace && (
              <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-3">
                <div>
                  <div className="text-[12px] font-medium text-ink">
                    空间优先机器（{activeSpace.name}）
                  </div>
                  <div className="text-[11px] text-ink-3">
                    当多台机器同时满足规则且未绑定特定仓库时，优先落在所选机器
                  </div>
                </div>
                <div className="flex items-center gap-2">
                  {spaces.length > 1 && (
                    <div className="w-[140px]">
                      <SelectPopover
                        value={activeSpace.id}
                        options={spaces.map((sp) => ({ value: sp.id, label: sp.name }))}
                        onChange={setSelectedSpaceId}
                        ariaLabel="选择空间"
                      />
                    </div>
                  )}
                  <div className="w-[230px]">
                    <SelectPopover
                      value={activeSpace.default_node_id || ""}
                      options={defaultNodeOptions}
                      disabled={savingDefaultNode}
                      align="right"
                      onChange={(v) => void handleUpdateDefaultNode(v)}
                      ariaLabel="选择优先机器"
                    />
                  </div>
                </div>
              </div>
            )}
          </div>
        )}
      </div>

      {/* Simple 2-way view switcher + reprobe */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex rounded-[8px] border border-line bg-inset p-0.5 text-[12px]">
          {(
            [
              ["role", "按任务分工看"],
              ["machine", "按机器看"],
            ] as const
          ).map(([key, label]) => (
            <button
              key={key}
              type="button"
              onClick={() => setViewMode(key)}
              className={`rounded-[6px] px-3 py-1 transition-colors ${
                viewMode === key
                  ? "bg-surface font-medium text-ink shadow-hairline"
                  : "text-ink-3 hover:text-ink"
              }`}
            >
              {label}
            </button>
          ))}
        </div>

        <button
          type="button"
          disabled={refreshingAll || loading}
          onClick={() => void handleRefreshAll()}
          className="inline-flex h-7 items-center gap-1.5 rounded-[7px] px-2.5 text-[12px] text-ink-3 transition-colors hover:bg-hover hover:text-ink disabled:opacity-50"
        >
          <RefreshCw className={`size-3.5 ${refreshingAll ? "animate-spin" : ""}`} />
          <span>{refreshingAll ? "刷新中…" : "重新探测在线机器"}</span>
        </button>
      </div>

      {/* Rules List */}
      {capabilities.length === 0 ? (
        <div className="rounded-[14px] border border-dashed border-line-strong bg-surface px-6 py-11 text-center">
          <div className="text-[15px] font-semibold text-ink">还没设置派工规则</div>
          <p className="mx-auto mt-1.5 max-w-[440px] text-[12.5px] leading-relaxed text-ink-3">
            不用从零研究每个模型参数。Alex 已自动探测了你在线机器上的工具与模型，点下方按钮即可一键生成一套推荐分工，之后随时微调。
          </p>
          <div className="mt-4 flex flex-wrap justify-center gap-2">
            <Button
              variant="primary"
              size="sm"
              disabled={onlineNodes.length === 0}
              onClick={() => void handleOpenStarter()}
            >
              <Sparkles className="size-3.5" />
              <span>按当前机器一键生成推荐分工</span>
            </Button>
            <Button variant="secondary" size="sm" onClick={() => openCreate()}>
              手动新增一条
            </Button>
          </div>
        </div>
      ) : viewMode === "role" ? (
        <div className="space-y-6">
          {ROLE_DEFS.map((role) => {
            const matched = capabilities.filter((c) =>
              inferRolesFromTags(c.tags ?? []).includes(role.id),
            );
            if (matched.length === 0) return null;
            return (
              <section key={role.id} className="space-y-2.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <span className="text-[13px] font-semibold text-ink-2">{role.label}</span>
                    <span className="rounded-full bg-inset px-2 py-0.5 font-mono text-[10.5px] text-ink-3">
                      {matched.length}
                    </span>
                  </div>
                  <span className="text-[11.5px] text-ink-3">{role.desc}</span>
                </div>
                <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                  {matched.map(renderRuleCard)}
                </div>
              </section>
            );
          })}
        </div>
      ) : (
        <div className="space-y-6">
          {sortedNodes.map((n) => {
            const matched = capabilities.filter((c) => {
              const pinned = (c.node_id || "").trim();
              if (pinned) return pinned === n.id;
              return checkNodeSupport(n, "", c.harness_instance_id, c.model || "").tone !== "bad";
            });
            return (
              <section key={n.id} className="space-y-2.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <span
                      className={`size-2 rounded-full ${
                        n.state === "online" ? "bg-green" : "bg-ink-3/60"
                      }`}
                    />
                    <span className="text-[13.5px] font-semibold text-ink">
                      {n.name || n.id}
                    </span>
                    <span className="font-mono text-[11px] text-ink-3">
                      {n.id} · {n.state === "online" ? "在线" : "离线"}
                    </span>
                  </div>
                  <button
                    type="button"
                    onClick={() => openCreate(n.id)}
                    className="inline-flex h-7 items-center gap-1 rounded-[7px] px-2 text-[12px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
                  >
                    <Plus className="size-3.5" />
                    <span>为这台机器加规则</span>
                  </button>
                </div>
                {matched.length > 0 ? (
                  <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                    {matched.map(renderRuleCard)}
                  </div>
                ) : (
                  <div className="rounded-[10px] border border-dashed border-line px-4 py-3 text-[12px] text-ink-3">
                    这台机器当前没有匹配的可运行规则。
                  </div>
                )}
              </section>
            );
          })}
        </div>
      )}

      {/* Collapsed-by-default Dry-Run Simulator (Zero native <select>) */}
      <div className="overflow-hidden rounded-[12px] border border-line bg-surface shadow-hairline">
        <button
          type="button"
          onClick={() => setSimOpen((v) => !v)}
          className="flex w-full items-center justify-between gap-2 px-4 py-3 text-left transition-colors hover:bg-hover/40"
        >
          <span className="flex items-center gap-2 text-[12.5px] font-medium text-ink-2">
            {simOpen ? <ChevronDown className="size-4" /> : <ChevronRight className="size-4" />}
            <span>派工测试：模拟一句话会派给哪台机器和模型</span>
          </span>
          <span className="text-[11.5px] text-ink-3">仅预览，不消耗额度</span>
        </button>

        {simOpen && (
          <div className="space-y-3 border-t border-line p-4">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div className="space-y-1">
                <label className="text-[11.5px] font-medium text-ink-2">任务类型</label>
                <SelectPopover
                  value={simRole}
                  options={ROLE_DEFS.map((r) => ({
                    value: r.id,
                    label: r.label,
                    subtitle: r.desc,
                  }))}
                  onChange={setSimRole}
                />
              </div>
              <div className="space-y-1">
                <label className="text-[11.5px] font-medium text-ink-2">偏好机器（可选）</label>
                <SelectPopover
                  value={simPreferredNode}
                  options={[
                    { value: "", label: "不指定（自动选优）" },
                    ...machineOptions,
                  ]}
                  onChange={setSimPreferredNode}
                />
              </div>
              <div className="flex items-end">
                <ToggleSwitch
                  checked={simVision}
                  onChange={setSimVision}
                  label="包含截图/图片"
                />
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <input
                type="text"
                value={simPrompt}
                onChange={(e) => setSimPrompt(e.target.value)}
                placeholder="可选：输入一句真实指令（如「帮我在 devbox 上重构接口」）…"
                className="ade-input flex-1 text-[12.5px]"
              />
              <Button
                variant="primary"
                size="sm"
                disabled={simRunning}
                onClick={() => void handleRunSimulate()}
              >
                <Play className="size-3.5" />
                <span>{simRunning ? "测试中…" : "运行测试"}</span>
              </Button>
            </div>

            {simResult && (
              <div className="space-y-2.5 rounded-[10px] border border-line bg-inset/50 p-3 text-[12px]">
                {simResult.chosen_node_id ? (
                  <div className="text-ink">
                    <span className="font-semibold text-green">✓ 预计派发：</span>
                    <strong>
                      {capNameMap.get(simResult.capability_id || "") ||
                        simResult.capability_id ||
                        "默认"}
                    </strong>{" "}
                    →{" "}
                    <span className="font-mono">
                      {nodeNameMap.get(simResult.chosen_node_id) || simResult.chosen_node_id} ·{" "}
                      {harnessLabel(simResult.harness_instance_id || "")} ·{" "}
                      {simResult.model || "默认模型"}
                    </span>
                    {simResult.used_fallback && (
                      <span className="ml-2 rounded-full bg-orange-tint px-2 py-0.5 text-[11px] text-orange">
                        已自动切入接替规则
                      </span>
                    )}
                  </div>
                ) : (
                  <div className="font-medium text-red">当前没有立即可用的候选规则</div>
                )}

                {simResult.decisions.length > 0 && (
                  <div className="max-h-48 overflow-y-auto border-t border-line pt-2">
                    <table className="w-full text-left text-[11.5px]">
                      <thead>
                        <tr className="text-ink-3">
                          <th className="py-1 pr-2 font-medium">规则</th>
                          <th className="py-1 pr-2 font-medium">机器</th>
                          <th className="py-1 pr-2 font-medium">模型</th>
                          <th className="py-1 font-medium">判定</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-line/60">
                        {simResult.decisions.slice(0, 12).map((d, idx) => (
                          <tr key={`${d.node_id}-${d.capability_id}-${idx}`}>
                            <td className="py-1.5 pr-2 text-ink">
                              {capNameMap.get(d.capability_id) || d.capability_id}
                            </td>
                            <td className="py-1.5 pr-2 text-ink-2">
                              {d.node_name || d.node_id}
                            </td>
                            <td className="py-1.5 pr-2 font-mono text-ink-2">
                              {d.model || "默认"}
                            </td>
                            <td className="py-1.5">
                              {d.eligible ? (
                                <span className="text-green">
                                  候选（{Math.round(d.score ?? 0)} 分）
                                </span>
                              ) : (
                                <span className="text-ink-3">未选中：{d.reason}</span>
                              )}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </div>

      {/* 3-Step Create / Edit Modal (100% custom controls) */}
      {modalOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/55 p-4 backdrop-blur-[2px]"
          onClick={(e) => {
            if (e.target === e.currentTarget) setModalOpen(false);
          }}
        >
          <div
            role="dialog"
            aria-modal="true"
            className="flex max-h-[90vh] w-full max-w-[590px] flex-col overflow-hidden rounded-[14px] border border-line-strong bg-surface shadow-overlay"
          >
            <div className="flex items-center justify-between border-b border-line px-5 py-3.5">
              <div className="text-[15px] font-semibold text-ink">
                {creating ? "新增派工规则" : `编辑规则 · ${name || capId}`}
              </div>
              <button
                type="button"
                aria-label="关闭"
                onClick={() => setModalOpen(false)}
                className="inline-flex size-7 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="space-y-5 overflow-y-auto px-5 py-4">
              {/* Step 1: Where + Which Model */}
              <section className="space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2 text-[13px] font-semibold text-ink">
                    <span className="inline-flex size-5 items-center justify-center rounded-full bg-inset font-mono text-[11px] text-ink-2">
                      1
                    </span>
                    <span>在哪台机器跑、用什么模型</span>
                  </div>
                  <div className="inline-flex rounded-[8px] border border-line bg-inset p-0.5 text-[11.5px]">
                    {(
                      [
                        ["pinned", "固定某台机器"],
                        ["portable", "任意支持该模型的机器"],
                      ] as const
                    ).map(([mode, label]) => (
                      <button
                        key={mode}
                        type="button"
                        onClick={() => {
                          setScopeMode(mode);
                          if (mode === "pinned" && !nodeId && sortedNodes[0]) {
                            setNodeId(sortedNodes[0].id);
                          }
                        }}
                        className={`rounded-[6px] px-2.5 py-1 transition-colors ${
                          scopeMode === mode
                            ? "bg-surface font-medium text-ink shadow-hairline"
                            : "text-ink-3 hover:text-ink"
                        }`}
                      >
                        {label}
                      </button>
                    ))}
                  </div>
                </div>

                {scopeMode === "pinned" && (
                  <div className="space-y-1">
                    <label className="text-[11.5px] font-medium text-ink-2">选择机器</label>
                    <SelectPopover
                      value={nodeId}
                      options={machineOptions}
                      onChange={(nextNode) => {
                        setNodeId(nextNode);
                        setModel("");
                        setCustomModelMode(false);
                        const nodeObj = sortedNodes.find((n) => n.id === nextNode);
                        const descs = (nodeObj?.harness_descriptors ?? []).filter(
                          (d) => d.id !== "mock",
                        );
                        if (descs.length > 0 && !descs.some((d) => d.id === harnessId)) {
                          setHarnessId(descs[0].id);
                        }
                      }}
                    />
                  </div>
                )}

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[11.5px] font-medium text-ink-2">命令行工具</label>
                    <SelectPopover
                      value={harnessId}
                      options={
                        harnessOptions.length > 0
                          ? harnessOptions
                          : [
                              { value: "claude-code", label: "Claude Code" },
                              { value: "codex", label: "Codex" },
                              { value: "agy", label: "Antigravity (AGY)" },
                            ]
                      }
                      onChange={(nextHarness) => {
                        setHarnessId(nextHarness);
                        setModel("");
                        setCustomModelMode(false);
                      }}
                    />
                  </div>
                  <div className="space-y-1">
                    <label className="text-[11.5px] font-medium text-ink-2">思考深度</label>
                    <div className="inline-flex h-[36px] w-full rounded-[9px] border border-line-strong bg-inset p-0.5 text-[12px]">
                      {(
                        [
                          ["", "自动"],
                          ["low", "轻"],
                          ["medium", "中"],
                          ["high", "深"],
                          ["xhigh", "极深"],
                        ] as const
                      ).map(([val, lbl]) => (
                        <button
                          key={val || "auto"}
                          type="button"
                          onClick={() => setEffort(val)}
                          className={`flex-1 rounded-[7px] transition-colors ${
                            effort === val
                              ? "bg-surface font-medium text-ink shadow-hairline"
                              : "text-ink-3 hover:text-ink"
                          }`}
                        >
                          {lbl}
                        </button>
                      ))}
                    </div>
                  </div>
                </div>

                <div className="space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <label className="text-[11.5px] font-medium text-ink-2">选择模型</label>
                    <span className="text-[11px] text-ink-3">
                      {modalModelInventory.sources.length > 0
                        ? `来自 ${modalModelInventory.sources[0]}`
                        : "未探测到模型列表"}
                    </span>
                  </div>
                  <SelectPopover
                    value={customModelMode ? CUSTOM_SENTINEL : model}
                    options={modelOptions}
                    searchable
                    searchPlaceholder="搜索模型名或适用场景…"
                    footer={
                      <span>
                        仅显示所选范围实测模型 · 规格简介来自{" "}
                        <span className="font-mono">models.dev</span>
                      </span>
                    }
                    onChange={(v) => {
                      if (v === CUSTOM_SENTINEL) {
                        setCustomModelMode(true);
                        setModel("");
                      } else {
                        setCustomModelMode(false);
                        setModel(v);
                      }
                    }}
                  />
                  {customModelMode && (
                    <input
                      type="text"
                      value={model}
                      onChange={(e) => setModel(e.target.value)}
                      placeholder="输入模型名称（如自定义网关模型）"
                      className="ade-input font-mono text-[12px]"
                    />
                  )}
                </div>

                {/* Quiet 1-box Compatibility + Model Intel summary */}
                <div className="rounded-[9px] border border-line bg-page px-3 py-2.5 text-[12px]">
                  <div className="flex flex-wrap items-center gap-2">
                    <span
                      className={`size-2 shrink-0 rounded-full ${
                        modalEligibleCount > 0 ? "bg-green" : "bg-orange"
                      }`}
                    />
                    <span className="font-medium text-ink">
                      {modalEligibleCount > 0
                        ? `${modalEligibleCount}/${modalChecks.length} 台在线机器可立即运行`
                        : "当前暂无在线兼容机器（将自动走接替规则）"}
                    </span>
                    {modalIntel?.found_in_catalog ? (
                      <span className="rounded-full bg-inset px-2 py-0.5 font-mono text-[10.5px] text-ink-2">
                        {[
                          formatContextLimit(modalIntel.context_limit),
                          formatPricePerM(
                            modalIntel.cost_input_per_m,
                            modalIntel.cost_output_per_m,
                          ),
                        ]
                          .filter(Boolean)
                          .join(" · ") || "models.dev"}
                      </span>
                    ) : effectiveModalModel ? (
                      <span className="rounded-full bg-orange-tint px-2 py-0.5 text-[10.5px] text-orange">
                        内部/未收录模型
                      </span>
                    ) : null}
                  </div>
                  <div className="mt-1 text-[11.5px] text-ink-3">
                    {modalIntel
                      ? [
                          modalIntel.description || modalIntel.recommended_when_to_use,
                          formatLocalStatLine(modalLocalStat),
                        ]
                          .filter(Boolean)
                          .join(" · ")
                      : "选好模型后可点击下方「按模型自动推荐」省去手动填写。"}
                  </div>
                </div>
              </section>

              {/* Step 2: What task roles */}
              <section className="space-y-3 border-t border-line pt-4">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2 text-[13px] font-semibold text-ink">
                    <span className="inline-flex size-5 items-center justify-center rounded-full bg-inset font-mono text-[11px] text-ink-2">
                      2
                    </span>
                    <span>它主要负责哪类任务</span>
                  </div>
                  <button
                    type="button"
                    onClick={() => void handleAutoFillRecommendation()}
                    className="inline-flex h-7 items-center gap-1 rounded-[7px] border border-accent/30 bg-accent-tint px-2.5 text-[11.5px] font-medium text-accent transition-opacity hover:opacity-85"
                  >
                    <Sparkles className="size-3" />
                    <span>按模型自动推荐</span>
                  </button>
                </div>

                <div className="flex flex-wrap gap-2">
                  {ROLE_DEFS.map((r) => {
                    const active = selectedRoles.includes(r.id);
                    return (
                      <button
                        key={r.id}
                        type="button"
                        onClick={() => {
                          setSelectedRoles((cur) => {
                            const next = cur.includes(r.id)
                              ? cur.filter((x) => x !== r.id)
                              : [...cur, r.id];
                            return next.length > 0 ? next : [r.id];
                          });
                        }}
                        className={`inline-flex items-center gap-1.5 rounded-full border px-3 py-1 text-[12px] transition-colors ${
                          active
                            ? "border-ink bg-ink font-medium text-canvas"
                            : "border-line-strong bg-inset text-ink-2 hover:bg-hover hover:text-ink"
                        }`}
                      >
                        {active && <Check className="size-3" />}
                        <span>{r.label}</span>
                      </button>
                    );
                  })}
                </div>

                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <div className="space-y-1">
                    <label className="text-[11.5px] font-medium text-ink-2">规则名称</label>
                    <input
                      type="text"
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                      placeholder="如：Devbox 内网编码"
                      className="ade-input text-[12.5px]"
                    />
                  </div>
                  <div className="flex items-end">
                    <ToggleSwitch
                      checked={isDefault}
                      onChange={setIsDefault}
                      label="设为日常默认规则"
                    />
                  </div>
                </div>

                <div className="space-y-1">
                  <div className="flex items-center justify-between gap-2">
                    <label className="text-[11.5px] font-medium text-ink-2">
                      一句话说明（Alex 拆解任务时会参考）
                    </label>
                    {autoFillToast && (
                      <span className="text-[11px] text-green">{autoFillToast}</span>
                    )}
                  </div>
                  <textarea
                    rows={2}
                    value={whenToUse}
                    onChange={(e) => setWhenToUse(e.target.value)}
                    placeholder="例如：适合内网代码仓库开发与联调，不消耗外部订阅额度。"
                    className="ade-input resize-none text-[12.5px]"
                  />
                </div>
              </section>

              {/* Step 3: Visual Chinese-name Fallback Picker */}
              <section className="space-y-2.5 border-t border-line pt-4">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2 text-[13px] font-semibold text-ink">
                    <span className="inline-flex size-5 items-center justify-center rounded-full bg-inset font-mono text-[11px] text-ink-2">
                      3
                    </span>
                    <span>额度用完或机器离线时，谁来接替</span>
                  </div>
                  <span className="text-[11px] text-ink-3">按顺序自动切换</span>
                </div>

                {fallbacks.length > 0 && (
                  <div className="flex flex-wrap gap-1.5">
                    {fallbacks.map((fid, idx) => (
                      <span
                        key={fid}
                        className="inline-flex items-center gap-1.5 rounded-[8px] border border-line bg-inset px-2.5 py-1 text-[12px] text-ink"
                      >
                        <span className="font-mono text-[11px] text-ink-3">{idx + 1}.</span>
                        <span>{capNameMap.get(fid) || fid}</span>
                        <button
                          type="button"
                          aria-label="移除接替规则"
                          onClick={() =>
                            setFallbacks((cur) => cur.filter((item) => item !== fid))
                          }
                          className="text-ink-3 hover:text-ink"
                        >
                          <X className="size-3" />
                        </button>
                      </span>
                    ))}
                  </div>
                )}

                <SelectPopover
                  value=""
                  options={fallbackOptions}
                  disabled={fallbackOptions.length === 0}
                  placeholder={
                    fallbackOptions.length > 0
                      ? "+ 添加一条接替规则…"
                      : "没有更多可选的接替规则"
                  }
                  onChange={(fid) => {
                    if (fid && !fallbacks.includes(fid)) {
                      setFallbacks((cur) => [...cur, fid]);
                    }
                  }}
                />
              </section>

              {/* Collapsed Advanced Options */}
              <details className="border-t border-line pt-3">
                <summary className="cursor-pointer select-none text-[12px] text-ink-3 hover:text-ink">
                  更多调度选项（费用/速度偏好、看图支持、优先级、内部标识）
                </summary>
                <div className="mt-3 space-y-3">
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                      <label className="text-[11.5px] text-ink-2">费用档</label>
                      <div className="inline-flex h-[34px] w-full rounded-[8px] border border-line-strong bg-inset p-0.5 text-[12px]">
                        {(
                          [
                            ["low", "省钱"],
                            ["medium", "均衡"],
                            ["high", "旗舰"],
                          ] as const
                        ).map(([v, l]) => (
                          <button
                            key={v}
                            type="button"
                            onClick={() => setCostTier(v)}
                            className={`flex-1 rounded-[6px] transition-colors ${
                              costTier === v
                                ? "bg-surface font-medium text-ink shadow-hairline"
                                : "text-ink-3 hover:text-ink"
                            }`}
                          >
                            {l}
                          </button>
                        ))}
                      </div>
                    </div>
                    <div className="space-y-1">
                      <label className="text-[11.5px] text-ink-2">速度档</label>
                      <div className="inline-flex h-[34px] w-full rounded-[8px] border border-line-strong bg-inset p-0.5 text-[12px]">
                        {(
                          [
                            ["fast", "极速"],
                            ["medium", "标准"],
                            ["slow", "深度"],
                          ] as const
                        ).map(([v, l]) => (
                          <button
                            key={v}
                            type="button"
                            onClick={() => setSpeedTier(v)}
                            className={`flex-1 rounded-[6px] transition-colors ${
                              speedTier === v
                                ? "bg-surface font-medium text-ink shadow-hairline"
                                : "text-ink-3 hover:text-ink"
                            }`}
                          >
                            {l}
                          </button>
                        ))}
                      </div>
                    </div>
                  </div>

                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <ToggleSwitch
                      checked={supportsVision}
                      onChange={setSupportsVision}
                      label="支持看截图/图片"
                    />
                    <ToggleSwitch
                      checked={enabled}
                      onChange={setEnabled}
                      label="启用此规则"
                    />
                  </div>

                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <div className="space-y-1">
                      <label className="text-[11.5px] text-ink-2">
                        同场景优先顺序（越小越优先）
                      </label>
                      <input
                        type="number"
                        value={priority}
                        onChange={(e) => setPriority(e.target.value)}
                        className="ade-input font-mono text-[12px]"
                      />
                    </div>
                    <div className="space-y-1">
                      <label className="text-[11.5px] text-ink-2">
                        内部标识（留空自动生成）
                      </label>
                      <input
                        type="text"
                        value={capId}
                        disabled={!creating}
                        onChange={(e) => setCapId(e.target.value)}
                        placeholder="自动生成"
                        className="ade-input font-mono text-[12px] disabled:opacity-60"
                      />
                    </div>
                  </div>
                </div>
              </details>
            </div>

            <div className="flex items-center justify-between gap-2 border-t border-line px-5 py-3">
              <div>
                {!creating && (
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={deleting || saving}
                    onClick={() => void handleDelete()}
                    className="text-red hover:bg-red-tint"
                  >
                    <Trash2 className="size-3.5" />
                    <span>{deleting ? "删除中…" : "删除规则"}</span>
                  </Button>
                )}
              </div>
              <div className="flex items-center gap-2">
                <Button variant="secondary" size="sm" onClick={() => setModalOpen(false)}>
                  取消
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  disabled={saving}
                  onClick={() => void handleSave()}
                >
                  <Save className="size-3.5" />
                  <span>{saving ? "保存中…" : "保存规则"}</span>
                </Button>
              </div>
            </div>
          </div>
        </div>
      )}

      {/* 1-Click Starter Recommendations Modal */}
      {starterOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/55 p-4 backdrop-blur-[2px]"
          onClick={(e) => {
            if (e.target === e.currentTarget) setStarterOpen(false);
          }}
        >
          <div
            role="dialog"
            aria-modal="true"
            className="flex max-h-[85vh] w-full max-w-[560px] flex-col overflow-hidden rounded-[14px] border border-line-strong bg-surface shadow-overlay"
          >
            <div className="flex items-center justify-between border-b border-line px-5 py-3.5">
              <div className="flex items-center gap-2 text-[15px] font-semibold text-ink">
                <Sparkles className="size-4 text-accent" />
                <span>按当前在线机器自动推荐分工</span>
              </div>
              <button
                type="button"
                aria-label="关闭"
                onClick={() => setStarterOpen(false)}
                className="inline-flex size-7 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="space-y-3 overflow-y-auto px-5 py-4">
              <p className="text-[12px] leading-relaxed text-ink-3">
                已按「SOTA 架构规划 → 主力编码/文档 → 独立评审 → 低成本实现 Worker」四层混合架构，结合在线机器实测模型与{" "}
                <span className="font-mono">models.dev</span>{" "}
                最新版本/成本数据生成推荐分工：
              </p>

              {starterLoading ? (
                <div className="py-8 text-center text-[12.5px] text-ink-3">正在分析在线机器…</div>
              ) : starterRecs.length === 0 ? (
                <div className="py-8 text-center text-[12.5px] text-ink-3">
                  当前在线机器暂无可推荐的实测模型，请先检查节点状态。
                </div>
              ) : (
                <div className="space-y-2">
                  {starterRecs.map((rec) => {
                    const checked = starterPicked.has(rec.id);
                    const loc = rec.node_id
                      ? `仅 ${nodeNameMap.get(rec.node_id) || rec.node_id}`
                      : "任意支持该模型的机器";
                    return (
                      <button
                        key={rec.id}
                        type="button"
                        onClick={() => {
                          setStarterPicked((cur) => {
                            const next = new Set(cur);
                            if (next.has(rec.id)) next.delete(rec.id);
                            else next.add(rec.id);
                            return next;
                          });
                        }}
                        className="flex w-full items-start gap-3 rounded-[10px] border border-line-strong bg-page p-3 text-left transition-colors hover:bg-hover/40"
                      >
                        <span
                          className={`mt-0.5 inline-flex size-[18px] shrink-0 items-center justify-center rounded-[5px] border transition-colors ${
                            checked
                              ? "border-accent bg-accent text-white"
                              : "border-line-strong bg-surface"
                          }`}
                        >
                          {checked && <Check className="size-3 stroke-[2.5]" />}
                        </span>
                        <div className="min-w-0 flex-1 space-y-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-[13px] font-semibold text-ink">{rec.name}</span>
                            {rec.is_default && (
                              <span className="rounded-full bg-accent-tint px-2 py-0.5 text-[10.5px] text-accent">
                                默认
                              </span>
                            )}
                          </div>
                          <div className="text-[11.5px] text-ink-2">
                            {loc} · {harnessLabel(rec.harness_instance_id)} ·{" "}
                            <span className="font-mono">{rec.model || "跟随默认"}</span>
                            {rec.reasoning_effort ? (
                              <span className="ml-1 font-mono text-ink-3">
                                · {rec.reasoning_effort}
                              </span>
                            ) : null}
                          </div>
                          <div className="text-[11.5px] text-ink-3">{rec.reason}</div>
                        </div>
                      </button>
                    );
                  })}
                </div>
              )}
            </div>

            <div className="flex items-center justify-between gap-2 border-t border-line px-5 py-3">
              <span className="text-[12px] text-ink-3">已选 {starterPicked.size} 条推荐规则</span>
              <div className="flex items-center gap-2">
                <Button variant="secondary" size="sm" onClick={() => setStarterOpen(false)}>
                  取消
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  disabled={starterApplying || starterPicked.size === 0}
                  onClick={() => void handleApplyStarter()}
                >
                  {starterApplying ? "应用中…" : "应用所选规则"}
                </Button>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
