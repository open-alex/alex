import { AlertTriangle, ChevronRight } from "lucide-react";
import type { NodeDTO, SystemInfoDTO } from "../../api/client";
import { harnessDisplayName } from "../ade/HarnessIcons";
import { NodeIcon, type NodeIconStatus } from "../ade/NodeIcon";
import {
  foldNodeStatus,
  formatGiB,
  isHarnessTripped,
  isLocalNode,
  meterFillRatio,
  nodeHasCapability,
  nodeHostLine,
} from "../../lib/devices";

function tileStatusForFold(tone: "ok" | "warn" | "bad" | "off"): NodeIconStatus {
  switch (tone) {
    case "warn":
      return "warn";
    case "bad":
      return "err";
    case "off":
      return "offline";
    case "ok":
      return "none";
  }
}

function Sparkline({ values, color }: { values: number[]; color: string }) {
  if (values.length < 2) {
    return (
      <svg viewBox="0 0 100 26" preserveAspectRatio="none" aria-hidden className="mt-1.5 block h-5.5 w-full overflow-visible">
        <path d="M0,22 H100" stroke="var(--line)" strokeDasharray="2 3" fill="none" vectorEffect="non-scaling-stroke" />
      </svg>
    );
  }
  const d = values
    .map((v, i) => {
      const clamped = Math.min(1, Math.max(0, v));
      const x = (i / (values.length - 1)) * 100;
      const y = 3 + (1 - clamped) * 20;
      return `${i === 0 ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join("");
  return (
    <svg viewBox="0 0 100 26" preserveAspectRatio="none" aria-hidden className="mt-1.5 block h-5.5 w-full overflow-visible">
      <path d={d} fill="none" stroke={color} strokeWidth="1.6" strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
    </svg>
  );
}

interface NodeCardProps {
  node: NodeDTO;
  systemInfo: SystemInfoDTO | null;
  onOpen: (nodeId: string) => void;
}

export function NodeCard({ node, systemInfo, onOpen }: NodeCardProps) {
  const st = foldNodeStatus(node);
  const local = isLocalNode(node, systemInfo);
  const online = node.state === "online";
  const facts = nodeHostLine(node);
  const missingBrowse = online && !nodeHasCapability(node, "fs_browse");
  const gpu = node.labels?.gpu?.trim();

  const cpuRatio = online ? Math.min(1, Math.max(0, node.cpu_usage ?? 0)) : 0;
  const cpuMeter = meterFillRatio(cpuRatio);
  const slotFill =
    online && node.capacity_slots > 0 ? Math.min(1, node.active_slots / node.capacity_slots) : 0;

  const hasMemTotal = Boolean(node.mem_total_bytes && node.mem_total_bytes > 0);
  const memUsed =
    hasMemTotal && node.mem_free_bytes != null
      ? Math.max(0, node.mem_total_bytes! - node.mem_free_bytes)
      : 0;
  const memMeter = meterFillRatio(hasMemTotal && online ? memUsed / node.mem_total_bytes! : 0);

  const hasDiskTotal = Boolean(node.disk_total_bytes && node.disk_total_bytes > 0);
  const diskUsed =
    hasDiskTotal && node.disk_free_bytes != null
      ? Math.max(0, node.disk_total_bytes! - node.disk_free_bytes)
      : 0;
  const diskMeter = meterFillRatio(hasDiskTotal && online ? diskUsed / node.disk_total_bytes! : 0);

  const series = node.vitals_series ?? [];
  const cpuSeries = online ? series.map((p) => p.cpu_usage) : [];
  const memSeries = online ? series.map((p) => p.mem_ratio) : [];

  const unhealthyHarnesses = (node.harness_health ?? []).filter((h) => isHarnessTripped(h.state));
  const healthById = new Map((node.harness_health ?? []).map((h) => [h.harness_instance_id, h]));
  const descById = new Map((node.harness_descriptors ?? []).map((d) => [d.id, d]));
  const harnesses = node.harness_instances ?? [];
  const harnessSummary = harnesses
    .map((id) => {
      const label = harnessDisplayName(id, descById.get(id)?.kind);
      const hh = healthById.get(id);
      return hh && isHarnessTripped(hh.state) ? `${label}(限流)` : label;
    })
    .join(" · ");

  const railStyle =
    st.tone === "bad"
      ? { boxShadow: "inset 3px 0 0 var(--red), var(--lift)" }
      : st.tone === "warn"
        ? { boxShadow: "inset 3px 0 0 var(--orange), var(--lift)" }
        : undefined;

  const routeText = local
    ? "本机"
    : !online
      ? "离线"
      : (systemInfo?.public_url || "").startsWith("https://")
        ? "WSS · TLS"
        : "WSS";

  return (
    <article
      role="button"
      tabIndex={0}
      style={railStyle}
      onClick={() => onOpen(node.id)}
      onKeyDown={(ev) => {
        if (ev.key === "Enter" || ev.key === " ") {
          ev.preventDefault();
          onOpen(node.id);
        }
      }}
      className={`ade-lift-interactive flex min-w-0 cursor-pointer flex-col gap-3.5 overflow-hidden px-4.5 py-4 text-left outline-none focus-visible:ring-2 focus-visible:ring-accent ${
        !online ? "opacity-75" : ""
      }`}
    >
      <header className="flex min-w-0 items-start gap-3">
        <NodeIcon node={node} size={18} tile="md" status={tileStatusForFold(st.tone)} />
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <h3 className="truncate text-[15px] font-semibold tracking-tight text-ink">
              {node.name || node.id}
            </h3>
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
            {!st.quiet && (
              <span
                className={`inline-flex items-center gap-1 rounded-[5px] px-1.5 py-0.5 text-[11px] font-medium ${
                  st.tone === "bad"
                    ? "bg-[var(--red-tint)] text-[var(--red)]"
                    : st.tone === "warn"
                      ? "bg-[var(--orange-tint)] text-[var(--orange)]"
                      : "bg-inset text-ink-3"
                }`}
              >
                <span className="size-1.5 rounded-full bg-current" />
                {st.label}
              </span>
            )}
          </div>
          <div className="mt-0.5 truncate text-[12px] text-ink-2 tabular-nums">
            {facts || node.hostname || node.id}
          </div>
        </div>
      </header>

      {unhealthyHarnesses.length > 0 && online && (
        <div className="flex items-center gap-2 rounded-[8px] bg-[var(--orange-tint)] px-3 py-1.5 text-[12px] text-[var(--orange)]">
          <AlertTriangle className="size-3.5 shrink-0" />
          <span className="truncate">
            {unhealthyHarnesses
              .map((h) => harnessDisplayName(h.harness_instance_id, descById.get(h.harness_instance_id)?.kind))
              .join("、")}{" "}
            处于限流或熔断态，调度已自动避让。
          </span>
        </div>
      )}

      {missingBrowse && (
        <div className="flex items-center gap-2 rounded-[8px] bg-[var(--orange-tint)] px-3 py-1.5 text-[12px] text-[var(--orange)]">
          <AlertTriangle className="size-3.5 shrink-0" />
          <span className="truncate">运行旧版节点程序，缺少远程目录浏览能力。</span>
        </div>
      )}

      <div className="grid grid-cols-2 gap-x-4 gap-y-3 sm:grid-cols-4">
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="text-[11.5px] text-ink-2">槽位</span>
          <div className="text-[15.5px] leading-tight font-semibold text-ink tabular-nums">
            {online ? node.active_slots : "—"}
            <span className="ml-0.5 text-[12px] font-normal text-ink-3">/ {node.capacity_slots}</span>
          </div>
          <span className="truncate text-[11px] text-ink-3">
            {!online ? "离线" : node.active_slots > 0 ? "执行中" : "空闲"}
          </span>
          <div className="mt-2 h-1 overflow-hidden rounded-full bg-inset">
            <div
              className="h-full rounded-full bg-accent transition-[width] duration-300"
              style={{ width: `${Math.round(slotFill * 100)}%` }}
            />
          </div>
        </div>

        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="text-[11.5px] text-ink-2">CPU</span>
          <div className="text-[15.5px] leading-tight font-semibold text-ink tabular-nums">
            {online ? `${cpuMeter.pct}%` : "—"}
          </div>
          <span className="truncate text-[11px] text-ink-3 tabular-nums">
            {node.cpu_cores ? `${node.cpu_cores} 核` : "瞬时负载"}
          </span>
          {cpuSeries.length >= 2 ? (
            <Sparkline values={cpuSeries} color="var(--accent)" />
          ) : (
            <div className="mt-2 h-1 overflow-hidden rounded-full bg-inset">
              <div
                className={`h-full rounded-full transition-[width] duration-300 ${cpuMeter.toneClass}`}
                style={{ width: `${online ? cpuMeter.pct : 0}%` }}
              />
            </div>
          )}
        </div>

        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="text-[11.5px] text-ink-2">内存</span>
          <div
            className={`text-[15.5px] leading-tight font-semibold tabular-nums ${
              online && hasMemTotal ? "text-ink" : "text-ink-3"
            }`}
          >
            {online && hasMemTotal ? `${memMeter.pct}%` : "—"}
          </div>
          <span className="truncate text-[11px] text-ink-3 tabular-nums">
            {online && hasMemTotal
              ? `${formatGiB(memUsed)} / ${formatGiB(node.mem_total_bytes, 0)}`
              : node.mem_free_bytes
                ? `${formatGiB(node.mem_free_bytes)} 可用`
                : "—"}
          </span>
          {memSeries.length >= 2 ? (
            <Sparkline values={memSeries} color="var(--green)" />
          ) : (
            <div className="mt-2 h-1 overflow-hidden rounded-full bg-inset">
              <div
                className={`h-full rounded-full transition-[width] duration-300 ${memMeter.toneClass}`}
                style={{ width: `${online && hasMemTotal ? memMeter.pct : 0}%` }}
              />
            </div>
          )}
        </div>

        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="text-[11.5px] text-ink-2">磁盘</span>
          <div
            className={`text-[15.5px] leading-tight font-semibold tabular-nums ${
              online && hasDiskTotal ? "text-ink" : "text-ink-3"
            }`}
          >
            {online && hasDiskTotal ? `${diskMeter.pct}%` : "—"}
          </div>
          <span className="truncate text-[11px] text-ink-3 tabular-nums">
            {node.disk_free_bytes ? `${formatGiB(node.disk_free_bytes)} 可用` : "—"}
          </span>
          <div className="mt-2 h-1 overflow-hidden rounded-full bg-inset">
            <div
              className={`h-full rounded-full transition-[width] duration-300 ${diskMeter.toneClass}`}
              style={{ width: `${online && hasDiskTotal ? diskMeter.pct : 0}%` }}
            />
          </div>
        </div>
      </div>

      <footer className="mt-auto -mx-4.5 -mb-4 flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 border-t border-line px-4.5 py-2.5 text-[12px] text-ink-2">
        <span className="min-w-0 flex-1 truncate">
          {!online
            ? "节点当前离线"
            : node.active_slots > 0
              ? `${node.active_slots} 个运行中任务`
              : "当前无运行任务"}{" "}
          · {routeText}
        </span>
        <span className="inline-flex shrink-0 items-center gap-0.5 font-medium text-ink">
          详情
          <ChevronRight className="size-3.5 text-ink-3" />
        </span>
        <span className="w-full truncate text-[11.5px] text-ink-3">
          {harnesses.length > 0 ? `${harnesses.length} 个执行器 · ${harnessSummary}` : "暂未上报执行器"}
        </span>
      </footer>
    </article>
  );
}
