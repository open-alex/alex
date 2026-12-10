import { useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  ChevronLeft,
  ChevronRight,
  Copy,
  Minus,
  Plus,
  RefreshCw,
  RotateCcw,
  Server,
  Shield,
  ShieldOff,
  SlidersHorizontal,
  Terminal,
  Trash2,
} from "lucide-react";
import type {
  HarnessDescriptorDTO,
  HarnessHealthDTO,
  NodeDTO,
  SystemInfoDTO,
} from "../../api/client";
import { HarnessIcon, harnessDisplayName } from "../ade/HarnessIcons";
import { SlidingTabs, type SlidingTabItem } from "../ade/SlidingTabs";
import { CircuitStatePill } from "../ade/StatusPills";
import { Button } from "../beautifui/Button";
import {
  foldNodeStatus,
  formatGiB,
  formatVersionTag,
  isHarnessTripped,
  isLocalNode,
  isNodeRevoked,
  meterFillRatio,
  nodeHasCapability,
  nodeHostLine,
} from "../../lib/devices";
import { formatRelativeTime } from "../../lib/topology";

export type NodeDetailTab = "overview" | "harness" | "work" | "access" | "diagnostics";

interface NodeDetailViewProps {
  node: NodeDTO;
  systemInfo: SystemInfoDTO | null;
  initialTab?: NodeDetailTab;
  refreshing: boolean;
  revoking: boolean;
  updatingSlots: boolean;
  onBack: () => void;
  onRefresh: () => Promise<void>;
  onRevoke: (node: NodeDTO) => Promise<void>;
  onUpdateSlots: (node: NodeDTO, capacitySlots: number) => Promise<void>;
  onOpenRemove: (node: NodeDTO) => void;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

export function NodeDetailView({
  node,
  systemInfo,
  initialTab = "overview",
  refreshing,
  revoking,
  updatingSlots,
  onBack,
  onRefresh,
  onRevoke,
  onUpdateSlots,
  onOpenRemove,
  onNotify,
}: NodeDetailViewProps) {
  const [tab, setTab] = useState<NodeDetailTab>(initialTab);
  const [editingSlots, setEditingSlots] = useState(false);
  const [slotDraft, setSlotDraft] = useState<string>(String(node.capacity_slots));

  useEffect(() => {
    setSlotDraft(String(node.capacity_slots));
  }, [node.id, node.capacity_slots]);

  const recommendedSlots = node.recommended_capacity_slots ?? node.capacity_slots;
  const parsedDraft = Number.parseInt(slotDraft, 10);
  const draftValid = Number.isInteger(parsedDraft) && parsedDraft >= 1 && parsedDraft <= 64;
  const draftChanged = draftValid && parsedDraft !== node.capacity_slots;

  const stepDraft = (delta: number) => {
    const base = draftValid ? parsedDraft : node.capacity_slots;
    const next = Math.min(64, Math.max(1, base + delta));
    setSlotDraft(String(next));
  };

  const commitSlots = async (target: number) => {
    await onUpdateSlots(node, target);
    setEditingSlots(false);
  };

  const st = foldNodeStatus(node);
  const local = isLocalNode(node, systemInfo);
  const revoked = isNodeRevoked(node);
  const online = node.state === "online";
  const facts = nodeHostLine(node);
  const gpu = node.labels?.gpu?.trim();
  const harnesses = node.harness_instances ?? [];
  const cachedKeys = node.cached_repo_keys ?? [];

  const healthByHarness = useMemo(() => {
    const m = new Map<string, HarnessHealthDTO>();
    for (const h of node.harness_health ?? []) {
      m.set(h.harness_instance_id, h);
    }
    return m;
  }, [node.harness_health]);

  const descByHarness = useMemo(() => {
    const m = new Map<string, HarnessDescriptorDTO>();
    for (const d of node.harness_descriptors ?? []) {
      m.set(d.id, d);
    }
    return m;
  }, [node.harness_descriptors]);

  const unhealthyHarnesses = useMemo(
    () => (node.harness_health ?? []).filter((h) => isHarnessTripped(h.state)),
    [node.harness_health],
  );

  const tabItems = useMemo<readonly SlidingTabItem<NodeDetailTab>[]>(
    () => [
      { id: "overview", label: "总览" },
      {
        id: "harness",
        label: (
          <span className="inline-flex items-center gap-1.5">
            <span>执行器</span>
            <span
              className={`tabular-nums text-[11px] ${
                unhealthyHarnesses.length > 0 ? "text-[var(--orange)] font-medium" : "text-ink-3"
              }`}
            >
              {harnesses.length}
            </span>
          </span>
        ),
      },
      {
        id: "work",
        label: (
          <span className="inline-flex items-center gap-1.5">
            <span>负载与镜像</span>
            {cachedKeys.length > 0 && (
              <span className="tabular-nums text-[11px] text-ink-3">{cachedKeys.length}</span>
            )}
          </span>
        ),
      },
      { id: "access", label: "访问与生命周期" },
      { id: "diagnostics", label: "诊断" },
    ],
    [harnesses.length, unhealthyHarnesses.length, cachedKeys.length],
  );

  const cpuMeter = meterFillRatio(online ? node.cpu_usage ?? 0 : 0);
  const slotRatio =
    online && node.capacity_slots > 0 ? Math.min(1, node.active_slots / node.capacity_slots) : 0;
  const hasMemTotal = Boolean(node.mem_total_bytes && node.mem_total_bytes > 0);
  const memUsed =
    hasMemTotal && node.mem_free_bytes != null
      ? Math.max(0, node.mem_total_bytes! - node.mem_free_bytes)
      : 0;
  const memMeter = meterFillRatio(online && hasMemTotal ? memUsed / node.mem_total_bytes! : 0);
  const hasDiskTotal = Boolean(node.disk_total_bytes && node.disk_total_bytes > 0);
  const diskUsed =
    hasDiskTotal && node.disk_free_bytes != null
      ? Math.max(0, node.disk_total_bytes! - node.disk_free_bytes)
      : 0;
  const diskMeter = meterFillRatio(online && hasDiskTotal ? diskUsed / node.disk_total_bytes! : 0);

  const copyDiagnosticJSON = () => {
    const payload = JSON.stringify(
      {
        id: node.id,
        name: node.name,
        hostname: node.hostname,
        state: node.state,
        revoked,
        version: node.node_version,
        commit: node.node_commit,
        capabilities: node.capabilities ?? [],
        labels: node.labels ?? {},
        harnesses,
        cached_repo_keys: cachedKeys,
      },
      null,
      2,
    );
    void navigator.clipboard?.writeText(payload);
    onNotify("info", "已复制节点诊断 JSON");
  };

  const canRemove = revoked || !online;
  const hubCommit = systemInfo?.commit;

  return (
    <div className="flex flex-col">
      <button
        type="button"
        onClick={onBack}
        className="mb-2.5 inline-flex w-fit items-center gap-1 text-[12.5px] text-ink-2 hover:text-ink"
      >
        <ChevronLeft className="size-3.5" />
        <span>返回 Hub 与节点</span>
      </button>

      <div className="flex flex-wrap items-start justify-between gap-3 pb-4 sm:pb-5">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="text-[20px] leading-tight font-semibold tracking-tight text-ink sm:text-[24px]">
              {node.name || node.id}
            </h1>
            {local && (
              <span className="rounded-[5px] bg-inset px-1.5 py-0.5 text-[11px] font-medium text-ink-2">
                本机
              </span>
            )}
            {gpu && (
              <span className="rounded-[5px] bg-accent-tint px-1.5 py-0.5 text-[11px] font-medium text-accent uppercase">
                GPU · {gpu}
              </span>
            )}
            <span
              className={`inline-flex items-center gap-1 rounded-[5px] px-1.5 py-0.5 text-[11px] font-medium ${
                st.tone === "ok"
                  ? "bg-[var(--green-tint)] text-[var(--green)]"
                  : st.tone === "bad"
                    ? "bg-[var(--red-tint)] text-[var(--red)]"
                    : st.tone === "warn"
                      ? "bg-[var(--orange-tint)] text-[var(--orange)]"
                      : "bg-inset text-ink-3"
              }`}
            >
              <span className="size-1.5 rounded-full bg-current" />
              {st.label}
            </span>
          </div>
          <div className="mt-1.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[12.5px] text-ink-2 tabular-nums">
            <span>{local ? "运行于 Hub 同机" : revoked ? "凭据已吊销" : online ? "出站 WSS 在线" : "已离线"}</span>
            {facts && (
              <>
                <span className="text-ink-3">·</span>
                <span>{facts}</span>
              </>
            )}
            {node.hostname && (
              <>
                <span className="text-ink-3">·</span>
                <span className="font-mono text-[12px]">{node.hostname}</span>
              </>
            )}
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          <Button type="button" variant="secondary" size="sm" disabled={refreshing} onClick={() => void onRefresh()}>
            <RefreshCw className={`size-3.5 ${refreshing ? "animate-spin" : ""}`} />
            刷新
          </Button>
          {!revoked ? (
            <Button
              type="button"
              variant="secondary"
              size="sm"
              disabled={revoking}
              onClick={() => void onRevoke(node)}
              className="text-[var(--red)]"
            >
              <ShieldOff className="size-3.5" />
              {revoking ? "吊销中…" : "吊销"}
            </Button>
          ) : (
            <Button
              type="button"
              variant="secondary"
              size="sm"
              onClick={() => onOpenRemove(node)}
              className="text-[var(--red)]"
            >
              <Trash2 className="size-3.5" />
              永久移除
            </Button>
          )}
        </div>
      </div>

      <div className="mb-5">
        <SlidingTabs items={tabItems} value={tab} onChange={setTab} variant="segmented" />
      </div>

      {tab === "overview" && (
        <div className="flex flex-col gap-4">
          {unhealthyHarnesses.length > 0 && online && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-[12px] bg-[var(--orange-tint)] px-4 py-2.5 text-[12.5px] text-ink shadow-[inset_0_0_0_1px_color-mix(in_oklch,var(--orange)_26%,transparent)]">
              <div className="flex min-w-0 items-center gap-2">
                <AlertTriangle className="size-4 shrink-0 text-[var(--orange)]" />
                <span>
                  <strong>
                    {unhealthyHarnesses
                      .map((h) => harnessDisplayName(h.harness_instance_id, descByHarness.get(h.harness_instance_id)?.kind))
                      .join("、")}
                  </strong>{" "}
                  当前处于限流或熔断状态，调度器已自动避让。
                </span>
              </div>
              <button
                type="button"
                onClick={() => setTab("harness")}
                className="shrink-0 text-[12px] font-medium text-[var(--orange)] hover:underline"
              >
                查看执行器
              </button>
            </div>
          )}

          {revoked && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-[12px] bg-[var(--red-tint)] px-4 py-2.5 text-[12.5px] text-ink shadow-[inset_0_0_0_1px_color-mix(in_oklch,var(--red)_26%,transparent)]">
              <div className="flex min-w-0 items-center gap-2">
                <AlertTriangle className="size-4 shrink-0 text-[var(--red)]" />
                <span>该节点凭据已吊销且无法重连。如宿主机已完成卸载，可直接从 Hub 永久移除记录。</span>
              </div>
              <button
                type="button"
                onClick={() => onOpenRemove(node)}
                className="shrink-0 text-[12px] font-medium text-[var(--red)] hover:underline"
              >
                永久移除
              </button>
            </div>
          )}

          <section className="ade-lift overflow-hidden">
            <div className="grid grid-cols-2 gap-x-6 gap-y-4 px-5 py-4 md:grid-cols-4">
              <div className="flex min-w-0 flex-col gap-1">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[12px] text-ink-2">运行槽位</span>
                  {!revoked && (
                    <button
                      type="button"
                      onClick={() => {
                        setSlotDraft(String(node.capacity_slots));
                        setEditingSlots((v) => !v);
                      }}
                      className="inline-flex items-center gap-1 rounded-[5px] px-1.5 py-0.5 text-[11px] font-medium text-accent hover:bg-accent-tint"
                    >
                      <SlidersHorizontal className="size-3" />
                      {editingSlots ? "收起" : "调整"}
                    </button>
                  )}
                </div>
                <div className="text-[21px] leading-tight font-semibold text-ink tabular-nums">
                  {online ? node.active_slots : "—"}
                  <span className="ml-1 text-[12.5px] font-normal text-ink-3">/ {node.capacity_slots}</span>
                </div>
                <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
                  <div className="h-full rounded-full bg-accent" style={{ width: `${Math.round(slotRatio * 100)}%` }} />
                </div>
                <span className="text-[12px] text-ink-3 tabular-nums">
                  {!online ? "已断开" : node.active_slots > 0 ? "任务执行中" : "当前空闲"}
                  {recommendedSlots > 0 && recommendedSlots !== node.capacity_slots
                    ? ` · 推荐 ${recommendedSlots}`
                    : ""}
                </span>
              </div>

              <div className="flex min-w-0 flex-col gap-1">
                <span className="text-[12px] text-ink-2">CPU</span>
                <div className="text-[21px] leading-tight font-semibold text-ink tabular-nums">
                  {online ? `${cpuMeter.pct}%` : "—"}
                </div>
                <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
                  <div className={`h-full rounded-full ${cpuMeter.toneClass}`} style={{ width: `${online ? cpuMeter.pct : 0}%` }} />
                </div>
                <span className="text-[12px] text-ink-3 tabular-nums">
                  {node.cpu_cores ? `${node.cpu_cores} 核` : "瞬时负载"}
                </span>
              </div>

              <div className="flex min-w-0 flex-col gap-1">
                <span className="text-[12px] text-ink-2">内存</span>
                <div className="text-[21px] leading-tight font-semibold text-ink tabular-nums">
                  {online && hasMemTotal ? `${memMeter.pct}%` : "—"}
                </div>
                <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
                  <div
                    className={`h-full rounded-full ${memMeter.toneClass}`}
                    style={{ width: `${online && hasMemTotal ? memMeter.pct : 0}%` }}
                  />
                </div>
                <span className="truncate text-[12px] text-ink-3 tabular-nums">
                  {hasMemTotal ? `${formatGiB(memUsed)} / ${formatGiB(node.mem_total_bytes, 0)}` : "—"}
                </span>
              </div>

              <div className="flex min-w-0 flex-col gap-1">
                <span className="text-[12px] text-ink-2">磁盘可用</span>
                <div className="text-[21px] leading-tight font-semibold text-ink tabular-nums">
                  {node.disk_free_bytes ? formatGiB(node.disk_free_bytes) : "—"}
                </div>
                <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
                  <div
                    className={`h-full rounded-full ${diskMeter.toneClass}`}
                    style={{ width: `${online && hasDiskTotal ? diskMeter.pct : 0}%` }}
                  />
                </div>
                <span className="truncate text-[12px] text-ink-3 tabular-nums">
                  {hasDiskTotal ? `共 ${formatGiB(node.disk_total_bytes, 0)}` : "—"}
                </span>
              </div>
            </div>
            {editingSlots && !revoked && (
              <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line bg-inset/45 px-5 py-3.5">
                <div className="min-w-0 flex-1">
                  <div className="text-[13px] font-medium text-ink">调整并发槽位上限</div>
                  <div className="mt-0.5 text-[12px] text-ink-3">
                    默认按每 2 核 CPU / 4 GiB 内存分配 1 槽位（硬件推荐{" "}
                    <span className="font-medium text-ink-2 tabular-nums">{recommendedSlots}</span>，范围 1–64），保存后实时同步到在线节点。
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <div className="inline-flex items-center rounded-[8px] bg-card ring-1 ring-line">
                    <button
                      type="button"
                      aria-label="减少槽位"
                      disabled={updatingSlots || (draftValid && parsedDraft <= 1)}
                      onClick={() => stepDraft(-1)}
                      className="inline-flex size-7 items-center justify-center rounded-l-[8px] text-ink-2 hover:bg-hover hover:text-ink disabled:opacity-40"
                    >
                      <Minus className="size-3.5" />
                    </button>
                    <input
                      type="number"
                      min={1}
                      max={64}
                      aria-label="并发槽位上限"
                      value={slotDraft}
                      onChange={(e) => setSlotDraft(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" && draftChanged && !updatingSlots) {
                          void commitSlots(parsedDraft);
                        }
                      }}
                      className="w-12 bg-transparent text-center text-[13px] font-medium text-ink tabular-nums outline-none"
                    />
                    <button
                      type="button"
                      aria-label="增加槽位"
                      disabled={updatingSlots || (draftValid && parsedDraft >= 64)}
                      onClick={() => stepDraft(1)}
                      className="inline-flex size-7 items-center justify-center rounded-r-[8px] text-ink-2 hover:bg-hover hover:text-ink disabled:opacity-40"
                    >
                      <Plus className="size-3.5" />
                    </button>
                  </div>
                  <Button
                    type="button"
                    variant="primary"
                    size="xs"
                    disabled={!draftChanged || updatingSlots}
                    onClick={() => void commitSlots(parsedDraft)}
                  >
                    {updatingSlots ? "保存中…" : "保存"}
                  </Button>
                  {recommendedSlots > 0 && recommendedSlots !== node.capacity_slots && (
                    <Button
                      type="button"
                      variant="secondary"
                      size="xs"
                      disabled={updatingSlots}
                      onClick={() => void commitSlots(0)}
                    >
                      <RotateCcw className="size-3" />
                      恢复推荐（{recommendedSlots}）
                    </Button>
                  )}
                </div>
              </div>
            )}
          </section>

          <section className="ade-lift overflow-hidden">
            <header className="px-5 pt-4 pb-3">
              <h2 className="text-[15px] font-semibold tracking-tight text-ink">能力与模块入口</h2>
              <p className="mt-0.5 text-[12px] text-ink-2">按任务拆分查看该节点的执行器、缓存镜像与生命周期管理。</p>
            </header>
            <button
              type="button"
              onClick={() => setTab("harness")}
              className="flex w-full items-center gap-3 border-t border-line px-5 py-3 text-left transition-colors hover:bg-hover"
            >
              <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
                <Terminal className="size-4" />
              </span>
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="flex items-center gap-2 text-[13.5px] font-medium text-ink">
                  <span>执行器（Harness）</span>
                  {unhealthyHarnesses.length > 0 ? (
                    <span className="rounded-[5px] bg-[var(--orange-tint)] px-1.5 py-0.5 text-[11px] text-[var(--orange)]">
                      {unhealthyHarnesses.length} 处限流
                    </span>
                  ) : (
                    <span className="rounded-[5px] bg-[var(--green-tint)] px-1.5 py-0.5 text-[11px] text-[var(--green)]">
                      全部就绪
                    </span>
                  )}
                </span>
                <span className="truncate text-[12px] text-ink-3">
                  {harnesses.map((id) => harnessDisplayName(id, descByHarness.get(id)?.kind)).join(" · ") || "暂无执行器"}
                </span>
              </span>
              <ChevronRight className="size-4 shrink-0 text-ink-3" />
            </button>

            <button
              type="button"
              onClick={() => setTab("work")}
              className="flex w-full items-center gap-3 border-t border-line px-5 py-3 text-left transition-colors hover:bg-hover"
            >
              <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
                <Server className="size-4" />
              </span>
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="text-[13.5px] font-medium text-ink">负载与缓存镜像</span>
                <span className="truncate text-[12px] text-ink-3 tabular-nums">
                  {node.active_slots} 个运行中槽位 · {cachedKeys.length} 份已缓存 Git 裸镜像
                </span>
              </span>
              <ChevronRight className="size-4 shrink-0 text-ink-3" />
            </button>

            <button
              type="button"
              onClick={() => setTab("access")}
              className="flex w-full items-center gap-3 border-t border-line px-5 py-3 text-left transition-colors hover:bg-hover"
            >
              <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
                <Shield className="size-4" />
              </span>
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="text-[13.5px] font-medium text-ink">访问边界与生命周期</span>
                <span className="truncate text-[12px] text-ink-3">
                  {nodeHasCapability(node, "fs_browse") ? "支持远程目录浏览与自动识别" : "旧版节点"} · 吊销与永久移除
                </span>
              </span>
              <ChevronRight className="size-4 shrink-0 text-ink-3" />
            </button>
          </section>
        </div>
      )}

      {tab === "harness" && (
        <div className="grid grid-cols-1 gap-3.5 md:grid-cols-2">
          {harnesses.length === 0 ? (
            <div className="ade-lift col-span-full px-5 py-10 text-center text-[13px] text-ink-3">
              该节点尚未上报可用执行器。
            </div>
          ) : (
            harnesses.map((id) => {
              const hh = healthByHarness.get(id);
              const desc = descByHarness.get(id);
              const cState = hh?.state || "healthy";
              const isWarn = isHarnessTripped(cState);
              const models = desc?.available_models ?? [];
              return (
                <section
                  key={id}
                  style={isWarn ? { boxShadow: "inset 3px 0 0 var(--orange), var(--lift)" } : undefined}
                  className="ade-lift flex flex-col gap-3 p-4"
                >
                  <div className="flex items-center gap-3">
                    <span className="inline-flex size-9 shrink-0 items-center justify-center rounded-[9px] bg-inset">
                      <HarnessIcon id={id} kind={desc?.kind} className="size-4.5" />
                    </span>
                    <div className="min-w-0 flex-1">
                      <div className="truncate text-[14px] font-semibold text-ink">
                        {harnessDisplayName(id, desc?.kind)}
                      </div>
                      <div className="truncate font-mono text-[11px] text-ink-3">
                        {id}
                        {desc?.default_effort ? ` · 默认思考强度 ${desc.default_effort}` : ""}
                      </div>
                    </div>
                    <CircuitStatePill state={cState} />
                  </div>

                  {isWarn && hh?.last_reason && (
                    <div className="flex items-start gap-2 rounded-[8px] bg-[var(--orange-tint)] px-3 py-2 text-[12px] text-[var(--orange)]">
                      <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
                      <span className="break-words">{hh.last_reason}</span>
                    </div>
                  )}

                  {models.length > 0 && (
                    <div className="flex flex-wrap gap-1.5">
                      {models.map((m) => (
                        <span
                          key={m}
                          className="rounded-[6px] bg-inset px-2 py-0.5 font-mono text-[11px] text-ink-2 ring-1 ring-line-soft"
                        >
                          {m}
                        </span>
                      ))}
                    </div>
                  )}
                </section>
              );
            })
          )}
        </div>
      )}

      {tab === "work" && (
        <div className="flex flex-col gap-4">
          <section className="ade-lift overflow-hidden">
            <header className="px-5 pt-4 pb-3">
              <h2 className="text-[15px] font-semibold tracking-tight text-ink">并发槽位容量</h2>
              <p className="mt-0.5 text-[12px] text-ink-2">
                控制该节点同时可运行的任务数；新节点按每 2 核 CPU / 4 GiB 内存自动初始化（上限 16），也可在此手动微调（1–64）。
              </p>
            </header>
            <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line px-5 py-3.5">
              <div className="min-w-0 flex-1 text-[12.5px] text-ink-2 tabular-nums">
                当前配置 <strong className="font-semibold text-ink">{node.capacity_slots}</strong> 槽位
                <span className="mx-1.5 text-ink-3">·</span>
                硬件推荐 <strong className="font-semibold text-ink">{recommendedSlots}</strong> 槽位
                <span className="mx-1.5 text-ink-3">·</span>
                正在运行 <strong className="font-semibold text-ink">{online ? node.active_slots : 0}</strong>
              </div>
              {!revoked && (
                <div className="flex flex-wrap items-center gap-2">
                  <div className="inline-flex items-center rounded-[8px] bg-card ring-1 ring-line">
                    <button
                      type="button"
                      aria-label="减少槽位"
                      disabled={updatingSlots || (draftValid && parsedDraft <= 1)}
                      onClick={() => stepDraft(-1)}
                      className="inline-flex size-7 items-center justify-center rounded-l-[8px] text-ink-2 hover:bg-hover hover:text-ink disabled:opacity-40"
                    >
                      <Minus className="size-3.5" />
                    </button>
                    <input
                      type="number"
                      min={1}
                      max={64}
                      aria-label="并发槽位上限"
                      value={slotDraft}
                      onChange={(e) => setSlotDraft(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" && draftChanged && !updatingSlots) {
                          void commitSlots(parsedDraft);
                        }
                      }}
                      className="w-12 bg-transparent text-center text-[13px] font-medium text-ink tabular-nums outline-none"
                    />
                    <button
                      type="button"
                      aria-label="增加槽位"
                      disabled={updatingSlots || (draftValid && parsedDraft >= 64)}
                      onClick={() => stepDraft(1)}
                      className="inline-flex size-7 items-center justify-center rounded-r-[8px] text-ink-2 hover:bg-hover hover:text-ink disabled:opacity-40"
                    >
                      <Plus className="size-3.5" />
                    </button>
                  </div>
                  <Button
                    type="button"
                    variant="primary"
                    size="xs"
                    disabled={!draftChanged || updatingSlots}
                    onClick={() => void commitSlots(parsedDraft)}
                  >
                    {updatingSlots ? "保存中…" : "保存"}
                  </Button>
                  {recommendedSlots > 0 && recommendedSlots !== node.capacity_slots && (
                    <Button
                      type="button"
                      variant="secondary"
                      size="xs"
                      disabled={updatingSlots}
                      onClick={() => void commitSlots(0)}
                    >
                      <RotateCcw className="size-3" />
                      按硬件推荐（{recommendedSlots}）
                    </Button>
                  )}
                </div>
              )}
            </div>
          </section>

          <section className="ade-lift overflow-hidden">
          <header className="px-5 pt-4 pb-3">
            <h2 className="text-[15px] font-semibold tracking-tight text-ink">
              已缓存 Git 裸镜像（{cachedKeys.length}）
            </h2>
            <p className="mt-0.5 text-[12px] text-ink-2">
              受管仓库在节点本地缓存裸仓库，执行任务时毫秒级拉起隔离 Worktree。
            </p>
          </header>
          {cachedKeys.length === 0 ? (
            <div className="border-t border-line px-5 py-6 text-[12.5px] text-ink-3">
              当前尚未在该节点缓存任何托管仓库镜像。
            </div>
          ) : (
            cachedKeys.map((key) => (
              <div key={key} className="flex items-center justify-between gap-3 border-t border-line px-5 py-3">
                <div className="min-w-0">
                  <div className="truncate font-mono text-[12.5px] text-ink">{key}</div>
                  <div className="text-[11.5px] text-ink-3">已缓存 · 可直接拉起隔离 Worktree</div>
                </div>
                <span className="rounded-[5px] bg-[var(--green-tint)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--green)]">
                  可用
                </span>
              </div>
            ))
          )}
          </section>
        </div>
      )}

      {tab === "access" && (
        <div className="flex flex-col gap-4">
          <section className="ade-lift overflow-hidden">
            <header className="px-5 pt-4 pb-3">
              <h2 className="text-[15px] font-semibold tracking-tight text-ink">调度标签与协议能力</h2>
              <p className="mt-0.5 text-[12px] text-ink-2">调度器根据标签与协议能力做确定性过滤。</p>
            </header>
            <div className="border-t border-line px-5 py-3">
              <div className="text-[12.5px] font-medium text-ink">节点标签</div>
              <div className="mt-2 flex flex-wrap gap-1.5">
                {Object.entries(node.labels ?? {}).length > 0 ? (
                  Object.entries(node.labels ?? {}).map(([k, v]) => (
                    <span
                      key={k}
                      className="rounded-[6px] bg-inset px-2 py-0.5 font-mono text-[11.5px] text-ink-2 ring-1 ring-line-soft"
                    >
                      {k}={v}
                    </span>
                  ))
                ) : (
                  <span className="text-[12px] text-ink-3">无自定义标签</span>
                )}
              </div>
            </div>
            <div className="border-t border-line px-5 py-3">
              <div className="text-[12.5px] font-medium text-ink">协议能力</div>
              <div className="mt-2 flex flex-wrap gap-1.5">
                {(node.capabilities ?? []).length > 0 ? (
                  (node.capabilities ?? []).map((c) => (
                    <span
                      key={c}
                      className="rounded-[6px] bg-inset px-2 py-0.5 font-mono text-[11.5px] text-ink-2 ring-1 ring-line-soft"
                    >
                      {c}
                    </span>
                  ))
                ) : (
                  <span className="text-[12px] text-ink-3">未上报扩展能力</span>
                )}
              </div>
            </div>
          </section>

          <section className="ade-lift overflow-hidden">
            <header className="px-5 pt-4 pb-3">
              <h2 className="text-[15px] font-semibold tracking-tight text-ink">节点生命周期</h2>
              <p className="mt-0.5 text-[12px] text-ink-2">
                吊销会立即踢断连接并拒绝重连；确认不再使用后可永久移除记录。
              </p>
            </header>
            {!revoked && (
              <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line px-5 py-3">
                <div className="min-w-0 flex-1">
                  <div className="text-[13px] font-medium text-ink">吊销节点凭据</div>
                  <div className="text-[12px] text-ink-3">
                    立即断开 WSS 长连接，拒绝后续重连，并将该节点的仓库绑定标为失效。
                  </div>
                </div>
                <Button
                  type="button"
                  variant="secondary"
                  size="xs"
                  disabled={revoking}
                  onClick={() => void onRevoke(node)}
                  className="text-[var(--red)]"
                >
                  <ShieldOff className="size-3" />
                  {revoking ? "吊销中…" : "吊销节点"}
                </Button>
              </div>
            )}
            <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line px-5 py-3">
              <div className="min-w-0 flex-1">
                <div className="text-[13px] font-medium text-ink">永久移除节点</div>
                <div className="text-[12px] text-ink-3">
                  {canRemove
                    ? "已满足移除条件：从 Hub 清理节点记录、凭据与失效绑定，并提供宿主机卸载命令。"
                    : "需先吊销或停止在线节点后，才允许执行永久移除。"}
                </div>
              </div>
              <Button
                type="button"
                variant="secondary"
                size="xs"
                disabled={!canRemove}
                onClick={() => onOpenRemove(node)}
                className="text-[var(--red)]"
              >
                <Trash2 className="size-3" />
                永久移除
              </Button>
            </div>
          </section>
        </div>
      )}

      {tab === "diagnostics" && (
        <section className="ade-lift overflow-hidden">
          <header className="flex items-start justify-between gap-3 px-5 pt-4 pb-3">
            <div>
              <h2 className="text-[15px] font-semibold tracking-tight text-ink">节点诊断信息</h2>
              <p className="mt-0.5 text-[12px] text-ink-2">工程排障细节收拢在此页，不干扰日常总览。</p>
            </div>
            <Button type="button" variant="secondary" size="xs" onClick={copyDiagnosticJSON}>
              <Copy className="size-3" />
              复制 JSON
            </Button>
          </header>
          <dl className="grid grid-cols-1 gap-x-5 gap-y-2.5 border-t border-line px-5 py-4 text-[13px] sm:grid-cols-[7.5rem_minmax(0,1fr)]">
            <dt className="text-ink-2">Node ID</dt>
            <dd className="select-all font-mono text-[12.5px] text-ink">{node.id}</dd>
            <dt className="text-ink-2">主机名</dt>
            <dd className="font-mono text-[12.5px] text-ink">{node.hostname || "未上报"}</dd>
            <dt className="text-ink-2">节点版本</dt>
            <dd className="flex flex-wrap items-center gap-1.5 font-mono text-[12.5px] text-ink">
              <span>
                {node.node_version || node.node_commit
                  ? formatVersionTag(node.node_version, node.node_commit)
                  : "旧版（未上报）"}
              </span>
              {hubCommit && node.node_commit && node.node_commit === hubCommit ? (
                <span className="rounded-[5px] bg-[var(--green-tint)] px-1.5 py-0.5 font-sans text-[11px] text-[var(--green)]">
                  与 Hub 一致
                </span>
              ) : hubCommit && node.node_commit ? (
                <span className="rounded-[5px] bg-inset px-1.5 py-0.5 font-sans text-[11px] text-ink-3">
                  能力兼容
                </span>
              ) : null}
            </dd>
            <dt className="text-ink-2">最近心跳</dt>
            <dd className="text-ink-2 tabular-nums">
              {node.last_heartbeat_at ? formatRelativeTime(node.last_heartbeat_at) : "—"}
            </dd>
            <dt className="text-ink-2">心跳采样</dt>
            <dd className="text-ink-2 tabular-nums">{node.vitals_series?.length ?? 0} 个内存点位</dd>
          </dl>
          <div className="border-t border-line px-5 py-3.5">
            <details className="group text-[12px] text-ink-3">
              <summary className="inline-flex cursor-pointer list-none items-center gap-1 hover:text-ink-2">
                <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" />
                <span>展开原始节点 JSON</span>
              </summary>
              <pre className="mt-2.5 max-h-60 overflow-auto rounded-[10px] bg-inset p-3 font-mono text-[11px] leading-relaxed text-ink-2">
                {JSON.stringify(node, null, 2)}
              </pre>
            </details>
          </div>
        </section>
      )}
    </div>
  );
}
