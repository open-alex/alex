import { useEffect, useMemo, useState } from "react";
import {
  ArrowDown,
  ArrowUp,
  Check,
  ChevronDown,
  ChevronRight,
  Plus,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";
import type {
  CapabilityCandidateDTO,
  CapabilityProfileDTO,
  ModelCatalogResponse,
  NodeDTO,
} from "../../api/client";
import { Button } from "../beautifui/Button";
import { SelectPopover, type SelectOption } from "../beautifui/SelectPopover";
import { ToggleSwitch } from "../beautifui/ToggleSwitch";
import {
  candidateActiveNodes,
  computeRoleCoverage,
  discoverHarnesses,
  discoverHarnessModels,
  EFFORT_OPTIONS,
  effortLabel,
  effectiveCandidatesOfRole,
  harnessLabel,
  isOnlineNode,
  nodeCompat,
  TIER_OPTIONS,
  type CapabilityTierId,
} from "./capabilityModelUtils";

const CUSTOM_MODEL_SENTINEL = "__custom_model__";
const DEFAULT_MODEL_SENTINEL = "__node_default__";

export interface RoleDraft {
  id: string;
  name: string;
  when_to_use: string;
  tier: string;
  is_default: boolean;
  enabled: boolean;
  follow_capability_id: string;
  candidates: CapabilityCandidateDTO[];
  supports_vision: boolean;
  cost_tier: string;
  speed_tier: string;
  tags: string[];
  priority: number;
}

interface RoleEditorSheetProps {
  isNew: boolean;
  initialDraft: RoleDraft;
  allRoles: CapabilityProfileDTO[];
  nodes: NodeDTO[];
  catalog: ModelCatalogResponse | null;
  saving: boolean;
  onPrefillByTier: (tier: CapabilityTierId) => Promise<CapabilityCandidateDTO[]>;
  onSave: (draft: RoleDraft) => Promise<void>;
  onDelete?: (id: string, name: string) => Promise<void>;
  onClose: () => void;
}

export function RoleEditorSheet({
  isNew,
  initialDraft,
  allRoles,
  nodes,
  catalog,
  saving,
  onPrefillByTier,
  onSave,
  onDelete,
  onClose,
}: RoleEditorSheetProps) {
  const [draft, setDraft] = useState<RoleDraft>(initialDraft);
  const [expandedIdx, setExpandedIdx] = useState<number>(0);
  const [customModelIdx, setCustomModelIdx] = useState<Record<number, boolean>>({});
  const [prefilling, setPrefilling] = useState(false);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const onlineNodes = useMemo(() => nodes.filter(isOnlineNode), [nodes]);
  const harnessList = useMemo(() => discoverHarnesses(nodes), [nodes]);

  const otherIndependentRoles = useMemo(
    () => allRoles.filter((r) => r.id !== draft.id && !r.follow_capability_id && r.enabled),
    [allRoles, draft.id],
  );

  const isFollow = Boolean(draft.follow_capability_id);
  const followTarget = useMemo(
    () => otherIndependentRoles.find((r) => r.id === draft.follow_capability_id) ?? null,
    [otherIndependentRoles, draft.follow_capability_id],
  );

  const effectiveCandidates = useMemo(() => {
    if (isFollow && followTarget) {
      return effectiveCandidatesOfRole(followTarget, allRoles);
    }
    return draft.candidates;
  }, [isFollow, followTarget, allRoles, draft.candidates]);

  const coverage = useMemo(
    () => computeRoleCoverage(effectiveCandidates, nodes),
    [effectiveCandidates, nodes],
  );

  const updateCandidate = (idx: number, patch: Partial<CapabilityCandidateDTO>) => {
    setDraft((prev) => ({
      ...prev,
      candidates: prev.candidates.map((c, i) => (i === idx ? { ...c, ...patch } : c)),
    }));
  };

  const moveCandidate = (idx: number, dir: -1 | 1) => {
    const to = idx + dir;
    setDraft((prev) => {
      if (to < 0 || to >= prev.candidates.length) return prev;
      const next = [...prev.candidates];
      const [item] = next.splice(idx, 1);
      next.splice(to, 0, item);
      return { ...prev, candidates: next };
    });
    if (expandedIdx === idx) setExpandedIdx(to);
    else if (expandedIdx === to) setExpandedIdx(idx);
  };

  const removeCandidate = (idx: number) => {
    setDraft((prev) => ({
      ...prev,
      candidates: prev.candidates.filter((_, i) => i !== idx),
    }));
    setExpandedIdx((cur) => (cur === idx ? 0 : cur > idx ? cur - 1 : cur));
  };

  const addCandidate = () => {
    const defaultHarness = harnessList[0]?.id || "claude-code";
    const models = discoverHarnessModels(nodes, defaultHarness, catalog);
    const nextCand: CapabilityCandidateDTO = {
      harness_instance_id: defaultHarness,
      model: models[0]?.model || "",
      reasoning_effort: "high",
      allowed_node_ids: [],
    };
    const nextIdx = draft.candidates.length;
    setDraft((prev) => ({
      ...prev,
      follow_capability_id: "",
      candidates: [...prev.candidates, nextCand],
    }));
    setExpandedIdx(nextIdx);
  };

  const handlePrefillTier = async () => {
    setPrefilling(true);
    try {
      const tier = (draft.tier || "workhorse") as CapabilityTierId;
      const cands = await onPrefillByTier(tier);
      if (cands.length > 0) {
        setDraft((prev) => ({
          ...prev,
          follow_capability_id: "",
          candidates: cands,
          cost_tier: tier === "frontier" ? "high" : tier === "fast_worker" ? "low" : "medium",
          speed_tier: tier === "frontier" ? "medium" : "fast",
        }));
        setExpandedIdx(0);
      }
    } finally {
      setPrefilling(false);
    }
  };

  const toggleNodeBinding = (candIdx: number, nodeId: string) => {
    const cand = draft.candidates[candIdx];
    if (!cand) return;
    const compatIds = onlineNodes
      .filter((n) => nodeCompat(n, cand.harness_instance_id, cand.model).ok)
      .map((n) => n.id);
    if (!compatIds.includes(nodeId)) return;

    const cur = cand.allowed_node_ids || [];
    if (cur.length === 0) {
      // Transition smoothly from "auto all compatible" to explicit subset with this node unchecked
      updateCandidate(candIdx, { allowed_node_ids: compatIds.filter((id) => id !== nodeId) });
      return;
    }
    if (cur.includes(nodeId)) {
      updateCandidate(candIdx, { allowed_node_ids: cur.filter((id) => id !== nodeId) });
    } else {
      updateCandidate(candIdx, { allowed_node_ids: [...cur, nodeId] });
    }
  };

  const moveNodePriority = (candIdx: number, nodeId: string, dir: -1 | 1) => {
    const cand = draft.candidates[candIdx];
    if (!cand) return;
    const cur = [...(cand.allowed_node_ids || [])];
    const idx = cur.indexOf(nodeId);
    const to = idx + dir;
    if (idx < 0 || to < 0 || to >= cur.length) return;
    const [item] = cur.splice(idx, 1);
    cur.splice(to, 0, item);
    updateCandidate(candIdx, { allowed_node_ids: cur });
  };

  const tierSelectOptions: SelectOption[] = TIER_OPTIONS.map((t) => ({
    value: t.id,
    label: t.label,
    subtitle: t.desc,
  }));

  const followOptions: SelectOption[] = otherIndependentRoles.map((r) => ({
    value: r.id,
    label: r.name,
    subtitle: r.when_to_use || r.id,
  }));

  const canSave =
    draft.name.trim().length > 0 &&
    (isFollow ? Boolean(draft.follow_capability_id) : draft.candidates.length > 0);

  return (
    <div
      className="fixed inset-0 z-50 flex justify-end bg-black/55 backdrop-blur-[2px]"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <aside
        role="dialog"
        aria-label={isNew ? "新建自定义分工" : `编辑分工 ${draft.name}`}
        className="flex h-full w-[min(95vw,540px)] flex-col border-l border-line-strong bg-surface shadow-2xl"
      >
        {/* Header */}
        <div className="flex items-start justify-between gap-3 border-b border-line px-5 py-4">
          <div className="min-w-0">
            <h2 className="truncate text-[16px] font-semibold text-ink">
              {isNew ? "新建自定义分工" : `编辑分工 · ${draft.name || "未命名"}`}
            </h2>
            <p className="mt-0.5 text-[12px] text-ink-3">
              先选执行器与模型，系统自动识别可运行机器并支持多选与优先排序。
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="关闭抽屉"
            className="flex size-7 shrink-0 items-center justify-center rounded-[7px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
          >
            <X className="size-4" />
          </button>
        </div>

        {/* Body */}
        <div className="flex-1 space-y-4 overflow-y-auto px-5 py-4">
          {/* Role name */}
          <div className="space-y-1.5">
            <label className="block text-[11.5px] font-semibold text-ink-2">分工名称</label>
            <input
              type="text"
              value={draft.name}
              onChange={(e) => setDraft((p) => ({ ...p, name: e.target.value }))}
              placeholder="例如：日常主力、深度调研、架构规划、内容润色、运维只读巡检…"
              className="w-full rounded-[8px] border border-line-strong bg-inset px-3 py-2 text-[13px] text-ink outline-none transition-colors focus:border-accent focus:bg-surface"
            />
          </div>

          {/* When to use */}
          <div className="space-y-1.5">
            <label className="block text-[11.5px] font-semibold text-ink-2">
              何时选用（Alex L0 路由依据）
            </label>
            <textarea
              rows={2}
              value={draft.when_to_use}
              onChange={(e) => setDraft((p) => ({ ...p, when_to_use: e.target.value }))}
              placeholder="用一句话说明什么任务派给这个分工，尽量与其他分工职责正交。"
              className="w-full resize-y rounded-[8px] border border-line-strong bg-inset px-3 py-2 text-[13px] text-ink outline-none transition-colors focus:border-accent focus:bg-surface"
            />
          </div>

          {/* Tier hint + Default fallback */}
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div className="space-y-1.5">
              <div className="flex items-center justify-between gap-2">
                <span className="text-[11.5px] font-semibold text-ink-2">推荐档位</span>
                <button
                  type="button"
                  disabled={prefilling}
                  onClick={() => void handlePrefillTier()}
                  className="inline-flex items-center gap-1 rounded-[6px] border border-line-strong bg-inset px-2 py-0.5 text-[11px] font-medium text-ink-2 transition-colors hover:bg-hover hover:text-ink disabled:opacity-50"
                >
                  <Sparkles className="size-3 text-accent" />
                  {prefilling ? "匹配中…" : "按档位填模型"}
                </button>
              </div>
              <SelectPopover
                value={draft.tier || "workhorse"}
                options={tierSelectOptions}
                onChange={(v) => setDraft((p) => ({ ...p, tier: v }))}
                ariaLabel="选择推荐档位"
              />
            </div>

            <div className="flex flex-col justify-end gap-2">
              <ToggleSwitch
                checked={draft.is_default}
                disabled={draft.is_default}
                label={draft.is_default ? "当前默认兜底" : "设为默认兜底"}
                description="未命中特定分工时自动落到这里"
                onChange={(next) =>
                  setDraft((p) => ({
                    ...p,
                    is_default: next,
                    follow_capability_id: next ? "" : p.follow_capability_id,
                    enabled: next ? true : p.enabled,
                  }))
                }
              />
            </div>
          </div>

          {!isNew && !draft.is_default && (
            <ToggleSwitch
              checked={draft.enabled}
              label="启用此分工"
              description="停用后保留配置，但不参与自动派工"
              onChange={(next) => setDraft((p) => ({ ...p, enabled: next }))}
            />
          )}

          <div className="h-px bg-line" />

          {/* Own model chain vs Follow another role */}
          {otherIndependentRoles.length > 0 && !draft.is_default && (
            <div className="grid grid-cols-2 gap-1 rounded-[9px] border border-line bg-inset p-1">
              <button
                type="button"
                onClick={() => {
                  setDraft((p) => ({
                    ...p,
                    follow_capability_id: "",
                    candidates:
                      p.candidates.length > 0
                        ? p.candidates
                        : [
                            {
                              harness_instance_id: harnessList[0]?.id || "claude-code",
                              model: "",
                              reasoning_effort: "high",
                              allowed_node_ids: [],
                            },
                          ],
                  }));
                  setExpandedIdx(0);
                }}
                className={`rounded-[7px] py-1.5 text-[12px] font-medium transition-colors ${
                  !isFollow ? "bg-surface text-ink shadow-xs" : "text-ink-3 hover:text-ink"
                }`}
              >
                独立配置模型链
              </button>
              <button
                type="button"
                onClick={() => {
                  const target = otherIndependentRoles.find((r) => r.is_default) || otherIndependentRoles[0];
                  setDraft((p) => ({ ...p, follow_capability_id: target?.id || "" }));
                }}
                className={`rounded-[7px] py-1.5 text-[12px] font-medium transition-colors ${
                  isFollow ? "bg-surface text-ink shadow-xs" : "text-ink-3 hover:text-ink"
                }`}
              >
                跟随其他分工
              </button>
            </div>
          )}

          {isFollow ? (
            <div className="space-y-3">
              <div className="space-y-1.5">
                <span className="block text-[11.5px] font-semibold text-ink-2">跟随目标分工</span>
                <SelectPopover
                  value={draft.follow_capability_id}
                  options={followOptions}
                  onChange={(v) => setDraft((p) => ({ ...p, follow_capability_id: v }))}
                  ariaLabel="选择跟随的分工"
                />
              </div>
              <div className="rounded-[10px] border border-green/30 bg-green/10 p-3 text-[12px] text-ink">
                <div>
                  保存后自动复用「<strong>{followTarget?.name || draft.follow_capability_id}</strong>」的模型链与机器范围。
                </div>
                {effectiveCandidates.length > 0 && (
                  <div className="mt-2 flex flex-wrap gap-1.5">
                    {effectiveCandidates.map((c, idx) => (
                      <span
                        key={`${c.harness_instance_id}-${c.model || "def"}-${idx}`}
                        className="inline-flex items-center gap-1 rounded-full border border-line bg-surface/80 px-2 py-0.5 text-[11px] text-ink-2"
                      >
                        {idx === 0 ? "主选" : `接替 ${idx}`} · {harnessLabel(c.harness_instance_id)} ·{" "}
                        <span className="font-mono">{c.model || "节点默认"}</span>
                      </span>
                    ))}
                  </div>
                )}
              </div>
            </div>
          ) : (
            <>
              {/* Live aggregated coverage box */}
              <div
                className={`rounded-[10px] border p-3 text-[12px] ${
                  draft.candidates.length === 0
                    ? "border-line bg-inset text-ink-2"
                    : coverage.total === 0
                      ? "border-line bg-inset text-ink-2"
                      : coverage.missing.length === 0
                        ? "border-green/30 bg-green/10 text-ink"
                        : "border-orange/35 bg-orange/10 text-ink"
                }`}
              >
                <div className="font-medium">
                  {draft.candidates.length === 0
                    ? "请至少添加 1 个执行模型（或点击上方「按档位填模型」）"
                    : coverage.total === 0
                      ? "当前暂无在线机器，模型配置将在节点上线后自动生效"
                      : coverage.missing.length === 0
                        ? `整条模型链已覆盖全部 ${coverage.total}/${coverage.total} 台在线机器`
                        : `当前覆盖 ${coverage.covered.length}/${coverage.total} 台机器，${coverage.missing.map((n) => n.id).join("、")} 暂无可用模型`}
                </div>
                {draft.candidates.length > 0 && onlineNodes.length > 0 && (
                  <div className="mt-2 flex flex-wrap gap-1.5">
                    {onlineNodes.map((n) => {
                      const hit = coverage.byNodeId.get(n.id);
                      return hit ? (
                        <span
                          key={n.id}
                          className="inline-flex items-center gap-1.5 rounded-full border border-green/30 bg-green/10 px-2 py-0.5 text-[11px] text-green"
                        >
                          <span className="size-1.5 rounded-full bg-green" />
                          {n.id} → <span className="font-mono">{hit.candidate.model || "默认"}</span>
                        </span>
                      ) : (
                        <span
                          key={n.id}
                          className="inline-flex items-center gap-1.5 rounded-full border border-orange/35 bg-orange/10 px-2 py-0.5 text-[11px] text-orange"
                        >
                          <span className="size-1.5 rounded-full bg-orange" />
                          {n.id} 未覆盖
                        </span>
                      );
                    })}
                  </div>
                )}
              </div>

              {/* Ordered candidate chain */}
              <div className="space-y-2.5">
                <div className="text-[11.5px] font-semibold text-ink-2">
                  执行顺位（主选在某机器缺失或额度冷却时自动跳下一顺位）
                </div>

                {draft.candidates.map((cand, idx) => {
                  const isOpen = expandedIdx === idx;
                  const activeNodes = candidateActiveNodes(cand, nodes);
                  const compatNodes = onlineNodes.filter(
                    (n) => nodeCompat(n, cand.harness_instance_id, cand.model).ok,
                  );
                  const incompatNodes = onlineNodes.filter(
                    (n) => !nodeCompat(n, cand.harness_instance_id, cand.model).ok,
                  );
                  const isAutoNodes = (cand.allowed_node_ids || []).length === 0;
                  const orderedCompat = isAutoNodes
                    ? compatNodes
                    : [
                        ...(cand.allowed_node_ids || [])
                          .map((id) => compatNodes.find((n) => n.id === id))
                          .filter((n): n is NodeDTO => Boolean(n)),
                        ...compatNodes.filter((n) => !(cand.allowed_node_ids || []).includes(n.id)),
                      ];

                  const harnessOptions: SelectOption[] = harnessList.map((h) => ({
                    value: h.id,
                    label: h.label,
                    subtitle: `${h.onlineCount}/${onlineNodes.length} 台在线机器可用`,
                    dot: h.onlineCount > 0 ? "ok" : "off",
                  }));

                  const discoveredModels = discoverHarnessModels(nodes, cand.harness_instance_id, catalog);
                  const currentModel = (cand.model || "").trim();
                  const modelInDiscovered =
                    !currentModel || discoveredModels.some((m) => m.model === currentModel);
                  const showManualInput = Boolean(customModelIdx[idx]) || !modelInDiscovered;

                  const modelOptions: SelectOption[] = [
                    {
                      value: DEFAULT_MODEL_SENTINEL,
                      label: "跟随节点默认模型",
                      subtitle: "由目标机器当前 CLI 默认配置决定",
                    },
                    ...discoveredModels.map((m) => {
                      const statsTxt =
                        m.runs30d > 0
                          ? `近30天 ${m.runs30d} 次 (${Math.round((m.successRate ?? 0) * 100)}%)`
                          : "";
                      const subParts = [
                        m.intel?.recommended_when_to_use || m.intel?.description || "",
                        statsTxt,
                        `可用：${m.nodeIds.join("、")}`,
                      ].filter(Boolean);
                      return {
                        value: m.model,
                        label: m.model,
                        mono: true,
                        subtitle: subParts.join(" · "),
                        keywords: `${m.model} ${m.intel?.display_name || ""} ${m.nodeIds.join(" ")}`,
                        right: (
                          <span
                            className={`rounded-full px-1.5 py-0.5 text-[10.5px] font-medium ${
                              m.nodeIds.length === onlineNodes.length && onlineNodes.length > 0
                                ? "bg-green/12 text-green"
                                : "bg-accent/12 text-accent"
                            }`}
                          >
                            {m.nodeIds.length}/{onlineNodes.length} 台
                          </span>
                        ),
                      };
                    }),
                    {
                      value: CUSTOM_MODEL_SENTINEL,
                      label: "手动输入其他模型名…",
                      subtitle: "适用于尚未同步的新模型或自定义网关标识",
                    },
                  ];

                  return (
                    <div
                      key={`${cand.harness_instance_id}-${idx}`}
                      className={`rounded-[11px] border bg-inset/45 transition-colors ${
                        isOpen ? "border-line-strong" : "border-line"
                      }`}
                    >
                      {/* Candidate header */}
                      <div className="flex items-center gap-2 px-3 py-2.5">
                        <span
                          className={`shrink-0 rounded-[6px] px-1.5 py-0.5 text-[11px] font-semibold ${
                            idx === 0 ? "bg-accent/15 text-accent" : "bg-inset text-ink-3"
                          }`}
                        >
                          {idx === 0 ? "主选" : `接替 ${idx}`}
                        </span>
                        <button
                          type="button"
                          onClick={() => setExpandedIdx(isOpen ? -1 : idx)}
                          className="min-w-0 flex-1 text-left"
                        >
                          <div className="flex flex-wrap items-center gap-1.5 text-[12.5px] font-medium text-ink">
                            <span>{harnessLabel(cand.harness_instance_id)}</span>
                            <span className="text-ink-3">·</span>
                            <span className="truncate font-mono">{cand.model || "节点默认"}</span>
                            <span className="rounded-full border border-line bg-surface px-1.5 py-0 text-[10.5px] text-ink-2">
                              {effortLabel(cand.reasoning_effort)}
                            </span>
                          </div>
                          <div className="mt-0.5 truncate text-[11px] text-ink-3">
                            {activeNodes.length === 0 && onlineNodes.length > 0 ? (
                              <span className="text-red">当前无可用在线机器（请更换模型或勾选兼容机器）</span>
                            ) : isAutoNodes ? (
                              `自动覆盖全部兼容机器（${activeNodes.length} 台${activeNodes.length > 0 ? `：${activeNodes.map((n) => n.id).join("、")}` : ""}）`
                            ) : (
                              `限定 ${activeNodes.length} 台：${activeNodes.map((n, i) => `#${i + 1} ${n.id}`).join(" → ")}`
                            )}
                          </div>
                        </button>
                        <div className="flex shrink-0 items-center gap-0.5">
                          <button
                            type="button"
                            disabled={idx === 0}
                            onClick={() => moveCandidate(idx, -1)}
                            title="上移顺位"
                            className="flex size-6 items-center justify-center rounded-[6px] text-ink-3 hover:bg-hover hover:text-ink disabled:opacity-35"
                          >
                            <ArrowUp className="size-3.5" />
                          </button>
                          <button
                            type="button"
                            disabled={idx === draft.candidates.length - 1}
                            onClick={() => moveCandidate(idx, 1)}
                            title="下移顺位"
                            className="flex size-6 items-center justify-center rounded-[6px] text-ink-3 hover:bg-hover hover:text-ink disabled:opacity-35"
                          >
                            <ArrowDown className="size-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => removeCandidate(idx)}
                            title="移除此候选"
                            className="flex size-6 items-center justify-center rounded-[6px] text-ink-3 hover:bg-red/10 hover:text-red"
                          >
                            <X className="size-3.5" />
                          </button>
                          <button
                            type="button"
                            onClick={() => setExpandedIdx(isOpen ? -1 : idx)}
                            title={isOpen ? "收起" : "展开"}
                            className="flex size-6 items-center justify-center rounded-[6px] text-ink-3 hover:bg-hover hover:text-ink"
                          >
                            {isOpen ? (
                              <ChevronDown className="size-3.5" />
                            ) : (
                              <ChevronRight className="size-3.5" />
                            )}
                          </button>
                        </div>
                      </div>

                      {/* Candidate expanded body */}
                      {isOpen && (
                        <div className="space-y-3 border-t border-line px-3 py-3">
                          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                            <div className="space-y-1">
                              <span className="block text-[11px] font-semibold text-ink-2">
                                1. 执行器 (Harness)
                              </span>
                              <SelectPopover
                                value={cand.harness_instance_id}
                                options={harnessOptions}
                                onChange={(nextH) => {
                                  const nextModels = discoverHarnessModels(nodes, nextH, catalog);
                                  updateCandidate(idx, {
                                    harness_instance_id: nextH,
                                    model: nextModels[0]?.model || "",
                                    allowed_node_ids: [],
                                  });
                                  setCustomModelIdx((p) => ({ ...p, [idx]: false }));
                                }}
                                ariaLabel="选择执行器"
                              />
                            </div>

                            <div className="space-y-1">
                              <div className="flex items-center justify-between text-[11px]">
                                <span className="font-semibold text-ink-2">2. 模型（实测目录）</span>
                                <span className="text-ink-3">{discoveredModels.length} 个候选</span>
                              </div>
                              <SelectPopover
                                value={
                                  showManualInput
                                    ? CUSTOM_MODEL_SENTINEL
                                    : currentModel || DEFAULT_MODEL_SENTINEL
                                }
                                options={modelOptions}
                                searchable
                                searchPlaceholder="搜索模型名或机器…"
                                align="right"
                                menuClassName="min-w-[300px]"
                                onChange={(v) => {
                                  if (v === CUSTOM_MODEL_SENTINEL) {
                                    setCustomModelIdx((p) => ({ ...p, [idx]: true }));
                                    return;
                                  }
                                  setCustomModelIdx((p) => ({ ...p, [idx]: false }));
                                  const nextModel = v === DEFAULT_MODEL_SENTINEL ? "" : v;
                                  // Auto-prune incompatible nodes when subset allowlist is active
                                  const curAllowed = cand.allowed_node_ids || [];
                                  const nextAllowed =
                                    curAllowed.length > 0
                                      ? curAllowed.filter((nid) => {
                                          const nodeObj = onlineNodes.find((n) => n.id === nid);
                                          return nodeObj
                                            ? nodeCompat(nodeObj, cand.harness_instance_id, nextModel).ok
                                            : false;
                                        })
                                      : [];
                                  updateCandidate(idx, {
                                    model: nextModel,
                                    allowed_node_ids: nextAllowed,
                                  });
                                }}
                                ariaLabel="选择模型"
                              />
                            </div>
                          </div>

                          {showManualInput && (
                            <div className="space-y-1">
                              <span className="block text-[11px] text-ink-3">手动模型标识</span>
                              <input
                                type="text"
                                value={cand.model || ""}
                                onChange={(e) => updateCandidate(idx, { model: e.target.value })}
                                placeholder="输入精确模型 ID，留空则跟随节点默认"
                                className="w-full rounded-[8px] border border-line-strong bg-surface px-2.5 py-1.5 font-mono text-[12px] text-ink outline-none focus:border-accent"
                              />
                            </div>
                          )}

                          {/* Step 3: Effort segmented pills */}
                          <div className="space-y-1">
                            <span className="block text-[11px] font-semibold text-ink-2">
                              3. 思考强度
                            </span>
                            <div className="grid grid-cols-5 gap-1 rounded-[8px] border border-line bg-inset p-0.5">
                              {EFFORT_OPTIONS.map((opt) => {
                                const active = (cand.reasoning_effort || "") === opt.id;
                                return (
                                  <button
                                    key={opt.id || "auto"}
                                    type="button"
                                    onClick={() =>
                                      updateCandidate(idx, { reasoning_effort: opt.id })
                                    }
                                    className={`rounded-[6px] py-1 text-[11.5px] font-medium transition-colors ${
                                      active
                                        ? "bg-surface text-ink shadow-xs"
                                        : "text-ink-3 hover:text-ink"
                                    }`}
                                  >
                                    {opt.label}
                                  </button>
                                );
                              })}
                            </div>
                          </div>

                          {/* Step 4: Auto-detected multi-node binding */}
                          <div className="space-y-2">
                            <span className="block text-[11px] font-semibold text-ink-2">
                              4. 可运行机器（已自动识别 {compatNodes.length}/{onlineNodes.length} 台兼容）
                            </span>
                            <div className="space-y-2 rounded-[9px] border border-line bg-surface/60 p-2.5">
                              <ToggleSwitch
                                checked={isAutoNodes}
                                label="自动覆盖全部兼容机器"
                                description="关闭后可手动多选指定机器并排优先顺序（新接入机器不会自动加入）"
                                onChange={(nextAuto) => {
                                  if (nextAuto) {
                                    updateCandidate(idx, { allowed_node_ids: [] });
                                  } else {
                                    updateCandidate(idx, {
                                      allowed_node_ids: compatNodes.map((n) => n.id),
                                    });
                                  }
                                }}
                              />

                              {onlineNodes.length === 0 ? (
                                <div className="px-1 py-1 text-[11.5px] text-ink-3">
                                  当前无在线机器。
                                </div>
                              ) : (
                                <div className="space-y-1.5">
                                  {orderedCompat.map((n) => {
                                    const info = nodeCompat(n, cand.harness_instance_id, cand.model);
                                    const pos = (cand.allowed_node_ids || []).indexOf(n.id);
                                    const isChecked = isAutoNodes || pos >= 0;
                                    return (
                                      <div
                                        key={n.id}
                                        className={`flex items-center gap-2 rounded-[8px] border px-2.5 py-2 transition-colors ${
                                          isChecked
                                            ? "border-accent/35 bg-accent/10"
                                            : "border-line bg-surface"
                                        }`}
                                      >
                                        <button
                                          type="button"
                                          onClick={() => toggleNodeBinding(idx, n.id)}
                                          aria-label={`切换绑定 ${n.id}`}
                                          className={`flex size-4 shrink-0 items-center justify-center rounded-[4px] border transition-colors ${
                                            isAutoNodes
                                              ? "border-green bg-green text-white"
                                              : isChecked
                                                ? "border-accent bg-accent text-white"
                                                : "border-line-strong bg-inset text-transparent"
                                          }`}
                                        >
                                          <Check className="size-3 stroke-[2.8]" />
                                        </button>
                                        <button
                                          type="button"
                                          onClick={() => toggleNodeBinding(idx, n.id)}
                                          className="min-w-0 flex-1 text-left"
                                        >
                                          <div className="flex flex-wrap items-center gap-1.5 text-[12px] font-medium text-ink">
                                            <span>{n.name || n.id}</span>
                                            <span className="font-mono text-[10.5px] text-ink-3">
                                              {n.id}
                                            </span>
                                            <span className="rounded-full bg-green/12 px-1.5 py-0 text-[10px] text-green">
                                              兼容
                                            </span>
                                            {!isAutoNodes && pos >= 0 && (
                                              <span className="rounded-full bg-accent/15 px-1.5 py-0 text-[10px] text-accent">
                                                优先 #{pos + 1}
                                              </span>
                                            )}
                                          </div>
                                          <div className="text-[10.5px] text-ink-3">{info.reason}</div>
                                        </button>
                                        {!isAutoNodes && pos >= 0 && (
                                          <div className="flex shrink-0 items-center gap-0.5">
                                            <button
                                              type="button"
                                              disabled={pos === 0}
                                              onClick={() => moveNodePriority(idx, n.id, -1)}
                                              title="提高此机器优先级"
                                              className="flex size-6 items-center justify-center rounded-[6px] text-ink-3 hover:bg-hover hover:text-ink disabled:opacity-35"
                                            >
                                              <ArrowUp className="size-3" />
                                            </button>
                                            <button
                                              type="button"
                                              disabled={pos === (cand.allowed_node_ids || []).length - 1}
                                              onClick={() => moveNodePriority(idx, n.id, 1)}
                                              title="降低此机器优先级"
                                              className="flex size-6 items-center justify-center rounded-[6px] text-ink-3 hover:bg-hover hover:text-ink disabled:opacity-35"
                                            >
                                              <ArrowDown className="size-3" />
                                            </button>
                                          </div>
                                        )}
                                      </div>
                                    );
                                  })}

                                  {incompatNodes.map((n) => {
                                    const info = nodeCompat(n, cand.harness_instance_id, cand.model);
                                    return (
                                      <div
                                        key={n.id}
                                        className="flex items-center gap-2 rounded-[8px] border border-dashed border-line px-2.5 py-2 opacity-55"
                                      >
                                        <span className="size-4 shrink-0 rounded-[4px] border border-line-strong bg-inset" />
                                        <div className="min-w-0 flex-1">
                                          <div className="flex flex-wrap items-center gap-1.5 text-[12px] text-ink-2">
                                            <span>{n.name || n.id}</span>
                                            <span className="font-mono text-[10.5px] text-ink-3">
                                              {n.id}
                                            </span>
                                            <span className="rounded-full border border-line px-1.5 py-0 text-[10px] text-ink-3">
                                              不可用
                                            </span>
                                          </div>
                                          <div className="text-[10.5px] text-ink-3">
                                            {info.reason}（调度时自动跳过或走下一接替模型）
                                          </div>
                                        </div>
                                      </div>
                                    );
                                  })}
                                </div>
                              )}
                            </div>
                          </div>
                        </div>
                      )}
                    </div>
                  );
                })}

                <button
                  type="button"
                  onClick={addCandidate}
                  className="flex h-9 w-full items-center justify-center gap-1.5 rounded-[9px] border border-dashed border-line-strong text-[12.5px] font-medium text-ink-2 transition-colors hover:border-accent hover:bg-hover hover:text-accent"
                >
                  <Plus className="size-3.5" />
                  添加{draft.candidates.length === 0 ? "主选" : "接替"}模型
                </button>
              </div>
            </>
          )}
        </div>

        {/* Footer */}
        <div className="flex items-center justify-between gap-2 border-t border-line px-5 py-3">
          <div>
            {!isNew && !draft.is_default && onDelete ? (
              <Button
                variant="ghost"
                size="sm"
                disabled={saving}
                onClick={() => void onDelete(draft.id, draft.name)}
                className="text-red hover:bg-red/10 hover:text-red"
              >
                <Trash2 className="mr-1 size-3.5" />
                删除分工
              </Button>
            ) : (
              <span className="text-[11.5px] text-ink-3">
                {draft.is_default ? "默认兜底分工不可删除" : ""}
              </span>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button variant="ghost" size="sm" onClick={onClose} disabled={saving}>
              取消
            </Button>
            <Button
              variant="primary"
              size="sm"
              disabled={!canSave || saving}
              onClick={() => void onSave(draft)}
            >
              {saving ? "保存中…" : isNew ? "创建分工" : "保存修改"}
            </Button>
          </div>
        </div>
      </aside>
    </div>
  );
}
