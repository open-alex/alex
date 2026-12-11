import { useCallback, useMemo, useState } from "react";
import { ChevronDown, ChevronRight, Cpu, Play, Plus, RefreshCw, Save, Trash2, X } from "lucide-react";
import {
  api,
  type CapabilityProfileDTO,
  type NodeDTO,
  type SimulateScheduleResponse,
  type SpaceDTO,
} from "../../api/client";
import { resolveHarnessCatalog } from "../ade/HarnessIcons";
import { resolveDefaultSpaceId } from "../../lib/spaces";
import { Button } from "../beautifui/Button";
import { ValuePill } from "../beautifui/ValuePill";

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
const EFFORT_SUFFIX_RE = /-(low|medium|high|xhigh|max)$/i;

interface NodeCompatibility {
  nodeId: string;
  label: string;
  online: boolean;
  supported: boolean;
  reason: string;
}

/** Mirrors backend nodeSupportsProfileModel so the modal shows exact scheduling coverage before save. */
function evaluateNodeSupport(node: NodeDTO, harnessId: string, model: string): NodeCompatibility {
  const cleanHarness = harnessId.trim();
  const cleanModel = model.trim();
  const label = node.name?.trim() || node.id;
  const online = node.state === "online";
  if (!cleanHarness) {
    return { nodeId: node.id, label, online, supported: false, reason: "未选 Harness" };
  }
  const instances = node.harness_instances ?? [];
  const descs = node.harness_descriptors ?? [];
  const desc = descs.find((d) => d.id === cleanHarness);
  const hasHarness =
    desc !== undefined || instances.includes(cleanHarness) || (instances.length === 0 && descs.length === 0);
  if (!hasHarness) {
    return { nodeId: node.id, label, online, supported: false, reason: `未安装 ${cleanHarness}` };
  }
  if (cleanModel && desc?.available_models && desc.available_models.length > 0) {
    if (!desc.available_models.includes(cleanModel)) {
      return { nodeId: node.id, label, online, supported: false, reason: "未上报该模型" };
    }
  }
  if (!online) {
    return { nodeId: node.id, label, online: false, supported: false, reason: node.state || "离线" };
  }
  return { nodeId: node.id, label, online: true, supported: true, reason: "" };
}

function splitCommaList(raw: string): string[] {
  return raw
    .split(/[,，\s]+/)
    .map((s) => s.trim())
    .filter(Boolean);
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

  // Modal state
  const [modalOpen, setModalOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [capId, setCapId] = useState("");
  const [name, setName] = useState("");
  const [harnessId, setHarnessId] = useState("agy");
  const [customHarnessMode, setCustomHarnessMode] = useState(false);
  const [model, setModel] = useState("");
  const [customModelMode, setCustomModelMode] = useState(false);
  const [effort, setEffort] = useState("");
  const [tagsText, setTagsText] = useState("");
  const [whenToUse, setWhenToUse] = useState("");
  const [costTier, setCostTier] = useState("medium");
  const [speedTier, setSpeedTier] = useState("medium");
  const [supportsVision, setSupportsVision] = useState(false);
  const [fallbacksText, setFallbacksText] = useState("");
  const [priority, setPriority] = useState("100");
  const [isDefault, setIsDefault] = useState(false);
  const [enabled, setEnabled] = useState(true);
  const [saving, setSaving] = useState(false);
  const [deleting, setDeleting] = useState(false);

  // Collapsible dry-run simulator
  const [simOpen, setSimOpen] = useState(false);
  const [simPrompt, setSimPrompt] = useState("");
  const [simCapId, setSimCapId] = useState("");
  const [simTags, setSimTags] = useState("");
  const [simPreferredNode, setSimPreferredNode] = useState("");
  const [simAttachments, setSimAttachments] = useState(false);
  const [simVision, setSimVision] = useState(false);
  const [simRunning, setSimRunning] = useState(false);
  const [simResult, setSimResult] = useState<SimulateScheduleResponse | null>(null);

  const harnessCatalog = useMemo(() => resolveHarnessCatalog(nodes), [nodes]);
  const onlineNodeCount = useMemo(
    () => nodes.filter((n) => n.state === "online").length,
    [nodes],
  );
  const sortedNodes = useMemo(
    () => [...nodes].sort((a, b) => a.id.localeCompare(b.id)),
    [nodes],
  );
  const selectedHarnessEntry = useMemo(
    () => harnessCatalog.find((entry) => entry.id === harnessId.trim()) ?? null,
    [harnessCatalog, harnessId],
  );
  const availableModels = useMemo(
    () => selectedHarnessEntry?.availableModels ?? [],
    [selectedHarnessEntry],
  );
  const availableEfforts = useMemo(
    () =>
      selectedHarnessEntry && selectedHarnessEntry.supportedEfforts.length > 0
        ? selectedHarnessEntry.supportedEfforts
        : ["low", "medium", "high", "xhigh", "max"],
    [selectedHarnessEntry],
  );
  const modelOnlineCount = useMemo(() => {
    const map = new Map<string, number>();
    for (const m of availableModels) {
      let count = 0;
      for (const n of sortedNodes) {
        if (evaluateNodeSupport(n, harnessId, m).supported) {
          count += 1;
        }
      }
      map.set(m, count);
    }
    return map;
  }, [availableModels, sortedNodes, harnessId]);
  const modalNodeMatches = useMemo(
    () => sortedNodes.map((n) => evaluateNodeSupport(n, harnessId, model)),
    [sortedNodes, harnessId, model],
  );
  const modalEligibleCount = useMemo(
    () => modalNodeMatches.filter((m) => m.supported).length,
    [modalNodeMatches],
  );
  const modelIncludesEffort = useMemo(
    () => EFFORT_SUFFIX_RE.test(model.trim()),
    [model],
  );

  const openCreate = useCallback(() => {
    const initialHarness = harnessCatalog[0]?.id || "claude-code";
    setCreating(true);
    setCapId("");
    setName("");
    setHarnessId(initialHarness);
    setCustomHarnessMode(false);
    setModel("");
    setCustomModelMode(false);
    setEffort("");
    setTagsText("coding");
    setWhenToUse("");
    setCostTier("medium");
    setSpeedTier("medium");
    setSupportsVision(false);
    setFallbacksText("general-multimodal");
    setPriority("130");
    setIsDefault(false);
    setEnabled(true);
    setModalOpen(true);
  }, [harnessCatalog]);

  const openEdit = useCallback(
    (cp: CapabilityProfileDTO) => {
      const entry = harnessCatalog.find((e) => e.id === cp.harness_instance_id);
      const curModel = cp.model ?? "";
      setCreating(false);
      setCapId(cp.id);
      setName(cp.name);
      setHarnessId(cp.harness_instance_id);
      setCustomHarnessMode(Boolean(cp.harness_instance_id) && !entry);
      setModel(curModel);
      setCustomModelMode(
        Boolean(curModel) && !(entry?.availableModels.includes(curModel) ?? false),
      );
      setEffort(cp.reasoning_effort ?? "");
      setTagsText((cp.tags ?? []).join(", "));
      setWhenToUse(cp.when_to_use ?? "");
      setCostTier(cp.cost_tier || "medium");
      setSpeedTier(cp.speed_tier || "medium");
      setSupportsVision(cp.supports_vision);
      setFallbacksText((cp.fallback_ids ?? []).join(", "));
      setPriority(String(cp.priority || 100));
      setIsDefault(cp.is_default);
      setEnabled(cp.enabled);
      setModalOpen(true);
    },
    [harnessCatalog],
  );

  const handleHarnessSelect = (nextValue: string) => {
    if (nextValue === CUSTOM_SENTINEL) {
      setCustomHarnessMode(true);
      setHarnessId("");
      setModel("");
      setCustomModelMode(true);
      return;
    }
    setCustomHarnessMode(false);
    setHarnessId(nextValue);
    const nextEntry = harnessCatalog.find((e) => e.id === nextValue);
    if (model && !(nextEntry?.availableModels.includes(model) ?? false)) {
      setModel("");
      setCustomModelMode(false);
    }
  };

  const handleModelSelect = (nextValue: string) => {
    if (nextValue === CUSTOM_SENTINEL) {
      setCustomModelMode(true);
      if (availableModels.includes(model)) {
        setModel("");
      }
      return;
    }
    setCustomModelMode(false);
    setModel(nextValue);
  };

  const handleDefaultNodeChange = async (nextNodeId: string) => {
    if (!activeSpace || savingDefaultNode) return;
    setSavingDefaultNode(true);
    try {
      const updated = await api.updateSpace(activeSpace.id, { default_node_id: nextNodeId });
      onSpaceUpdated?.(updated);
      onNotify(
        "success",
        nextNodeId
          ? `空间「${activeSpace.name}」默认执行节点已设为 ${nextNodeId}`
          : `已清除空间「${activeSpace.name}」默认执行节点（按负载与槽位自动择优）`,
      );
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存默认执行节点失败");
    } finally {
      setSavingDefaultNode(false);
    }
  };

  const handleSave = async () => {
    if (saving) return;
    const cleanId = capId.trim().toLowerCase();
    if (!cleanId || !harnessId.trim()) {
      onNotify("error", "请填写能力画像 ID 与 Harness");
      return;
    }
    const parsedPriority = Number.parseInt(priority, 10);
    setSaving(true);
    try {
      const tags = splitCommaList(tagsText);
      const fallbackIds = splitCommaList(fallbacksText);
      if (creating) {
        await api.createCapability({
          id: cleanId,
          name: name.trim() || cleanId,
          harness_instance_id: harnessId.trim(),
          model: model.trim() || undefined,
          reasoning_effort: effort.trim() || undefined,
          tags,
          when_to_use: whenToUse.trim(),
          cost_tier: costTier,
          speed_tier: speedTier,
          supports_vision: supportsVision,
          fallback_ids: fallbackIds,
          priority: Number.isFinite(parsedPriority) && parsedPriority > 0 ? parsedPriority : 100,
          is_default: isDefault,
          enabled,
        });
        onNotify("success", `已创建能力画像「${name.trim() || cleanId}」`);
      } else {
        await api.updateCapability(cleanId, {
          name: name.trim() || cleanId,
          harness_instance_id: harnessId.trim(),
          model: model.trim(),
          reasoning_effort: effort.trim(),
          tags,
          when_to_use: whenToUse.trim(),
          cost_tier: costTier,
          speed_tier: speedTier,
          supports_vision: supportsVision,
          fallback_ids: fallbackIds,
          priority: Number.isFinite(parsedPriority) && parsedPriority > 0 ? parsedPriority : 100,
          is_default: isDefault,
          enabled,
        });
        onNotify("success", `已更新能力画像「${name.trim() || cleanId}」`);
      }
      await onRefresh();
      setModalOpen(false);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存能力画像失败");
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async () => {
    if (creating || !capId || deleting) return;
    if (!window.confirm(`确认删除能力画像「${name || capId}」？`)) return;
    setDeleting(true);
    try {
      await api.deleteCapability(capId);
      onNotify("success", `已删除能力画像 ${capId}`);
      await onRefresh();
      setModalOpen(false);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "删除失败");
    } finally {
      setDeleting(false);
    }
  };

  const handleSimulate = async () => {
    if (simRunning) return;
    setSimRunning(true);
    try {
      const res = await api.simulateSchedule({
        space_id: activeSpace?.id || undefined,
        prompt: simPrompt.trim() || undefined,
        capability_id: simCapId || undefined,
        prefer_tags: splitCommaList(simTags),
        preferred_node_id: simPreferredNode || undefined,
        needs_attachments: simAttachments,
        needs_vision: simVision,
      });
      setSimResult(res);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "调度演练失败");
    } finally {
      setSimRunning(false);
    }
  };

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 flex-1 space-y-1">
          <h2 className="text-[16px] font-semibold tracking-tight text-ink">能力画像与调度</h2>
          <p className="text-[12.5px] leading-relaxed text-ink-3">
            无独立人格的 <span className="font-mono text-[11.5px] text-ink">Harness × Model</span> 执行能力目录。可选模型直接从在线节点上报的 <code className="font-mono text-[11px]">harness_descriptors</code> 动态加载，并实时计算可运行节点交集。
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <Button variant="secondary" size="sm" onClick={() => void onRefresh()} disabled={loading}>
            <RefreshCw className={`size-3.5 ${loading ? "animate-spin" : ""}`} />
            刷新
          </Button>
          <Button variant="primary" size="sm" onClick={openCreate}>
            <Plus className="size-3.5" />
            新建画像
          </Button>
        </div>
      </div>

      {/* Space default execution node */}
      {activeSpace && (
        <section className="space-y-2 rounded-card border border-line bg-surface p-4">
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
            <div className="min-w-0 space-y-0.5">
              <div className="text-[13px] font-semibold text-ink">默认执行节点（软偏好）</div>
              <p className="text-[11.5px] text-ink-3">
                未指定节点、未命中唯一节点名直达且未绑定仓库主机时优先落到此节点（绝不跨主机拖带本地目录）。
              </p>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              {spaces.length > 1 && (
                <select
                  aria-label="选择空间"
                  value={activeSpace.id}
                  onChange={(e) => setSelectedSpaceId(e.target.value)}
                  className="ade-input text-[12px]"
                >
                  {spaces.map((sp) => (
                    <option key={sp.id} value={sp.id}>
                      {sp.name}
                    </option>
                  ))}
                </select>
              )}
              <select
                aria-label="空间默认执行节点"
                value={activeSpace.default_node_id ?? ""}
                disabled={savingDefaultNode}
                onChange={(e) => void handleDefaultNodeChange(e.target.value)}
                className="ade-input w-full text-[12px] sm:w-56"
              >
                <option value="">不固定（按负载自动选择）</option>
                {sortedNodes.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.name || n.id} ({n.state})
                  </option>
                ))}
              </select>
            </div>
          </div>
        </section>
      )}

      {/* Capability profile cards */}
      {capabilities.length === 0 ? (
        <div className="rounded-card border border-dashed border-line bg-surface/50 px-5 py-10 text-center">
          <Cpu className="mx-auto mb-2 size-5 text-ink-3" />
          <p className="text-[13px] font-medium text-ink">尚未配置能力画像</p>
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
          {capabilities.map((cp) => (
            <button
              key={cp.id}
              type="button"
              onClick={() => openEdit(cp)}
              className="flex flex-col gap-2.5 rounded-card border border-line bg-surface p-4 text-left transition-colors hover:border-line-strong hover:bg-hover/40"
            >
              <div className="flex items-start justify-between gap-2">
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="truncate text-[14px] font-semibold text-ink">{cp.name}</span>
                    <span className="font-mono text-[11px] text-ink-3">{cp.id}</span>
                  </div>
                  <div className="mt-0.5 font-mono text-[11.5px] text-ink-2">
                    {cp.harness_instance_id}
                    {cp.model ? ` / ${cp.model}` : " / 节点默认模型"}
                    {cp.reasoning_effort ? ` · ${cp.reasoning_effort}` : ""}
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  {cp.is_default && <ValuePill tone="accent">默认</ValuePill>}
                  {!cp.enabled && <ValuePill tone="neutral">停用</ValuePill>}
                </div>
              </div>

              {cp.when_to_use && (
                <p className="line-clamp-2 text-[12px] leading-relaxed text-ink-3">{cp.when_to_use}</p>
              )}

              <div className="flex flex-wrap items-center gap-1">
                {cp.tags.map((t) => (
                  <span
                    key={t}
                    className="rounded bg-inset px-1.5 py-0.5 font-mono text-[10.5px] text-ink-2"
                  >
                    #{t}
                  </span>
                ))}
                {cp.supports_vision && <ValuePill tone="green">vision</ValuePill>}
                <ValuePill tone="neutral">
                  {cp.cost_tier}/{cp.speed_tier}
                </ValuePill>
              </div>

              <div className="flex flex-wrap items-center gap-1.5 border-t border-line pt-2 text-[11px]">
                <span className="font-mono text-[10.5px] text-ink-3">
                  可运行 {cp.online_nodes.length}/{onlineNodeCount}
                </span>
                {cp.online_nodes.length > 0 ? (
                  cp.online_nodes.map((nid) => (
                    <span
                      key={nid}
                      className="inline-flex items-center gap-1 rounded-full bg-emerald-500/10 px-2 py-0.5 font-mono text-[10.5px] text-emerald-600 dark:text-emerald-400"
                    >
                      <span className="size-1.5 rounded-full bg-emerald-500" />
                      {nid}
                    </span>
                  ))
                ) : (
                  <span className="text-ink-3">暂无可用在线节点</span>
                )}
                {cp.cooling_nodes.map((nid) => (
                  <span
                    key={nid}
                    className="inline-flex items-center gap-1 rounded-full bg-amber-500/10 px-2 py-0.5 font-mono text-[10.5px] text-amber-600 dark:text-amber-400"
                  >
                    {nid} 冷却中
                  </span>
                ))}
              </div>
            </button>
          ))}
        </div>
      )}

      {/* Collapsible joint-schedule dry-run simulator */}
      <section className="rounded-card border border-line bg-surface">
        <button
          type="button"
          onClick={() => setSimOpen((v) => !v)}
          className="flex w-full items-center justify-between gap-2 px-4 py-3 text-left"
        >
          <div className="flex items-center gap-2">
            {simOpen ? <ChevronDown className="size-4 text-ink-3" /> : <ChevronRight className="size-4 text-ink-3" />}
            <span className="text-[13px] font-semibold text-ink">联合调度演练器（Dry-Run）</span>
          </div>
          <span className="text-[11px] text-ink-3">不创建真实回合，查看 Filter/Score 打分轨迹</span>
        </button>

        {simOpen && (
          <div className="space-y-3 border-t border-line px-4 py-3.5">
            <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
              <span>模拟提示词（用于测试唯一节点名直达快路径）</span>
              <input
                type="text"
                value={simPrompt}
                onChange={(e) => setSimPrompt(e.target.value)}
                placeholder="例如：在 build-box 上查看磁盘和最近构建日志"
                className="ade-input text-[12px]"
              />
            </label>
            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <span>指定能力画像</span>
                <select
                  value={simCapId}
                  onChange={(e) => setSimCapId(e.target.value)}
                  className="ade-input text-[12px]"
                >
                  <option value="">自动匹配</option>
                  {capabilities.map((cp) => (
                    <option key={cp.id} value={cp.id}>
                      {cp.name} ({cp.id})
                    </option>
                  ))}
                </select>
              </label>
              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <span>偏好标签（逗号分隔）</span>
                <input
                  type="text"
                  value={simTags}
                  onChange={(e) => setSimTags(e.target.value)}
                  placeholder="coding, review"
                  className="ade-input font-mono text-[12px]"
                />
              </label>
              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <span>偏好节点</span>
                <select
                  value={simPreferredNode}
                  onChange={(e) => setSimPreferredNode(e.target.value)}
                  className="ade-input text-[12px]"
                >
                  <option value="">未指定</option>
                  {sortedNodes.map((n) => (
                    <option key={n.id} value={n.id}>
                      {n.name || n.id}
                    </option>
                  ))}
                </select>
              </label>
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-4 text-[12px] text-ink-2">
                <label className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={simAttachments}
                    onChange={(e) => setSimAttachments(e.target.checked)}
                  />
                  <span>含附件输入</span>
                </label>
                <label className="inline-flex items-center gap-1.5">
                  <input
                    type="checkbox"
                    checked={simVision}
                    onChange={(e) => setSimVision(e.target.checked)}
                  />
                  <span>需视觉能力</span>
                </label>
              </div>
              <Button variant="primary" size="sm" onClick={() => void handleSimulate()} disabled={simRunning}>
                <Play className="size-3.5" />
                {simRunning ? "计算中…" : "运行演练"}
              </Button>
            </div>

            {simResult && (
              <div className="space-y-2 rounded-lg border border-line bg-page/70 p-3 text-[12px]">
                {simResult.chosen_node_id ? (
                  <div className="flex flex-wrap items-center gap-2">
                    <ValuePill tone="green">命中</ValuePill>
                    <span className="font-mono font-medium text-ink">
                      {simResult.chosen_node_id} · {simResult.capability_id} ({simResult.harness_instance_id}
                      {simResult.model ? ` / ${simResult.model}` : ""})
                    </span>
                    {simResult.used_fallback && (
                      <ValuePill tone="orange">已降级: {simResult.fallback_reason || "fallback"}</ValuePill>
                    )}
                  </div>
                ) : (
                  <div className="flex flex-wrap items-center gap-2 text-red-500">
                    <ValuePill tone="red">无可用候选</ValuePill>
                    <span>{simResult.fallback_reason || "所有节点/画像均被过滤"}</span>
                  </div>
                )}
                {simResult.decisions.length > 0 && (
                  <div className="max-h-56 divide-y divide-line overflow-y-auto rounded border border-line bg-surface font-mono text-[11px]">
                    {simResult.decisions.map((d, idx) => (
                      <div
                        key={`${d.node_id}-${d.capability_id}-${idx}`}
                        className="flex flex-wrap items-center justify-between gap-2 px-2.5 py-1.5"
                      >
                        <span className="text-ink">
                          {d.node_id} × {d.capability_id} ({d.harness_instance_id})
                        </span>
                        {d.eligible ? (
                          <span className="text-emerald-600 dark:text-emerald-400">
                            score {typeof d.score === "number" ? d.score.toFixed(1) : "0.0"}
                          </span>
                        ) : (
                          <span className="text-ink-3">{d.reason || "filtered"}</span>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </section>

      {/* Create / Edit modal */}
      {modalOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4 backdrop-blur-[1px]"
          onClick={() => !saving && setModalOpen(false)}
        >
          <div
            className="flex max-h-[90vh] w-full max-w-lg flex-col rounded-card border border-line bg-surface shadow-xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-2 border-b border-line px-5 py-3.5">
              <h3 className="text-[15px] font-semibold text-ink">
                {creating ? "新建能力画像" : `编辑能力画像 · ${name || capId}`}
              </h3>
              <button
                type="button"
                onClick={() => !saving && setModalOpen(false)}
                className="rounded-md p-1.5 text-ink-3 hover:bg-hover hover:text-ink"
                aria-label="关闭"
              >
                <X className="size-4" />
              </button>
            </div>
            <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-5 py-4">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>画像 ID</span>
                  <input
                    type="text"
                    value={capId}
                    disabled={!creating}
                    onChange={(e) => setCapId(e.target.value)}
                    placeholder="如：fast-triage"
                    className="ade-input font-mono text-[12px]"
                  />
                </label>
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>展示名称</span>
                  <input
                    type="text"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="如：快速排查"
                    className="ade-input text-[12px]"
                  />
                </label>
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>Harness</span>
                  <select
                    aria-label="选择 Harness"
                    value={customHarnessMode ? CUSTOM_SENTINEL : harnessId}
                    onChange={(e) => handleHarnessSelect(e.target.value)}
                    className="ade-input font-mono text-[12px]"
                  >
                    {harnessCatalog.map((entry) => (
                      <option key={entry.id} value={entry.id}>
                        {entry.id} ({entry.onlineCount}/{onlineNodeCount} 在线)
                      </option>
                    ))}
                    <option value={CUSTOM_SENTINEL}>手动输入其他 Harness…</option>
                  </select>
                  {customHarnessMode && (
                    <input
                      type="text"
                      value={harnessId}
                      onChange={(e) => setHarnessId(e.target.value)}
                      placeholder="输入自定义 Harness ID"
                      className="ade-input mt-1 font-mono text-[12px]"
                    />
                  )}
                </label>

                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>推理强度</span>
                  <select
                    aria-label="选择推理强度"
                    value={effort}
                    onChange={(e) => setEffort(e.target.value)}
                    className="ade-input text-[12px]"
                  >
                    <option value="">默认</option>
                    {availableEfforts.map((lv) => (
                      <option key={lv} value={lv}>
                        {lv}
                      </option>
                    ))}
                  </select>
                  {modelIncludesEffort && (
                    <span className="text-[10.5px] text-ink-3">所选模型名已包含推理档位</span>
                  )}
                </label>
              </div>

              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <div className="flex items-center justify-between gap-2">
                  <span>模型（从在线节点实时发现）</span>
                  <span className="font-mono text-[10.5px] text-ink-3">
                    {availableModels.length} 个候选
                  </span>
                </div>
                <select
                  aria-label="选择模型"
                  value={customModelMode ? CUSTOM_SENTINEL : model}
                  onChange={(e) => handleModelSelect(e.target.value)}
                  className="ade-input font-mono text-[12px]"
                >
                  <option value="">
                    跟随节点默认{selectedHarnessEntry?.defaultModel ? ` (${selectedHarnessEntry.defaultModel})` : ""}
                  </option>
                  {availableModels.map((m) => (
                    <option key={m} value={m}>
                      {m} ({modelOnlineCount.get(m) ?? 0}/{onlineNodeCount} 在线)
                    </option>
                  ))}
                  <option value={CUSTOM_SENTINEL}>手动输入其他模型…</option>
                </select>
                {customModelMode && (
                  <input
                    type="text"
                    value={model}
                    onChange={(e) => setModel(e.target.value)}
                    placeholder="输入模型名称（留空则跟随节点默认）"
                    className="ade-input mt-1 font-mono text-[12px]"
                  />
                )}
              </label>

              {/* Live node compatibility preview */}
              <div className="space-y-1.5 rounded-lg border border-line bg-page/70 px-3 py-2.5">
                <div className="flex items-center justify-between gap-2 text-[11px]">
                  <span className="font-medium text-ink">当前可运行节点感知</span>
                  <span
                    className={`font-mono ${
                      modalEligibleCount > 0
                        ? "text-emerald-600 dark:text-emerald-400"
                        : "text-amber-600 dark:text-amber-400"
                    }`}
                  >
                    {modalEligibleCount}/{onlineNodeCount} 在线支持
                  </span>
                </div>
                {modalNodeMatches.length === 0 ? (
                  <p className="text-[11px] text-ink-3">暂无已注册节点。</p>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {modalNodeMatches.map((item) =>
                      item.supported ? (
                        <span
                          key={item.nodeId}
                          className="inline-flex items-center gap-1 rounded-full bg-emerald-500/10 px-2 py-0.5 font-mono text-[10.5px] text-emerald-600 dark:text-emerald-400"
                        >
                          <span className="size-1.5 rounded-full bg-emerald-500" />
                          {item.nodeId}
                        </span>
                      ) : (
                        <span
                          key={item.nodeId}
                          title={item.reason}
                          className="inline-flex items-center gap-1 rounded-full bg-inset px-2 py-0.5 font-mono text-[10.5px] text-ink-3"
                        >
                          {item.nodeId} · {item.reason}
                        </span>
                      ),
                    )}
                  </div>
                )}
              </div>

              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <span>能力标签（逗号分隔）</span>
                <input
                  type="text"
                  value={tagsText}
                  onChange={(e) => setTagsText(e.target.value)}
                  placeholder="coding, refactor, debug"
                  className="ade-input font-mono text-[12px]"
                />
              </label>
              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <span>适用场景（when_to_use，供 Alex 规划步骤时阅读）</span>
                <textarea
                  rows={2}
                  value={whenToUse}
                  onChange={(e) => setWhenToUse(e.target.value)}
                  placeholder="描述该组合最擅长的任务类型"
                  className="ade-input text-[12px]"
                />
              </label>
              <div className="grid grid-cols-3 gap-3">
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>成本档</span>
                  <select value={costTier} onChange={(e) => setCostTier(e.target.value)} className="ade-input text-[12px]">
                    <option value="low">low</option>
                    <option value="medium">medium</option>
                    <option value="high">high</option>
                  </select>
                </label>
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>速度档</span>
                  <select value={speedTier} onChange={(e) => setSpeedTier(e.target.value)} className="ade-input text-[12px]">
                    <option value="fast">fast</option>
                    <option value="medium">medium</option>
                    <option value="slow">slow</option>
                  </select>
                </label>
                <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                  <span>优先级</span>
                  <input
                    type="number"
                    value={priority}
                    onChange={(e) => setPriority(e.target.value)}
                    className="ade-input font-mono text-[12px]"
                  />
                </label>
              </div>
              <label className="flex flex-col gap-1 text-[11.5px] text-ink-2">
                <span>降级链 Fallback IDs（逗号分隔）</span>
                <input
                  type="text"
                  value={fallbacksText}
                  onChange={(e) => setFallbacksText(e.target.value)}
                  placeholder="strict-review, general-multimodal"
                  className="ade-input font-mono text-[12px]"
                />
              </label>
              <div className="flex flex-wrap items-center gap-4 pt-1 text-[12px] text-ink-2">
                <label className="inline-flex items-center gap-1.5">
                  <input type="checkbox" checked={supportsVision} onChange={(e) => setSupportsVision(e.target.checked)} />
                  <span>支持视觉输入</span>
                </label>
                <label className="inline-flex items-center gap-1.5">
                  <input type="checkbox" checked={isDefault} onChange={(e) => setIsDefault(e.target.checked)} />
                  <span>设为默认画像</span>
                </label>
                <label className="inline-flex items-center gap-1.5">
                  <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
                  <span>启用</span>
                </label>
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
                <Button variant="secondary" size="sm" onClick={() => setModalOpen(false)} disabled={saving}>
                  取消
                </Button>
                <Button variant="primary" size="sm" onClick={() => void handleSave()} disabled={saving}>
                  <Save className="size-3.5" />
                  {saving ? "保存中…" : "保存画像"}
                </Button>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
