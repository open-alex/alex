import { useCallback, useEffect, useMemo, useState } from "react";
import {
  ChevronDown,
  ChevronRight,
  Play,
  Plus,
  RefreshCw,
  Sparkles,
  X,
} from "lucide-react";
import {
  api,
  type CapabilityCandidateDTO,
  type CapabilityProfileDTO,
  type ModelCatalogResponse,
  type NodeDTO,
  type SimulateScheduleResponse,
  type SpaceDTO,
  type StarterCapabilityRecommendationDTO,
} from "../../api/client";
import { resolveDefaultSpaceId } from "../../lib/spaces";
import { Button } from "../beautifui/Button";
import { SelectPopover, type SelectOption } from "../beautifui/SelectPopover";
import { ToggleSwitch } from "../beautifui/ToggleSwitch";
import {
  computeRoleCoverage,
  discoverHarnesses,
  discoverHarnessModels,
  effortLabel,
  effectiveCandidatesOfRole,
  harnessLabel,
  isOnlineNode,
  slugifyRoleId,
  TEMPLATE_OPTIONS,
  type CapabilityTierId,
  type DispatchTemplateId,
} from "./capabilityModelUtils";
import { RoleEditorSheet, type RoleDraft } from "./RoleEditorSheet";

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
  const [catalog, setCatalog] = useState<ModelCatalogResponse | null>(null);
  const [catalogBusy, setCatalogBusy] = useState(false);

  // Active workspace default node
  const activeSpace = useMemo(() => {
    const id = resolveDefaultSpaceId(spaces, defaultSpaceId);
    return spaces.find((s) => s.id === id) || spaces[0] || null;
  }, [spaces, defaultSpaceId]);
  const [savingDefaultNode, setSavingDefaultNode] = useState(false);

  // User-defined multi-step collaboration playbook (stored in brain/me/profile.md)
  const [playbook, setPlaybook] = useState("");
  const [editingPlaybook, setEditingPlaybook] = useState(false);
  const [playbookDraft, setPlaybookDraft] = useState("");
  const [savingPlaybook, setSavingPlaybook] = useState(false);

  // Side Sheet state (Create or Edit ANY role)
  const [sheetState, setSheetState] = useState<{ isNew: boolean; draft: RoleDraft } | null>(null);
  const [savingRole, setSavingRole] = useState(false);

  // Scenario template preview modal
  const [templatePreview, setTemplatePreview] = useState<{
    templateId: DispatchTemplateId;
    label: string;
    roles: StarterCapabilityRecommendationDTO[];
    playbook: string;
    applyPlaybook: boolean;
  } | null>(null);
  const [templateLoading, setTemplateLoading] = useState(false);
  const [applyingTemplate, setApplyingTemplate] = useState(false);

  // Collapsed secondary drawers
  const [inventoryOpen, setInventoryOpen] = useState(false);
  const [dryRunOpen, setDryRunOpen] = useState(false);
  const [simRoleId, setSimRoleId] = useState("");
  const [simNodeId, setSimNodeId] = useState("");
  const [simPrompt, setSimPrompt] = useState("");
  const [simBusy, setSimBusy] = useState(false);
  const [simResult, setSimResult] = useState<SimulateScheduleResponse | null>(null);

  const onlineNodes = useMemo(() => nodes.filter(isOnlineNode), [nodes]);

  const sortedRoles = useMemo(() => {
    return [...capabilities].sort((a, b) => {
      if (a.enabled !== b.enabled) return a.enabled ? -1 : 1;
      if (a.priority !== b.priority) return a.priority - b.priority;
      if (a.is_default !== b.is_default) return a.is_default ? -1 : 1;
      return a.name.localeCompare(b.name);
    });
  }, [capabilities]);

  const loadCatalog = useCallback(async (refresh = false) => {
    setCatalogBusy(true);
    try {
      const snap = await api.getModelCatalog({ refresh });
      setCatalog(snap);
    } catch {
      // Non-fatal: models.dev catalog degrades gracefully offline
    } finally {
      setCatalogBusy(false);
    }
  }, []);

  const loadPlaybook = useCallback(async () => {
    try {
      const res = await api.getOwnerSettings();
      setPlaybook(res.profile.dispatch_playbook || "");
    } catch {
      // Ignore if owner profile not initialized yet
    }
  }, []);

  useEffect(() => {
    void loadCatalog(false);
    void loadPlaybook();
  }, [loadCatalog, loadPlaybook]);

  useEffect(() => {
    if (!simRoleId && sortedRoles[0]) setSimRoleId(sortedRoles[0].id);
    if (!simNodeId && onlineNodes[0]) setSimNodeId(onlineNodes[0].id);
  }, [sortedRoles, onlineNodes, simRoleId, simNodeId]);

  // Gap detection across enabled roles
  const gapRoles = useMemo(() => {
    if (onlineNodes.length === 0) return [];
    return sortedRoles
      .filter((r) => r.enabled)
      .map((r) => ({
        role: r,
        coverage: computeRoleCoverage(effectiveCandidatesOfRole(r, sortedRoles), nodes),
      }))
      .filter((item) => item.coverage.missing.length > 0);
  }, [sortedRoles, nodes, onlineNodes.length]);

  const handleDefaultNodeChange = async (nextNodeId: string) => {
    if (!activeSpace) return;
    setSavingDefaultNode(true);
    try {
      const updated = await api.updateSpace(activeSpace.id, {
        default_node_id: nextNodeId === "__none__" ? "" : nextNodeId,
      });
      onSpaceUpdated?.(updated);
      onNotify(
        "success",
        nextNodeId === "__none__" ? "已清除默认首选机器" : `默认首选机器已设为 ${nextNodeId}`,
      );
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存默认机器失败");
    } finally {
      setSavingDefaultNode(false);
    }
  };

  const handleSavePlaybook = async () => {
    setSavingPlaybook(true);
    try {
      const trimmed = playbookDraft.trim();
      await api.updateOwnerSettings({ dispatch_playbook: trimmed });
      setPlaybook(trimmed);
      setEditingPlaybook(false);
      onNotify("success", "已保存多步骤协作约定");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存协作约定失败");
    } finally {
      setSavingPlaybook(false);
    }
  };

  const openEditSheet = (role: CapabilityProfileDTO) => {
    const cands =
      role.candidates && role.candidates.length > 0
        ? role.candidates.map((c) => ({
            harness_instance_id: c.harness_instance_id,
            model: c.model || "",
            reasoning_effort: c.reasoning_effort || "",
            allowed_node_ids: [...(c.allowed_node_ids || [])],
          }))
        : role.harness_instance_id
          ? [
              {
                harness_instance_id: role.harness_instance_id,
                model: role.model || "",
                reasoning_effort: role.reasoning_effort || "",
                allowed_node_ids: [...(role.allowed_node_ids || [])],
              },
            ]
          : [];
    setSheetState({
      isNew: false,
      draft: {
        id: role.id,
        name: role.name,
        when_to_use: role.when_to_use || "",
        tier: role.tier || "workhorse",
        is_default: role.is_default,
        enabled: role.enabled,
        follow_capability_id: role.follow_capability_id || "",
        candidates: cands,
        supports_vision: role.supports_vision,
        cost_tier: role.cost_tier || "medium",
        speed_tier: role.speed_tier || "medium",
        tags: [...(role.tags || [])],
        priority: role.priority || 100,
      },
    });
  };

  const openNewRoleSheet = () => {
    const harnesses = discoverHarnesses(nodes);
    const defaultH = harnesses[0]?.id || "claude-code";
    const models = discoverHarnessModels(nodes, defaultH, catalog);
    const nextPriority =
      sortedRoles.reduce((mx, r) => Math.max(mx, r.priority || 0), 0) + 10;
    setSheetState({
      isNew: true,
      draft: {
        id: "",
        name: "",
        when_to_use: "",
        tier: "workhorse",
        is_default: sortedRoles.length === 0,
        enabled: true,
        follow_capability_id: "",
        candidates: [
          {
            harness_instance_id: defaultH,
            model: models[0]?.model || "",
            reasoning_effort: "high",
            allowed_node_ids: [],
          },
        ],
        supports_vision: true,
        cost_tier: "medium",
        speed_tier: "fast",
        tags: [],
        priority: nextPriority,
      },
    });
  };

  const handlePrefillByTier = async (tier: CapabilityTierId): Promise<CapabilityCandidateDTO[]> => {
    try {
      const recs = await api.listCapabilityRecommendations("engineering");
      const hit = recs.find((r) => r.tier === tier && r.candidates && r.candidates.length > 0);
      if (hit && hit.candidates.length > 0) {
        return hit.candidates.map((c) => ({
          harness_instance_id: c.harness_instance_id,
          model: c.model || "",
          reasoning_effort: c.reasoning_effort || "",
          allowed_node_ids: [...(c.allowed_node_ids || [])],
        }));
      }
      onNotify("info", "当前在线机器未探测到该档位的可用模型，可手动选择");
      return [];
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "获取模型推荐失败");
      return [];
    }
  };

  const handleSaveRole = async (draft: RoleDraft) => {
    setSavingRole(true);
    try {
      const cleanCands = draft.follow_capability_id
        ? []
        : draft.candidates.map((c) => ({
            harness_instance_id: c.harness_instance_id,
            model: c.model?.trim() || undefined,
            reasoning_effort: c.reasoning_effort?.trim() || undefined,
            allowed_node_ids: c.allowed_node_ids || [],
          }));
      const primary = cleanCands[0];
      if (sheetState?.isNew) {
        const existingIds = new Set(capabilities.map((c) => c.id));
        const newId = slugifyRoleId(draft.name, existingIds);
        await api.createCapability({
          id: newId,
          name: draft.name.trim(),
          harness_instance_id: primary?.harness_instance_id,
          model: primary?.model,
          reasoning_effort: primary?.reasoning_effort,
          allowed_node_ids: primary?.allowed_node_ids || [],
          candidates: cleanCands,
          follow_capability_id: draft.follow_capability_id || undefined,
          tier: draft.tier || undefined,
          when_to_use: draft.when_to_use.trim(),
          cost_tier: draft.cost_tier || "medium",
          speed_tier: draft.speed_tier || "medium",
          supports_vision: draft.supports_vision,
          tags: draft.tags,
          priority: draft.priority,
          is_default: draft.is_default,
          enabled: draft.enabled,
        });
        onNotify("success", `已新建分工「${draft.name.trim()}」`);
      } else {
        await api.updateCapability(draft.id, {
          name: draft.name.trim(),
          harness_instance_id: primary?.harness_instance_id ?? "",
          model: primary?.model ?? "",
          reasoning_effort: primary?.reasoning_effort ?? "",
          allowed_node_ids: primary?.allowed_node_ids || [],
          candidates: cleanCands,
          follow_capability_id: draft.follow_capability_id || "",
          tier: draft.tier || "",
          when_to_use: draft.when_to_use.trim(),
          cost_tier: draft.cost_tier || "medium",
          speed_tier: draft.speed_tier || "medium",
          supports_vision: draft.supports_vision,
          tags: draft.tags,
          priority: draft.priority,
          is_default: draft.is_default,
          enabled: draft.enabled,
        });
        onNotify("success", `已保存分工「${draft.name.trim()}」`);
      }
      setSheetState(null);
      await onRefresh();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "保存分工失败");
    } finally {
      setSavingRole(false);
    }
  };

  const handleDeleteRole = async (id: string, name: string) => {
    setSavingRole(true);
    try {
      await api.deleteCapability(id);
      setSheetState(null);
      onNotify("success", `已删除分工「${name}」`);
      await onRefresh();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "删除分工失败");
    } finally {
      setSavingRole(false);
    }
  };

  const handleSelectTemplate = async (templateId: DispatchTemplateId) => {
    const meta = TEMPLATE_OPTIONS.find((t) => t.id === templateId);
    setTemplateLoading(true);
    try {
      const roles = await api.listCapabilityRecommendations(templateId);
      const pb = roles.find((r) => r.playbook)?.playbook || "";
      setTemplatePreview({
        templateId,
        label: meta?.label || templateId,
        roles,
        playbook: pb,
        applyPlaybook: Boolean(pb),
      });
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "加载模板失败");
    } finally {
      setTemplateLoading(false);
    }
  };

  const handleApplyTemplate = async (mode: "replace" | "merge") => {
    if (!templatePreview) return;
    setApplyingTemplate(true);
    try {
      const targetRoles = templatePreview.roles;
      const existingById = new Map(capabilities.map((c) => [c.id, c]));

      if (mode === "replace") {
        // Delete existing roles not in template first (non-defaults first so default swap stays smooth)
        const targetIds = new Set(targetRoles.map((r) => r.id));
        const toDelete = capabilities
          .filter((c) => !targetIds.has(c.id))
          .sort((a, b) => Number(a.is_default) - Number(b.is_default));
        for (const old of toDelete) {
          await api.deleteCapability(old.id);
        }
      }

      // Create/update independent roles first, then roles that follow another role
      const ordered = [
        ...targetRoles.filter((r) => !r.follow_capability_id),
        ...targetRoles.filter((r) => Boolean(r.follow_capability_id)),
      ];
      for (const r of ordered) {
        const body = {
          name: r.name,
          harness_instance_id: r.harness_instance_id,
          model: r.model || "",
          reasoning_effort: r.reasoning_effort || "",
          allowed_node_ids: r.allowed_node_ids || [],
          candidates: r.candidates || [],
          follow_capability_id: r.follow_capability_id || "",
          tier: r.tier || "",
          tags: r.tags || [],
          when_to_use: r.when_to_use || "",
          cost_tier: r.cost_tier || "medium",
          speed_tier: r.speed_tier || "medium",
          supports_vision: r.supports_vision,
          fallback_ids: r.fallback_ids || [],
          priority: r.priority,
          is_default: r.is_default,
          enabled: true,
        };
        if (existingById.has(r.id)) {
          await api.updateCapability(r.id, body);
        } else {
          await api.createCapability({ id: r.id, ...body });
        }
      }

      if (templatePreview.applyPlaybook) {
        await api.updateOwnerSettings({ dispatch_playbook: templatePreview.playbook });
        setPlaybook(templatePreview.playbook);
      }

      setTemplatePreview(null);
      await onRefresh();
      onNotify("success", `已套用「${templatePreview.label}」，你可继续自由增删改`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "套用模板失败");
    } finally {
      setApplyingTemplate(false);
    }
  };

  const handleRunDryRun = async () => {
    if (!simRoleId) return;
    setSimBusy(true);
    try {
      const res = await api.simulateSchedule({
        space_id: activeSpace?.id,
        capability_id: simRoleId,
        explicit_node_id: simNodeId && simNodeId !== "__auto__" ? simNodeId : undefined,
        prompt: simPrompt.trim() || undefined,
      });
      setSimResult(res);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "派工模拟失败");
    } finally {
      setSimBusy(false);
    }
  };

  const defaultNodeOptions: SelectOption[] = useMemo(
    () => [
      {
        value: "__none__",
        label: "不指定（按调度器自动择优）",
        subtitle: "依据仓库绑定与实时负载自动选择机器",
      },
      ...nodes.map((n) => ({
        value: n.id,
        label: `${n.name || n.id} (${n.id})`,
        subtitle: `${n.state === "online" ? "在线" : n.state} · ${(n.harness_descriptors || []).length || (n.harness_instances || []).length} 个 Harness`,
        dot: (n.state === "online" ? "ok" : "off") as "ok" | "off",
      })),
    ],
    [nodes],
  );

  const templateSelectOptions: SelectOption[] = TEMPLATE_OPTIONS.map((t) => ({
    value: t.id,
    label: t.label,
    subtitle: t.desc,
  }));

  const simRoleOptions: SelectOption[] = sortedRoles.map((r) => ({
    value: r.id,
    label: r.name,
    subtitle: r.when_to_use || r.id,
  }));

  const simNodeOptions: SelectOption[] = [
    { value: "__auto__", label: "自动选择最佳机器", subtitle: "由调度器按默认机器与负载决定" },
    ...onlineNodes.map((n) => ({
      value: n.id,
      label: `${n.name || n.id} (${n.id})`,
      dot: "ok" as const,
    })),
  ];

  return (
    <div className="mx-auto max-w-[860px] space-y-6 pb-8">
      {/* Page Header */}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-[18px] font-semibold tracking-[-0.015em] text-ink">模型与派工规则</h2>
          <p className="mt-1 text-[12.5px] text-ink-3">
            自由定义任务分工与模型接替顺位；选完模型自动识别兼容机器，无论研发、研究、写作或日常事务均可按需规划。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="w-[184px]">
            <SelectPopover
              value=""
              placeholder={templateLoading ? "分析实测模型…" : "✦ 套用场景模板…"}
              options={templateSelectOptions}
              disabled={templateLoading}
              align="right"
              menuClassName="min-w-[310px]"
              onChange={(v) => void handleSelectTemplate(v as DispatchTemplateId)}
              ariaLabel="套用场景模板"
            />
          </div>
          <Button variant="primary" size="sm" onClick={openNewRoleSheet}>
            <Plus className="mr-1 size-3.5" />
            新建分工
          </Button>
          <Button
            variant="ghost"
            size="sm"
            disabled={loading || catalogBusy}
            onClick={() => {
              void onRefresh();
              void loadCatalog(true);
            }}
            title="刷新节点实测模型与 models.dev 目录"
          >
            <RefreshCw className={`size-3.5 ${loading || catalogBusy ? "animate-spin" : ""}`} />
          </Button>
        </div>
      </div>

      {/* Coverage Gap Banner */}
      {gapRoles.length > 0 && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-[11px] border border-orange/35 bg-orange/10 px-4 py-3">
          <div className="min-w-0 flex-1 text-[12.5px] text-ink">
            <div className="font-medium">
              {gapRoles.length} 个分工在部分在线机器上无可用模型
            </div>
            <div className="mt-0.5 text-[11.5px] text-ink-2">
              「{gapRoles[0].role.name}」未覆盖{" "}
              {gapRoles[0].coverage.missing.map((n) => n.id).join("、")}
              ；点开该分工补充一个接替模型即可覆盖全部机器。
            </div>
          </div>
          <Button
            variant="secondary"
            size="sm"
            onClick={() => openEditSheet(gapRoles[0].role)}
          >
            去补齐
          </Button>
        </div>
      )}

      {/* Section 1: Default Preferred Node */}
      {activeSpace && (
        <section className="space-y-2">
          <div className="flex items-baseline justify-between px-0.5">
            <span className="text-[12px] font-semibold text-ink-2">默认首选机器</span>
            <span className="text-[11.5px] text-ink-3">
              {onlineNodes.length}/{nodes.length} 台机器在线
            </span>
          </div>
          <div className="rounded-[13px] border border-line bg-surface px-4 py-3.5">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="min-w-0 flex-1">
                <div className="text-[13.5px] font-medium text-ink">
                  未指定目录或节点时优先执行
                </div>
                <div className="mt-0.5 text-[11.5px] text-ink-3">
                  若任务已绑定特定仓库或机器，会优先满足目标机器与该机器实测支持的模型。
                </div>
              </div>
              <div className="w-[240px] max-w-full">
                <SelectPopover
                  value={activeSpace.default_node_id || "__none__"}
                  options={defaultNodeOptions}
                  disabled={savingDefaultNode}
                  align="right"
                  onChange={(v) => void handleDefaultNodeChange(v)}
                  ariaLabel="选择默认首选机器"
                />
              </div>
            </div>
          </div>
        </section>
      )}

      {/* Section 2: User-Defined Dispatch Roles (Calm single list — ZERO duplicates!) */}
      <section className="space-y-2">
        <div className="flex items-baseline justify-between gap-2 px-0.5">
          <span className="text-[12px] font-semibold text-ink-2">
            我的派工分工（{sortedRoles.length} 个 · 建议 3–6 个职责正交）
          </span>
          <span className="text-[11.5px] text-ink-3">
            点击任意行编辑名称、适用场景、模型顺位与机器范围
          </span>
        </div>

        <div className="overflow-hidden rounded-[13px] border border-line bg-surface">
          {sortedRoles.length === 0 ? (
            <div className="px-5 py-8 text-center">
              <div className="text-[13.5px] font-medium text-ink">还没有自定义派工分工</div>
              <p className="mt-1 text-[12px] text-ink-3">
                可点击右上角「✦ 套用场景模板」按当前机器一键生成，或直接新建你的第一个分工。
              </p>
              <div className="mt-4 flex items-center justify-center gap-2">
                <Button
                  variant="primary"
                  size="sm"
                  onClick={() => void handleSelectTemplate("general")}
                >
                  <Sparkles className="mr-1 size-3.5" />
                  生成通用助理分工
                </Button>
                <Button variant="secondary" size="sm" onClick={openNewRoleSheet}>
                  + 手动新建分工
                </Button>
              </div>
            </div>
          ) : (
            <div className="divide-y divide-line">
              {sortedRoles.map((role) => {
                const eff = effectiveCandidatesOfRole(role, sortedRoles);
                const cov = computeRoleCoverage(eff, nodes);
                const primary = eff[0];
                const backups = eff.slice(1);
                const followTarget = role.follow_capability_id
                  ? sortedRoles.find((r) => r.id === role.follow_capability_id)
                  : null;

                let covNode = (
                  <span className="rounded-full border border-line bg-inset px-2 py-0.5 text-[11px] text-ink-3">
                    未配模型
                  </span>
                );
                if (eff.length > 0 && cov.total > 0) {
                  if (cov.missing.length === 0) {
                    covNode = (
                      <span className="inline-flex items-center gap-1.5 rounded-full border border-green/30 bg-green/10 px-2 py-0.5 text-[11px] font-medium text-green">
                        <span className="size-1.5 rounded-full bg-green" />
                        {cov.covered.length}/{cov.total} 台机器
                      </span>
                    );
                  } else if (cov.covered.length > 0) {
                    covNode = (
                      <span className="inline-flex items-center gap-1.5 rounded-full border border-orange/35 bg-orange/10 px-2 py-0.5 text-[11px] font-medium text-orange">
                        <span className="size-1.5 rounded-full bg-orange" />
                        仅覆盖 {cov.covered.length}/{cov.total} 台
                      </span>
                    );
                  } else {
                    covNode = (
                      <span className="inline-flex items-center gap-1.5 rounded-full border border-red/35 bg-red/10 px-2 py-0.5 text-[11px] font-medium text-red">
                        <span className="size-1.5 rounded-full bg-red" />
                        0/{cov.total} 台可用
                      </span>
                    );
                  }
                }

                return (
                  <button
                    key={role.id}
                    type="button"
                    onClick={() => openEditSheet(role)}
                    className={`flex w-full flex-col gap-2 px-4 py-3.5 text-left transition-colors hover:bg-hover sm:flex-row sm:items-center sm:justify-between sm:gap-4 ${
                      !role.enabled ? "opacity-55" : ""
                    }`}
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="text-[13.5px] font-medium text-ink">{role.name}</span>
                        {role.is_default && (
                          <span className="rounded-full border border-accent/35 bg-accent/12 px-2 py-0 text-[10.5px] font-medium text-accent">
                            默认兜底
                          </span>
                        )}
                        {!role.enabled && (
                          <span className="rounded-full border border-line bg-inset px-2 py-0 text-[10.5px] text-ink-3">
                            已停用
                          </span>
                        )}
                      </div>
                      <div className="mt-0.5 truncate text-[12px] text-ink-3">
                        {role.when_to_use || "未填写适用场景（点击补充）"}
                      </div>
                    </div>

                    <div className="flex shrink-0 items-center justify-between gap-3 sm:max-w-[58%] sm:justify-end">
                      <div className="min-w-0 sm:text-right">
                        {followTarget ? (
                          <>
                            <div className="flex flex-wrap items-center gap-1.5 sm:justify-end">
                              <span className="rounded-full border border-accent/30 bg-accent/10 px-2 py-0 text-[10.5px] font-medium text-accent">
                                跟随「{followTarget.name}」
                              </span>
                              {primary && (
                                <span className="truncate font-mono text-[12px] text-ink-2">
                                  {primary.model || "节点默认"}
                                </span>
                              )}
                            </div>
                            <div className="mt-0.5 text-[11px] text-ink-3">
                              {primary
                                ? `${harnessLabel(primary.harness_instance_id)} · ${effortLabel(primary.reasoning_effort)}${backups.length > 0 ? ` · +${backups.length} 接替` : ""}`
                                : "目标分工暂未配置模型"}
                            </div>
                          </>
                        ) : primary ? (
                          <>
                            <div className="flex flex-wrap items-center gap-1.5 text-[12.5px] sm:justify-end">
                              <span className="text-ink-2">
                                {harnessLabel(primary.harness_instance_id)}
                              </span>
                              <span className="text-ink-3">·</span>
                              <span className="truncate font-mono text-ink">
                                {primary.model || "节点默认"}
                              </span>
                              {primary.reasoning_effort && (
                                <span className="rounded-full border border-line bg-inset px-1.5 py-0 text-[10.5px] text-ink-2">
                                  {effortLabel(primary.reasoning_effort)}
                                </span>
                              )}
                            </div>
                            <div className="mt-0.5 truncate text-[11px] text-ink-3">
                              {backups.length > 0
                                ? `接替：${backups.map((b) => b.model || harnessLabel(b.harness_instance_id)).join(" → ")}`
                                : "无接替模型"}
                              {(primary.allowed_node_ids || []).length > 0
                                ? ` · 主选限定 ${(primary.allowed_node_ids || []).length} 台`
                                : ""}
                            </div>
                          </>
                        ) : (
                          <div className="text-[12px] text-ink-3">点击选择模型</div>
                        )}
                      </div>

                      <div className="flex shrink-0 items-center gap-2">
                        {covNode}
                        <ChevronRight className="size-4 text-ink-3" />
                      </div>
                    </div>
                  </button>
                );
              })}
            </div>
          )}

          <button
            type="button"
            onClick={openNewRoleSheet}
            className="flex w-full items-center justify-center gap-1.5 border-t border-dashed border-line-strong px-4 py-2.5 text-[12.5px] text-ink-2 transition-colors hover:bg-hover hover:text-accent"
          >
            <Plus className="size-3.5" />
            <span>新建自定义分工</span>
            <span className="hidden text-[11.5px] text-ink-3 sm:inline">
              （如：数据分析、内容写作、运维只读巡检…）
            </span>
          </button>
        </div>
      </section>

      {/* Section 3: Multi-Step Collaboration Playbook */}
      <section className="space-y-2">
        <div className="flex items-baseline justify-between px-0.5">
          <span className="text-[12px] font-semibold text-ink-2">多步骤协作约定（可选）</span>
          <span className="text-[11.5px] text-ink-3">
            写入 brain/me/profile.md · 供 Alex 拆解复杂任务时参考分工交接顺序
          </span>
        </div>
        <div className="rounded-[13px] border border-line bg-surface px-4 py-3.5">
          {editingPlaybook ? (
            <div className="space-y-2.5">
              <textarea
                rows={3}
                value={playbookDraft}
                onChange={(e) => setPlaybookDraft(e.target.value)}
                placeholder="用 1–3 句话描述复杂任务如何在上述分工间交接。留空则由 Alex 仅按各分工的「何时选用」独立派工。"
                className="w-full resize-y rounded-[8px] border border-line-strong bg-inset px-3 py-2 text-[12.5px] text-ink outline-none focus:border-accent focus:bg-surface"
              />
              <div className="flex justify-end gap-2">
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={savingPlaybook}
                  onClick={() => setEditingPlaybook(false)}
                >
                  取消
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  disabled={savingPlaybook}
                  onClick={() => void handleSavePlaybook()}
                >
                  {savingPlaybook ? "保存中…" : "保存约定"}
                </Button>
              </div>
            </div>
          ) : (
            <div className="flex items-start justify-between gap-3">
              <p className="min-w-0 flex-1 whitespace-pre-wrap text-[12.5px] leading-relaxed text-ink-2">
                {playbook || (
                  <span className="text-ink-3">
                    未填写协作约定——Alex 将仅根据上方每个分工的「何时选用」独立派工。
                  </span>
                )}
              </p>
              <Button
                variant="secondary"
                size="sm"
                onClick={() => {
                  setPlaybookDraft(playbook);
                  setEditingPlaybook(true);
                }}
              >
                编辑
              </Button>
            </div>
          )}
        </div>
      </section>

      {/* Section 4 (Collapsed): Connected Nodes Real Probed Model Inventory */}
      <section className="space-y-2">
        <button
          type="button"
          onClick={() => setInventoryOpen((v) => !v)}
          className="flex w-full items-center justify-between gap-3 rounded-[11px] border border-line bg-surface px-4 py-3 text-left transition-colors hover:bg-hover"
        >
          <span className="flex items-center gap-2 text-[13px] font-medium text-ink">
            {inventoryOpen ? (
              <ChevronDown className="size-4 text-ink-3" />
            ) : (
              <ChevronRight className="size-4 text-ink-3" />
            )}
            已连接机器与实测模型清单
            <span className="rounded-full border border-green/30 bg-green/10 px-2 py-0 text-[11px] text-green">
              {onlineNodes.length} 台在线
            </span>
          </span>
          <span className="hidden text-[11.5px] text-ink-3 sm:inline">
            只读 · 各机器真实探测到的 CLI 与模型数量
          </span>
        </button>

        {inventoryOpen && (
          <div className="space-y-3 rounded-[11px] border border-line bg-surface p-4">
            <div className="flex flex-wrap items-center justify-between gap-2 text-[11.5px] text-ink-3">
              <span>
                公开模型目录：{catalog?.catalog_available ? "models.dev 已同步" : "离线模式（仅按本机实测清单）"}
              </span>
              <button
                type="button"
                disabled={catalogBusy}
                onClick={() => void loadCatalog(true)}
                className="text-accent hover:underline disabled:opacity-50"
              >
                {catalogBusy ? "刷新中…" : "重新拉取目录"}
              </button>
            </div>
            <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
              {nodes.map((n) => (
                <div
                  key={n.id}
                  className="space-y-2 rounded-[10px] border border-line bg-inset/50 p-3"
                >
                  <div className="flex items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="truncate text-[13px] font-medium text-ink">
                        {n.name || n.id}
                      </div>
                      <div className="truncate font-mono text-[11px] text-ink-3">{n.id}</div>
                    </div>
                    <span
                      className={`rounded-full px-2 py-0.5 text-[10.5px] font-medium ${
                        n.state === "online"
                          ? "bg-green/12 text-green"
                          : "bg-inset text-ink-3"
                      }`}
                    >
                      {n.state === "online" ? "在线" : n.state}
                    </span>
                  </div>
                  <div className="divide-y divide-line">
                    {(n.harness_descriptors || []).length === 0 ? (
                      <div className="pt-1.5 text-[11.5px] text-ink-3">尚未上报模型目录</div>
                    ) : (
                      (n.harness_descriptors || [])
                        .filter((d) => d.id !== "mock")
                        .map((d) => (
                          <div
                            key={d.id}
                            className="flex items-baseline justify-between gap-2 py-1.5 text-[11.5px]"
                          >
                            <span className="text-ink-2">{harnessLabel(d.id)}</span>
                            <span className="truncate font-mono text-ink-3">
                              {d.default_model ? `默认 ${d.default_model} · ` : ""}
                              {(d.available_models || []).length} 个
                            </span>
                          </div>
                        ))
                    )}
                  </div>
                </div>
              ))}
            </div>
          </div>
        )}
      </section>

      {/* Section 5 (Collapsed): Dry-Run Simulator */}
      <section className="space-y-2">
        <button
          type="button"
          onClick={() => setDryRunOpen((v) => !v)}
          className="flex w-full items-center justify-between gap-3 rounded-[11px] border border-line bg-surface px-4 py-3 text-left transition-colors hover:bg-hover"
        >
          <span className="flex items-center gap-2 text-[13px] font-medium text-ink">
            {dryRunOpen ? (
              <ChevronDown className="size-4 text-ink-3" />
            ) : (
              <ChevronRight className="size-4 text-ink-3" />
            )}
            派工模拟测试（Dry-Run）
          </span>
          <span className="hidden text-[11.5px] text-ink-3 sm:inline">
            不创建真实任务，验证任一分工落到指定机器的确定性选模路径
          </span>
        </button>

        {dryRunOpen && (
          <div className="space-y-3 rounded-[11px] border border-line bg-surface p-4">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1">
                <span className="block text-[11.5px] font-semibold text-ink-2">测试分工</span>
                <SelectPopover
                  value={simRoleId}
                  options={simRoleOptions}
                  onChange={(v) => {
                    setSimRoleId(v);
                    setSimResult(null);
                  }}
                  ariaLabel="选择测试分工"
                />
              </div>
              <div className="space-y-1">
                <span className="block text-[11.5px] font-semibold text-ink-2">目标机器</span>
                <SelectPopover
                  value={simNodeId || "__auto__"}
                  options={simNodeOptions}
                  onChange={(v) => {
                    setSimNodeId(v);
                    setSimResult(null);
                  }}
                  ariaLabel="选择目标机器"
                />
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <input
                type="text"
                value={simPrompt}
                onChange={(e) => setSimPrompt(e.target.value)}
                placeholder="可选：输入一句测试指令验证节点直达或调度轨迹…"
                className="min-w-[200px] flex-1 rounded-[8px] border border-line-strong bg-inset px-3 py-1.5 text-[12.5px] text-ink outline-none focus:border-accent"
              />
              <Button
                variant="primary"
                size="sm"
                disabled={simBusy || !simRoleId}
                onClick={() => void handleRunDryRun()}
              >
                <Play className="mr-1 size-3.5" />
                {simBusy ? "模拟中…" : "模拟派工"}
              </Button>
            </div>

            {simResult && (
              <div
                className={`space-y-2 rounded-[10px] border p-3 text-[12px] ${
                  simResult.chosen_node_id
                    ? "border-green/30 bg-green/10"
                    : "border-orange/35 bg-orange/10"
                }`}
              >
                <div className="font-medium text-ink">
                  {simResult.chosen_node_id
                    ? `最终派工：${harnessLabel(simResult.harness_instance_id || "")} · ${simResult.model || "节点默认"} @ ${simResult.chosen_node_id}${simResult.used_fallback ? "（命中顺位接替）" : ""}`
                    : `Fail-Closed 拦截：${simResult.fallback_reason || "无满足条件的在线节点"}`}
                </div>
                {simResult.decisions.length > 0 && (
                  <div className="max-h-[180px] space-y-1 overflow-y-auto pt-1 font-mono text-[11px] text-ink-2">
                    {simResult.decisions.slice(0, 12).map((d, i) => (
                      <div key={`${d.node_id}-${d.capability_id}-${d.model || ""}-${i}`}>
                        {d.eligible ? "✓" : "✕"} {d.node_id} · {harnessLabel(d.harness_instance_id)}
                        {d.model ? `/${d.model}` : ""}{" "}
                        {d.eligible ? `(score=${d.score?.toFixed(1)})` : `— ${d.reason}`}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </section>

      {/* Role Editor Side Sheet */}
      {sheetState && (
        <RoleEditorSheet
          isNew={sheetState.isNew}
          initialDraft={sheetState.draft}
          allRoles={sortedRoles}
          nodes={nodes}
          catalog={catalog}
          saving={savingRole}
          onPrefillByTier={handlePrefillByTier}
          onSave={handleSaveRole}
          onDelete={handleDeleteRole}
          onClose={() => setSheetState(null)}
        />
      )}

      {/* Scenario Template Preview Modal */}
      {templatePreview && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/55 p-4 backdrop-blur-[2px]"
          onClick={(e) => {
            if (e.target === e.currentTarget && !applyingTemplate) setTemplatePreview(null);
          }}
        >
          <div className="flex max-h-[85vh] w-full max-w-[540px] flex-col rounded-[14px] border border-line-strong bg-surface shadow-2xl">
            <div className="flex items-start justify-between gap-3 border-b border-line px-5 py-4">
              <div>
                <h3 className="text-[15px] font-semibold text-ink">
                  套用模板 · {templatePreview.label}
                </h3>
                <p className="mt-0.5 text-[12px] text-ink-3">
                  已按当前 {onlineNodes.length} 台在线机器实测模型生成候选顺位链，套用后仍可自由增删改。
                </p>
              </div>
              <button
                type="button"
                disabled={applyingTemplate}
                onClick={() => setTemplatePreview(null)}
                className="flex size-7 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink"
              >
                <X className="size-4" />
              </button>
            </div>

            <div className="flex-1 space-y-3 overflow-y-auto px-5 py-4">
              <div className="divide-y divide-line rounded-[11px] border border-line bg-inset/40">
                {templatePreview.roles.map((r) => (
                  <div key={r.id} className="px-3.5 py-2.5">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[13px] font-medium text-ink">
                        {r.name}
                        {r.is_default && (
                          <span className="ml-1.5 rounded-full bg-accent/15 px-1.5 py-0 text-[10px] text-accent">
                            默认兜底
                          </span>
                        )}
                      </span>
                      <span className="text-[11px] text-ink-3">
                        {r.follow_capability_id
                          ? "跟随主力"
                          : `${(r.candidates || []).length} 个顺位`}
                      </span>
                    </div>
                    <div className="mt-0.5 text-[11.5px] text-ink-3">{r.when_to_use}</div>
                    {!r.follow_capability_id && (r.candidates || []).length > 0 && (
                      <div className="mt-1.5 flex flex-wrap gap-1">
                        {(r.candidates || []).map((c, idx) => (
                          <span
                            key={`${c.harness_instance_id}-${c.model || idx}`}
                            className="rounded-full border border-line bg-surface px-2 py-0.5 font-mono text-[10.5px] text-ink-2"
                          >
                            {idx === 0 ? "主" : `备${idx}`} · {harnessLabel(c.harness_instance_id)}/
                            {c.model || "默认"}
                          </span>
                        ))}
                      </div>
                    )}
                  </div>
                ))}
              </div>

              {templatePreview.playbook && (
                <div className="space-y-2">
                  <ToggleSwitch
                    checked={templatePreview.applyPlaybook}
                    label="同时写入模板推荐的「多步骤协作约定」"
                    description={templatePreview.playbook}
                    onChange={(next) =>
                      setTemplatePreview((p) => (p ? { ...p, applyPlaybook: next } : null))
                    }
                  />
                </div>
              )}
            </div>

            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line px-5 py-3">
              <Button
                variant="ghost"
                size="sm"
                disabled={applyingTemplate}
                onClick={() => setTemplatePreview(null)}
              >
                取消
              </Button>
              <div className="flex items-center gap-2">
                {sortedRoles.length > 0 && (
                  <Button
                    variant="secondary"
                    size="sm"
                    disabled={applyingTemplate}
                    onClick={() => void handleApplyTemplate("merge")}
                  >
                    追加合并
                  </Button>
                )}
                <Button
                  variant="primary"
                  size="sm"
                  disabled={applyingTemplate}
                  onClick={() => void handleApplyTemplate("replace")}
                >
                  {applyingTemplate ? "应用中…" : sortedRoles.length > 0 ? "替换当前分工" : "确认套用"}
                </Button>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
