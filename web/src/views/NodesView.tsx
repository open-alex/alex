import { useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  ChevronRight,
  KeyRound,
  Menu,
  Network,
  Orbit,
  Plus,
  RefreshCw,
  Server,
  Shield,
  ShieldOff,
  X,
} from "lucide-react";
import {
  api,
  type HarnessDescriptorDTO,
  type HarnessHealthDTO,
  type NodeDTO,
  type SystemInfoDTO,
} from "../api/client";
import { HarnessIcon, harnessDisplayName } from "../components/ade/HarnessIcons";
import { NodeIcon, type NodeIconStatus } from "../components/ade/NodeIcon";
import { SlidingTabs, type SlidingTabItem } from "../components/ade/SlidingTabs";
import { CircuitStatePill } from "../components/ade/StatusPills";
import { Button } from "../components/beautifui/Button";
import CodeBlock from "../components/beautifui/CodeBlock";
import {
  classifyEndpointRoute,
  foldNodeStatus,
  formatGiB,
  formatHostLine,
  formatVersionTag,
  isLocalNode,
  meterFillRatio,
  nodeHasCapability,
  nodeHostLine,
} from "../lib/devices";
import { homeTilde } from "../lib/dirBrowse";
import { formatRelativeTime } from "../lib/topology";

type DevicesTab = "overview" | "hub" | "nodes";

interface NodesViewProps {
  nodes: NodeDTO[];
  onOpenMobileRail?: () => void;
  onRefresh: () => Promise<void>;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

interface AttentionItem {
  key: string;
  nodeId: string;
  nodeName: string;
  tone: "bad" | "warn";
  text: string;
  actionLabel: string;
}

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

export default function NodesView({
  nodes,
  onOpenMobileRail,
  onRefresh,
  onNotify,
}: NodesViewProps) {
  const [tab, setTab] = useState<DevicesTab>("overview");
  const [systemInfo, setSystemInfo] = useState<SystemInfoDTO | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const [selectedNodeId, setSelectedNodeId] = useState<string | null>(null);
  const [showAllAttention, setShowAllAttention] = useState(false);

  const [pairOpen, setPairOpen] = useState(false);
  const [nodeName, setNodeName] = useState("");
  const [pairCmd, setPairCmd] = useState("");
  const [pairExpiry, setPairExpiry] = useState("");
  const [creating, setCreating] = useState(false);
  const [revokingId, setRevokingId] = useState<string | null>(null);

  const loadSystem = useCallback(async () => {
    try {
      const info = await api.getSystemInfo();
      setSystemInfo(info);
    } catch {
      // Keep prior snapshot on transient error; Node list still renders cleanly.
    }
  }, []);

  useEffect(() => {
    void loadSystem();
  }, [loadSystem, nodes.length]);

  useEffect(() => {
    if (!selectedNodeId && !pairOpen) return;
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") {
        if (pairOpen && !creating) setPairOpen(false);
        else setSelectedNodeId(null);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [selectedNodeId, pairOpen, creating]);

  const handleRefreshAll = async () => {
    setRefreshing(true);
    try {
      await Promise.all([onRefresh(), loadSystem()]);
    } finally {
      setRefreshing(false);
    }
  };

  const handleCreatePair = async () => {
    const clean = nodeName.trim();
    if (!clean) return;
    setCreating(true);
    try {
      const res = await api.createPairingToken(clean, 600);
      const hubOrigin = window.location.origin || "http://127.0.0.1:9740";
      const safeId =
        clean
          .toLowerCase()
          .replace(/[^a-z0-9-]+/g, "-")
          .replace(/^-+|-+$/g, "") || "node-1";
      const cmd = `alex node \\\n  --node-id ${safeId} \\\n  --name ${JSON.stringify(clean)} \\\n  --hub-url ${hubOrigin} \\\n  --pair-token ${res.pairing_token}`;
      setPairCmd(cmd);
      setPairExpiry(res.expires_at);
      onNotify("success", `已为「${clean}」生成一次性配对命令（10 分钟有效）`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "生成配对命令失败");
    } finally {
      setCreating(false);
    }
  };

  const handleRevoke = async (node: NodeDTO) => {
    if (!window.confirm(`确认吊销节点「${node.name}」？节点将立即断开且其仓库绑定会标记为失效。`)) {
      return;
    }
    setRevokingId(node.id);
    try {
      await api.revokeNode(node.id);
      onNotify("info", `已吊销节点「${node.name}」`);
      setSelectedNodeId(null);
      await handleRefreshAll();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "吊销节点失败");
    } finally {
      setRevokingId(null);
    }
  };

  const activeNodes = useMemo(
    () =>
      [...nodes]
        .filter((n) => n.state !== "revoked")
        .sort((a, b) => {
          const la = isLocalNode(a, systemInfo) ? 0 : 1;
          const lb = isLocalNode(b, systemInfo) ? 0 : 1;
          if (la !== lb) return la - lb;
          return (a.name || a.id).localeCompare(b.name || b.id);
        }),
    [nodes, systemInfo],
  );
  const revokedNodes = useMemo(
    () => nodes.filter((n) => n.state === "revoked"),
    [nodes],
  );
  const localNode = useMemo(
    () => activeNodes.find((n) => isLocalNode(n, systemInfo)) ?? null,
    [activeNodes, systemInfo],
  );
  const selectedNode = useMemo(
    () => (selectedNodeId ? nodes.find((n) => n.id === selectedNodeId) ?? null : null),
    [nodes, selectedNodeId],
  );

  const hubCommit = systemInfo?.commit;
  const attentionItems = useMemo<AttentionItem[]>(() => {
    const list: AttentionItem[] = [];
    for (const n of activeNodes) {
      const st = foldNodeStatus(n);
      if (st.kind === "online") continue;
      if (st.kind === "circuit_open") {
        const isAllBad = st.tone === "bad";
        list.push({
          key: `${n.id}:circuit`,
          nodeId: n.id,
          nodeName: n.name || n.id,
          tone: isAllBad ? "bad" : "warn",
          text: isAllBad
            ? "全部执行器已熔断或降级，调度已暂停分配。"
            : "部分执行器熔断或限流，调度已自动避让。",
          actionLabel: "查看详情",
        });
      } else if (st.kind === "outdated") {
        list.push({
          key: `${n.id}:outdated`,
          nodeId: n.id,
          nodeName: n.name || n.id,
          tone: "warn",
          text: "运行旧版节点程序，缺少部分目录浏览或挂载能力。",
          actionLabel: "查看节点",
        });
      } else if (st.kind === "offline") {
        list.push({
          key: `${n.id}:offline`,
          nodeId: n.id,
          nodeName: n.name || n.id,
          tone: "warn",
          text: n.last_heartbeat_at
            ? `已离线（上次心跳 ${formatRelativeTime(n.last_heartbeat_at)}）。`
            : "当前未连接到 Hub。",
          actionLabel: "查看详情",
        });
      }
    }
    return list.sort((a, b) => (a.tone === "bad" ? 0 : 1) - (b.tone === "bad" ? 0 : 1));
  }, [activeNodes]);

  const onlineCount = activeNodes.filter((n) => n.state === "online").length;
  const usedSlots = activeNodes.reduce(
    (sum, n) => sum + (n.state === "online" ? n.active_slots : 0),
    0,
  );
  const totalSlots = activeNodes.reduce(
    (sum, n) => sum + (n.state === "online" ? n.capacity_slots : 0),
    0,
  );
  const outdatedCount = activeNodes.filter((n) => foldNodeStatus(n).kind === "outdated").length;
  const totalMirrors =
    systemInfo?.cached_mirrors_count ??
    activeNodes.reduce((sum, n) => sum + (n.cached_repo_keys?.length ?? 0), 0);

  const tabItems = useMemo<readonly SlidingTabItem<DevicesTab>[]>(
    () => [
      { id: "overview", label: "总览" },
      { id: "hub", label: "Hub" },
      {
        id: "nodes",
        label: (
          <span className="inline-flex items-center gap-1.5">
            <span>节点</span>
            <span className="tabular-nums text-[11px] text-ink-3">{activeNodes.length}</span>
          </span>
        ),
      },
    ],
    [activeNodes.length],
  );

  const hubEndpoints = useMemo(() => {
    const eps: { url: string; route: string }[] = [];
    const seen = new Set<string>();
    const add = (raw?: string) => {
      const s = (raw || "").trim();
      if (!s) return;
      const url = /^https?:\/\//i.test(s)
        ? s
        : s.startsWith(":")
          ? `http://127.0.0.1${s}`
          : `http://${s}`;
      if (seen.has(url)) return;
      seen.add(url);
      eps.push({ url, route: classifyEndpointRoute(url) });
    };
    add(systemInfo?.public_url);
    add(systemInfo?.listen_addr);
    if (eps.length === 0 && typeof window !== "undefined") {
      add(window.location.origin);
    }
    return eps;
  }, [systemInfo?.public_url, systemInfo?.listen_addr]);

  const hubHostLine = useMemo(() => {
    if (!systemInfo) return "";
    return formatHostLine({
      os: systemInfo.os,
      osVersion: systemInfo.os_version,
      arch: systemInfo.arch,
      cpuCores: systemInfo.cpu_cores,
      memTotalBytes: systemInfo.mem_total_bytes,
    });
  }, [systemInfo]);

  const slotRatio = totalSlots > 0 ? usedSlots / totalSlots : 0;
  const visibleAttention = showAllAttention ? attentionItems : attentionItems.slice(0, 4);
  const versionTag = formatVersionTag(systemInfo?.version, systemInfo?.commit);

  const openPairDialog = () => {
    setPairCmd("");
    setPairExpiry("");
    setNodeName("");
    setPairOpen(true);
  };

  const renderNodeCard = (node: NodeDTO) => {
    const st = foldNodeStatus(node);
    const local = isLocalNode(node, systemInfo);
    const facts = nodeHostLine(node);
    const online = node.state === "online";
    const missingBrowse = online && !nodeHasCapability(node, "fs_browse");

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

    const harnesses = node.harness_instances ?? [];
    const railStyle =
      st.tone === "bad"
        ? { boxShadow: "inset 3px 0 0 var(--red), var(--lift)" }
        : st.tone === "warn"
          ? { boxShadow: "inset 3px 0 0 var(--orange), var(--lift)" }
          : undefined;

    return (
      <article
        key={node.id}
        role="button"
        tabIndex={0}
        style={railStyle}
        onClick={() => setSelectedNodeId(node.id)}
        onKeyDown={(ev) => {
          if (ev.key === "Enter" || ev.key === " ") {
            ev.preventDefault();
            setSelectedNodeId(node.id);
          }
        }}
        className={`ade-lift-interactive flex min-w-0 cursor-pointer flex-col gap-3.5 overflow-hidden px-4.5 py-4 text-left outline-none focus-visible:ring-2 focus-visible:ring-accent ${
          !online ? "opacity-75" : ""
        }`}
      >
        <header className="flex min-w-0 items-start gap-3">
          <NodeIcon
            node={node}
            size={18}
            tile="md"
            status={tileStatusForFold(st.tone)}
          />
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
              {facts
                ? missingBrowse && !node.cpu_cores
                  ? `${facts} · 未上报硬件规格`
                  : facts
                : node.id}
            </div>
          </div>
        </header>

        {missingBrowse && (
          <div className="flex items-center gap-2 rounded-[8px] bg-[var(--orange-tint)] px-3 py-2 text-[12px] text-ink">
            <AlertTriangle className="size-3.5 shrink-0 text-[var(--orange)]" />
            <span className="truncate">旧版心跳缺少目录浏览能力，绑定目录时将回退手动输入。</span>
          </div>
        )}

        <div className="grid grid-cols-2 gap-x-4 gap-y-3 sm:grid-cols-4">
          <div className="flex min-w-0 flex-col gap-1">
            <span className="text-[12px] text-ink-2">槽位</span>
            <div className="text-[16px] leading-tight font-semibold text-ink tabular-nums">
              {online ? node.active_slots : "—"}
              <span className="ml-0.5 text-[12px] font-normal text-ink-3">
                / {node.capacity_slots}
              </span>
            </div>
            <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
              <div
                className="h-full rounded-full bg-accent transition-[width] duration-300"
                style={{ width: `${Math.round(slotFill * 100)}%` }}
              />
            </div>
            <span className="truncate text-[11px] text-ink-3">
              {!online ? "离线" : node.active_slots > 0 ? "运行中" : "空闲"}
            </span>
          </div>

          <div className="flex min-w-0 flex-col gap-1">
            <span className="text-[12px] text-ink-2">CPU</span>
            <div className="text-[16px] leading-tight font-semibold text-ink tabular-nums">
              {online ? `${cpuMeter.pct}%` : "—"}
            </div>
            <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
              <div
                className={`h-full rounded-full transition-[width] duration-300 ${cpuMeter.toneClass}`}
                style={{ width: `${online ? cpuMeter.pct : 0}%` }}
              />
            </div>
            <span className="truncate text-[11px] text-ink-3 tabular-nums">
              {node.cpu_cores ? `${node.cpu_cores} 核` : "瞬时负载"}
            </span>
          </div>

          <div className="flex min-w-0 flex-col gap-1">
            <span className="text-[12px] text-ink-2">内存</span>
            <div
              className={`text-[16px] leading-tight font-semibold tabular-nums ${
                online && hasMemTotal ? "text-ink" : "text-ink-3"
              }`}
            >
              {online && hasMemTotal ? `${memMeter.pct}%` : "—"}
            </div>
            <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
              <div
                className={`h-full rounded-full transition-[width] duration-300 ${memMeter.toneClass}`}
                style={{ width: `${online && hasMemTotal ? memMeter.pct : 0}%` }}
              />
            </div>
            <span className="truncate text-[11px] text-ink-3 tabular-nums">
              {online && hasMemTotal
                ? `${formatGiB(memUsed)} / ${formatGiB(node.mem_total_bytes, 0)}`
                : node.mem_free_bytes
                  ? `${formatGiB(node.mem_free_bytes)} 可用`
                  : "—"}
            </span>
          </div>

          <div className="flex min-w-0 flex-col gap-1">
            <span className="text-[12px] text-ink-2">磁盘</span>
            <div
              className={`text-[16px] leading-tight font-semibold tabular-nums ${
                online && hasDiskTotal ? "text-ink" : "text-ink-3"
              }`}
            >
              {online && hasDiskTotal ? `${diskMeter.pct}%` : "—"}
            </div>
            <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
              <div
                className={`h-full rounded-full transition-[width] duration-300 ${diskMeter.toneClass}`}
                style={{ width: `${online && hasDiskTotal ? diskMeter.pct : 0}%` }}
              />
            </div>
            <span className="truncate text-[11px] text-ink-3 tabular-nums">
              {node.disk_free_bytes ? `${formatGiB(node.disk_free_bytes)} 可用` : "—"}
            </span>
          </div>
        </div>

        <footer className="mt-auto -mx-4.5 -mb-4 flex min-w-0 items-center justify-between gap-3 border-t border-line px-4.5 py-2.5 text-[12px] text-ink-2">
          <span className="min-w-0 truncate">
            {harnesses.length > 0
              ? `${harnesses.length} 个执行器 · ${harnesses.join("、")}`
              : "暂未上报执行器"}
          </span>
          <span className="inline-flex shrink-0 items-center gap-0.5 text-ink">
            详情
            <ChevronRight className="size-3.5 text-ink-3" />
          </span>
        </footer>
      </article>
    );
  };

  return (
    <div className="flex h-full min-w-0 flex-1 flex-col overflow-hidden bg-page">
      {/* Mobile Header (single primary CTA to avoid duplicating desktop toolbar button) */}
      <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-line bg-page px-3.5 md:hidden">
        <div className="flex min-w-0 items-center gap-2">
          {onOpenMobileRail && (
            <button
              type="button"
              aria-label="打开导航"
              onClick={onOpenMobileRail}
              className="inline-flex size-7 items-center justify-center rounded-lg text-ink-2 hover:bg-hover hover:text-ink"
            >
              <Menu className="size-4" />
            </button>
          )}
          <span className="truncate text-[14px] font-semibold text-ink">Hub 与节点</span>
        </div>
        <Button type="button" variant="primary" size="xs" onClick={openPairDialog}>
          <Plus className="size-3" />
          配对节点
        </Button>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden">
        <div className="mx-auto w-full max-w-[1040px] px-4 pt-4 pb-12 sm:px-8 sm:pt-7">
          {/* Desktop / Tablet Title Row */}
          <div className="flex flex-wrap items-start justify-between gap-3 pb-4 sm:pb-6">
            <div className="min-w-0 flex-1">
              <h1 className="text-[20px] leading-tight font-semibold tracking-tight text-ink sm:text-[26px]">
                Hub 与节点
              </h1>
              <div className="mt-1.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[12.5px] text-ink-2 tabular-nums">
                <Network className="size-3.5 shrink-0 text-ink-3" />
                <span>{systemInfo?.hub_id || "default"}</span>
                <span className="text-ink-3">·</span>
                <span className="font-mono text-[12px]">{versionTag}</span>
                <span className="text-ink-3">·</span>
                <span>{onlineCount} 台在线</span>
                <span className="text-ink-3">·</span>
                <span>
                  {usedSlots} / {totalSlots} 槽位
                </span>
              </div>
            </div>
            <div className="hidden shrink-0 items-center gap-2 md:inline-flex">
              <Button
                type="button"
                variant="secondary"
                size="sm"
                disabled={refreshing}
                onClick={() => void handleRefreshAll()}
              >
                <RefreshCw className={`size-3.5 ${refreshing ? "animate-spin" : ""}`} />
                刷新
              </Button>
              <Button type="button" variant="primary" size="sm" onClick={openPairDialog}>
                <Plus className="size-3.5" />
                配对新节点
              </Button>
            </div>
          </div>

          <div className="mb-4 sm:mb-6">
            <SlidingTabs
              items={tabItems}
              value={tab}
              onChange={setTab}
              variant="segmented"
            />
          </div>

          {tab === "overview" && (
            <>
              {attentionItems.length > 0 && (
                <div
                  className={`mb-5 rounded-[12px] p-1 ${
                    attentionItems.some((i) => i.tone === "bad")
                      ? "bg-[var(--red-tint)] shadow-[inset_0_0_0_1px_color-mix(in_oklch,var(--red)_25%,transparent)]"
                      : "bg-[var(--orange-tint)] shadow-[inset_0_0_0_1px_color-mix(in_oklch,var(--orange)_25%,transparent)]"
                  }`}
                >
                  {visibleAttention.map((item) => (
                    <div
                      key={item.key}
                      className="flex items-center justify-between gap-3 rounded-[8px] px-3 py-2 text-[12.5px]"
                    >
                      <div className="flex min-w-0 items-center gap-2 text-ink">
                        <AlertTriangle
                          className={`size-3.5 shrink-0 ${
                            item.tone === "bad" ? "text-[var(--red)]" : "text-[var(--orange)]"
                          }`}
                        />
                        <span className="truncate">
                          <strong className="font-semibold">{item.nodeName}</strong> {item.text}
                        </span>
                      </div>
                      <button
                        type="button"
                        onClick={() => setSelectedNodeId(item.nodeId)}
                        className={`shrink-0 text-[12px] font-medium hover:underline ${
                          item.tone === "bad" ? "text-[var(--red)]" : "text-[var(--orange)]"
                        }`}
                      >
                        {item.actionLabel}
                      </button>
                    </div>
                  ))}
                  {attentionItems.length > 4 && (
                    <button
                      type="button"
                      onClick={() => setShowAllAttention((v) => !v)}
                      className="w-full px-3 py-1 text-left text-[11.5px] text-ink-2 hover:text-ink"
                    >
                      {showAllAttention ? "收起" : `展开其余 ${attentionItems.length - 4} 项`}
                    </button>
                  )}
                </div>
              )}

              <div className="mb-6 grid grid-cols-3 gap-2 sm:gap-3.5">
                <div className="ade-lift flex flex-col gap-1.5 p-3 sm:px-4.5 sm:py-4">
                  <span className="truncate text-[12px] text-ink-2">运行槽位</span>
                  <div className="text-[17px] leading-tight font-semibold text-ink tabular-nums sm:text-[21px]">
                    {usedSlots}
                    <span className="ml-1 text-[12px] font-normal text-ink-3">/ {totalSlots}</span>
                  </div>
                  <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
                    <div
                      className="h-full rounded-full bg-accent transition-[width] duration-300"
                      style={{ width: `${Math.round(slotRatio * 100)}%` }}
                    />
                  </div>
                  <span className="truncate text-[11.5px] text-ink-3">
                    {usedSlots > 0 ? "正在执行" : "当前空闲"}
                  </span>
                </div>

                <div className="ade-lift flex flex-col gap-1.5 p-3 sm:px-4.5 sm:py-4">
                  <span className="truncate text-[12px] text-ink-2">在线节点</span>
                  <div className="text-[17px] leading-tight font-semibold text-ink tabular-nums sm:text-[21px]">
                    {onlineCount}
                    <span className="ml-1 text-[12px] font-normal text-ink-3">
                      / {activeNodes.length}
                    </span>
                  </div>
                  <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
                    <div
                      className="h-full rounded-full bg-ink/70 transition-[width] duration-300"
                      style={{
                        width: `${activeNodes.length > 0 ? Math.round((onlineCount / activeNodes.length) * 100) : 0}%`,
                      }}
                    />
                  </div>
                  <span className="truncate text-[11.5px] text-ink-3">
                    {outdatedCount > 0 ? `${outdatedCount} 台需更新` : "全部就绪"}
                  </span>
                </div>

                <div className="ade-lift flex flex-col gap-1.5 p-3 sm:px-4.5 sm:py-4">
                  <span className="truncate text-[12px] text-ink-2">空间与镜像</span>
                  <div className="text-[17px] leading-tight font-semibold text-ink tabular-nums sm:text-[21px]">
                    {systemInfo?.spaces_count ?? "—"}
                    <span className="ml-1 text-[12px] font-normal text-ink-3">空间</span>
                  </div>
                  <div className="mt-0.5 h-1 overflow-hidden rounded-full bg-inset">
                    <div
                      className="h-full rounded-full bg-ink/70"
                      style={{ width: totalMirrors > 0 ? "50%" : "0%" }}
                    />
                  </div>
                  <span className="truncate text-[11.5px] text-ink-3 tabular-nums">
                    {totalMirrors} 份裸镜像
                  </span>
                </div>
              </div>

              <div className="mb-2.5 flex items-center justify-between gap-2 px-0.5">
                <span className="text-[12px] font-medium text-ink-3 tabular-nums">
                  执行节点 {activeNodes.length}
                </span>
                <span className="text-[11.5px] text-ink-3">在线状态静默展示，仅异常标色</span>
              </div>
              {activeNodes.length === 0 ? (
                <div className="ade-lift flex flex-col items-center gap-2.5 px-6 py-12 text-center">
                  <Server className="size-6 text-ink-3" strokeWidth={1.5} />
                  <p className="text-[13.5px] font-medium text-ink">还没有配对执行节点</p>
                  <p className="text-[12.5px] text-ink-3">
                    点击右上角「配对新节点」生成一次性口令以接入 Mac 或 Linux 主机。
                  </p>
                </div>
              ) : (
                <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                  {activeNodes.map(renderNodeCard)}
                </div>
              )}
            </>
          )}

          {tab === "nodes" && (
            <div className="flex flex-col gap-5">
              {activeNodes.length === 0 ? (
                <div className="ade-lift px-6 py-12 text-center text-[13px] text-ink-3">
                  暂无活跃执行节点。
                </div>
              ) : (
                <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                  {activeNodes.map(renderNodeCard)}
                </div>
              )}
              {revokedNodes.length > 0 && (
                <details className="group text-[12.5px] text-ink-3">
                  <summary className="inline-flex cursor-pointer list-none items-center gap-1.5 hover:text-ink-2">
                    <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" />
                    <span>已吊销节点（{revokedNodes.length}）</span>
                  </summary>
                  <div className="mt-3 grid grid-cols-1 gap-3 lg:grid-cols-2">
                    {revokedNodes.map((n) => (
                      <div
                        key={n.id}
                        className="ade-lift flex items-center justify-between gap-3 px-4 py-3 opacity-60"
                      >
                        <div className="flex min-w-0 items-center gap-2.5">
                          <NodeIcon node={n} size={16} tile="sm" status="offline" />
                          <div className="min-w-0">
                            <div className="truncate text-[13px] font-medium text-ink line-through">
                              {n.name || n.id}
                            </div>
                            <div className="truncate font-mono text-[11px] text-ink-3">{n.id}</div>
                          </div>
                        </div>
                        <span className="rounded-[5px] bg-inset px-1.5 py-0.5 text-[11px] text-ink-3">
                          已吊销
                        </span>
                      </div>
                    ))}
                  </div>
                </details>
              )}
            </div>
          )}

          {tab === "hub" && (
            <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-[minmax(0,1.25fr)_minmax(0,1fr)]">
              <div className="flex min-w-0 flex-col gap-4">
                <section className="ade-lift overflow-hidden">
                  <header className="flex items-start gap-3 px-5 pt-4 pb-3">
                    <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
                      <Orbit className="size-4" strokeWidth={1.65} />
                    </span>
                    <div className="min-w-0 flex-1">
                      <h2 className="text-[15px] font-semibold tracking-tight text-ink">中心 Hub</h2>
                      <p className="mt-0.5 text-[12px] text-ink-2">
                        负责会话状态、空间隔离、拓扑调度与跨主机产物中转。
                      </p>
                    </div>
                    <span className="inline-flex shrink-0 items-center gap-1 rounded-[5px] bg-[var(--green-tint)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--green)]">
                      <span className="size-1.5 rounded-full bg-current" />
                      运行中
                    </span>
                  </header>
                  <div className="px-5 pt-1 pb-4.5">
                    <dl className="grid grid-cols-1 gap-x-5 gap-y-2.5 text-[13px] sm:grid-cols-[7.5rem_minmax(0,1fr)]">
                      <dt className="text-ink-2">版本</dt>
                      <dd className="min-w-0 font-mono text-[12.5px] text-ink">{versionTag}</dd>
                      <dt className="text-ink-2">访问地址</dt>
                      <dd className="flex min-w-0 flex-col gap-1.5">
                        {hubEndpoints.map((ep) => (
                          <div key={ep.url} className="flex flex-wrap items-center gap-1.5">
                            <span className="break-all font-mono text-[12px] text-ink">
                              {ep.url}
                            </span>
                            {ep.route && (
                              <span className="rounded-[5px] bg-inset px-1.5 py-0.5 text-[11px] font-medium text-ink-2">
                                {ep.route}
                              </span>
                            )}
                          </div>
                        ))}
                      </dd>
                      <dt className="text-ink-2">Hub ID</dt>
                      <dd className="min-w-0 font-mono text-[12.5px] text-ink">
                        {systemInfo?.hub_id || "default"}
                      </dd>
                      {hubHostLine && (
                        <>
                          <dt className="text-ink-2">运行主机</dt>
                          <dd className="min-w-0 text-ink tabular-nums">{hubHostLine}</dd>
                        </>
                      )}
                      {systemInfo?.data_dir && (
                        <>
                          <dt className="text-ink-2">数据目录</dt>
                          <dd
                            title={systemInfo.data_dir}
                            className="min-w-0 break-all font-mono text-[12px] text-ink-2"
                          >
                            {homeTilde(systemInfo.data_dir)}
                          </dd>
                        </>
                      )}
                      {systemInfo?.started_at && (
                        <>
                          <dt className="text-ink-2">启动于</dt>
                          <dd className="min-w-0 text-ink-2 tabular-nums">
                            {formatRelativeTime(systemInfo.started_at)}
                          </dd>
                        </>
                      )}
                    </dl>

                    {systemInfo && (
                      <details className="group mt-3.5 border-t border-line-soft pt-3 text-[12px] text-ink-3">
                        <summary className="inline-flex cursor-pointer list-none items-center gap-1 hover:text-ink-2">
                          <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" />
                          诊断信息与原始 JSON
                        </summary>
                        <pre className="mt-2 max-h-48 overflow-auto rounded-[10px] bg-inset p-3 font-mono text-[11px] leading-relaxed text-ink-2">
                          {JSON.stringify(systemInfo, null, 2)}
                        </pre>
                      </details>
                    )}
                  </div>
                </section>

                {localNode && (
                  <section className="ade-lift overflow-hidden">
                    <header className="flex items-start gap-3 px-5 pt-4 pb-3">
                      <NodeIcon node={localNode} size={16} tile="sm" />
                      <div className="min-w-0 flex-1">
                        <h2 className="text-[15px] font-semibold tracking-tight text-ink">
                          同机节点
                        </h2>
                        <p className="mt-0.5 text-[12px] text-ink-2">
                          与当前 Hub 部署在同一台宿主机上，调度延迟最低。
                        </p>
                      </div>
                    </header>
                    <button
                      type="button"
                      onClick={() => setSelectedNodeId(localNode.id)}
                      className="flex w-full items-center justify-between gap-3 border-t border-line px-5 py-3 text-left transition-colors hover:bg-hover"
                    >
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5 text-[13.5px] font-medium text-ink">
                          <span className="truncate">{localNode.name || localNode.id}</span>
                          <span className="rounded-[5px] bg-inset px-1.5 py-0.5 text-[11px] text-ink-2">
                            本机
                          </span>
                        </div>
                        <div className="mt-0.5 truncate font-mono text-[11.5px] text-ink-3 tabular-nums">
                          {localNode.id} · {localNode.active_slots} / {localNode.capacity_slots} 槽位 · 已缓存{" "}
                          {localNode.cached_repo_keys?.length ?? 0} 份镜像
                        </div>
                      </div>
                      <ChevronRight className="size-4 shrink-0 text-ink-3" />
                    </button>
                  </section>
                )}
              </div>

              <div className="flex min-w-0 flex-col gap-4">
                <section className="ade-lift overflow-hidden">
                  <header className="flex items-start gap-3 px-5 pt-4 pb-3">
                    <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
                      <KeyRound className="size-4" strokeWidth={1.65} />
                    </span>
                    <div className="min-w-0 flex-1">
                      <h2 className="text-[15px] font-semibold tracking-tight text-ink">
                        节点接入
                      </h2>
                      <p className="mt-0.5 text-[12px] text-ink-2">
                        节点通过出站 WebSocket 连接 Hub，无需暴露端口。
                      </p>
                    </div>
                  </header>
                  <div className="flex items-center justify-between gap-3 border-t border-line px-5 py-3">
                    <div className="min-w-0">
                      <div className="text-[13px] font-medium text-ink">一次性配对口令</div>
                      <div className="text-[12px] text-ink-3">
                        在目标机器运行后换取可吊销的独立凭据
                      </div>
                    </div>
                    <Button type="button" variant="secondary" size="xs" onClick={openPairDialog}>
                      生成命令
                    </Button>
                  </div>
                  <div className="border-t border-line px-5 py-3">
                    <div className="text-[13px] font-medium text-ink">跨主机产物中转</div>
                    <div className="text-[12px] text-ink-3">
                      单文件上限 16 MiB · SHA-256 校验 · 同空间直通留审计
                    </div>
                  </div>
                </section>

                <section className="ade-lift overflow-hidden">
                  <header className="flex items-start gap-3 px-5 pt-4 pb-3">
                    <span className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] bg-inset text-ink-2">
                      <Shield className="size-4" strokeWidth={1.65} />
                    </span>
                    <div className="min-w-0 flex-1">
                      <h2 className="text-[15px] font-semibold tracking-tight text-ink">
                        目录与安全边界
                      </h2>
                      <p className="mt-0.5 text-[12px] text-ink-2">
                        目录浏览与执行隔离默认生效。
                      </p>
                    </div>
                  </header>
                  <div className="border-t border-line px-5 py-3">
                    <div className="text-[13px] font-medium text-ink">普通目录写互斥</div>
                    <div className="text-[12px] text-ink-3">
                      多只读并发；同路径读写任务串行排队，解绑永不删文件
                    </div>
                  </div>
                  <div className="border-t border-line px-5 py-3">
                    <div className="text-[13px] font-medium text-ink">敏感宿主机目录屏蔽</div>
                    <div className="text-[12px] text-ink-3">
                      自动拦截密钥、系统目录与 Alex 内部数据根
                    </div>
                  </div>
                </section>
              </div>
            </div>
          )}
        </div>
      </div>

      {/* Node Detail Slide-over Drawer */}
      {selectedNode && (() => {
        const st = foldNodeStatus(selectedNode);
        const healthByHarness = new Map<string, HarnessHealthDTO>();
        for (const h of selectedNode.harness_health ?? []) {
          healthByHarness.set(h.harness_instance_id, h);
        }
        const descByHarness = new Map<string, HarnessDescriptorDTO>();
        for (const d of selectedNode.harness_descriptors ?? []) {
          descByHarness.set(d.id, d);
        }
        const harnesses = selectedNode.harness_instances ?? [];
        const cachedKeys = selectedNode.cached_repo_keys ?? [];
        const facts = nodeHostLine(selectedNode);
        return (
          <div
            className="fixed inset-0 z-50 flex justify-end bg-black/28 backdrop-blur-[4px] dark:bg-black/55"
            onMouseDown={(ev) => {
              if (ev.target === ev.currentTarget) setSelectedNodeId(null);
            }}
          >
            <aside
              role="dialog"
              aria-modal="true"
              className="flex h-full w-full max-w-[440px] flex-col bg-surface shadow-overlay"
            >
              <header className="flex items-start justify-between gap-3 border-b border-line-soft px-5 py-4">
                <div className="flex min-w-0 items-center gap-3">
                  <NodeIcon
                    node={selectedNode}
                    size={18}
                    tile="md"
                    status={tileStatusForFold(st.tone)}
                  />
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <h2 className="truncate text-[15.5px] font-semibold text-ink">
                        {selectedNode.name || selectedNode.id}
                      </h2>
                      <span
                        className={`rounded-[5px] px-1.5 py-0.5 text-[11px] font-medium ${
                          st.tone === "ok"
                            ? "bg-[var(--green-tint)] text-[var(--green)]"
                            : st.tone === "bad"
                              ? "bg-[var(--red-tint)] text-[var(--red)]"
                              : st.tone === "warn"
                                ? "bg-[var(--orange-tint)] text-[var(--orange)]"
                                : "bg-inset text-ink-3"
                        }`}
                      >
                        {st.label}
                      </span>
                    </div>
                    <p className="mt-0.5 truncate text-[12px] text-ink-3 tabular-nums">
                      {facts || selectedNode.id}
                    </p>
                  </div>
                </div>
                <button
                  type="button"
                  aria-label="关闭节点详情"
                  onClick={() => setSelectedNodeId(null)}
                  className="inline-flex size-7 items-center justify-center rounded-lg text-ink-3 hover:bg-hover hover:text-ink"
                >
                  <X className="size-4" />
                </button>
              </header>

              <div className="flex flex-1 flex-col gap-5 overflow-y-auto px-5 py-5">
                <dl className="grid grid-cols-[6.5rem_minmax(0,1fr)] gap-x-4 gap-y-2 text-[12.5px]">
                  <dt className="text-ink-3">主机名</dt>
                  <dd className="truncate font-mono text-[12px] text-ink">
                    {selectedNode.hostname || "未上报"}
                  </dd>
                  <dt className="text-ink-3">节点版本</dt>
                  <dd className="flex min-w-0 flex-wrap items-center gap-1.5 font-mono text-[12px] text-ink">
                    <span>
                      {selectedNode.node_version || selectedNode.node_commit
                        ? formatVersionTag(selectedNode.node_version, selectedNode.node_commit)
                        : "旧版（未上报）"}
                    </span>
                    {hubCommit &&
                      selectedNode.node_commit &&
                      selectedNode.node_commit !== hubCommit && (
                        <span className="font-sans text-[11px] text-ink-3">能力兼容</span>
                      )}
                  </dd>
                  <dt className="text-ink-3">最近心跳</dt>
                  <dd className="text-ink-2 tabular-nums">
                    {selectedNode.last_heartbeat_at
                      ? formatRelativeTime(selectedNode.last_heartbeat_at)
                      : "—"}
                  </dd>
                  <dt className="text-ink-3">目录浏览</dt>
                  <dd className="text-ink-2">
                    {nodeHasCapability(selectedNode, "fs_browse")
                      ? "支持远程浏览与自动识别"
                      : "不支持（需升级节点二进制）"}
                  </dd>
                </dl>

                <div className="flex flex-col gap-2">
                  <h3 className="text-[12px] font-medium text-ink-3">
                    执行器与熔断状态（{harnesses.length}）
                  </h3>
                  {harnesses.length === 0 ? (
                    <div className="rounded-[10px] bg-inset px-3 py-2.5 text-[12px] text-ink-3">
                      暂未上报可用执行器。
                    </div>
                  ) : (
                    <div className="flex flex-col gap-1.5">
                      {harnesses.map((h) => {
                        const hh = healthByHarness.get(h);
                        const desc = descByHarness.get(h);
                        const cState = hh?.state || "healthy";
                        const modelCount = desc?.available_models?.length ?? 0;
                        return (
                          <div
                            key={h}
                            className="flex flex-wrap items-center justify-between gap-2 rounded-[10px] bg-inset px-3 py-2 text-[12px]"
                          >
                            <div className="flex min-w-0 items-center gap-2">
                              <HarnessIcon id={h} kind={desc?.kind} className="size-4.5" />
                              <div className="min-w-0">
                                <div className="truncate font-medium text-ink">
                                  {harnessDisplayName(h, desc?.kind)}
                                </div>
                                {modelCount > 0 && (
                                  <div className="truncate text-[11px] text-ink-3 tabular-nums">
                                    {modelCount} 个模型
                                  </div>
                                )}
                              </div>
                            </div>
                            <CircuitStatePill state={cState} />
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>

                {cachedKeys.length > 0 && (
                  <div className="flex flex-col gap-1.5">
                    <h3 className="text-[12px] font-medium text-ink-3">
                      已缓存裸镜像（{cachedKeys.length}）
                    </h3>
                    <div className="flex flex-wrap gap-1.5">
                      {cachedKeys.map((k) => (
                        <span
                          key={k}
                          className="rounded-[6px] bg-inset px-2 py-0.5 font-mono text-[11.5px] text-ink-2"
                        >
                          {k}
                        </span>
                      ))}
                    </div>
                  </div>
                )}

                <details className="group text-[12px] text-ink-3">
                  <summary className="inline-flex cursor-pointer list-none items-center gap-1 hover:text-ink-2">
                    <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" />
                    诊断信息与原始 JSON
                  </summary>
                  <div className="mt-2 space-y-2 rounded-[10px] bg-inset p-3">
                    <div className="flex items-center justify-between gap-2 font-mono text-[11px]">
                      <span className="text-ink-3">node_id</span>
                      <span className="select-all text-ink">{selectedNode.id}</span>
                    </div>
                    <pre className="max-h-52 overflow-auto font-mono text-[11px] leading-relaxed text-ink-2">
                      {JSON.stringify(
                        {
                          capabilities: selectedNode.capabilities ?? [],
                          labels: selectedNode.labels ?? {},
                          cached_repo_keys: cachedKeys,
                        },
                        null,
                        2,
                      )}
                    </pre>
                  </div>
                </details>
              </div>

              {selectedNode.state !== "revoked" && (
                <footer className="flex items-center justify-between gap-2 border-t border-line-soft px-5 py-3">
                  <span className="text-[11.5px] text-ink-3">吊销后节点需重新配对</span>
                  <Button
                    type="button"
                    variant="secondary"
                    size="xs"
                    disabled={revokingId === selectedNode.id}
                    onClick={() => void handleRevoke(selectedNode)}
                    className="text-[var(--red)]"
                  >
                    <ShieldOff className="size-3" />
                    {revokingId === selectedNode.id ? "吊销中…" : "吊销节点"}
                  </Button>
                </footer>
              )}
            </aside>
          </div>
        );
      })()}

      {/* Pair New Node Modal (Bottom Sheet on mobile) */}
      {pairOpen && (
        <div
          className="ade-sheet-backdrop fixed inset-0 z-50 flex items-center justify-center bg-black/28 p-4 backdrop-blur-[5px] dark:bg-black/58"
          onMouseDown={(ev) => {
            if (ev.target === ev.currentTarget && !creating) setPairOpen(false);
          }}
        >
          <div
            role="dialog"
            aria-modal="true"
            className="ade-sheet-dialog flex w-full max-w-[490px] flex-col overflow-hidden rounded-2xl bg-surface shadow-overlay"
          >
            <div className="ade-sheet-grip" />
            <header className="flex items-start justify-between gap-3 px-5 pt-4.5 pb-3">
              <div>
                <h2 className="text-[16px] font-semibold text-ink">配对新节点</h2>
                <p className="mt-0.5 text-[12.5px] text-ink-2">
                  生成一次性配对口令，在目标主机运行后换取独立可吊销凭据。
                </p>
              </div>
              <button
                type="button"
                disabled={creating}
                onClick={() => setPairOpen(false)}
                aria-label="关闭"
                className="inline-flex size-7 items-center justify-center rounded-lg text-ink-3 hover:bg-hover hover:text-ink"
              >
                <X className="size-4" />
              </button>
            </header>
            <div className="flex flex-col gap-3 px-5 pb-5">
              <div className="flex flex-col gap-2 sm:flex-row">
                <input
                  type="text"
                  value={nodeName}
                  onChange={(ev) => setNodeName(ev.target.value)}
                  onKeyDown={(ev) => {
                    if (ev.key === "Enter") {
                      ev.preventDefault();
                      void handleCreatePair();
                    }
                  }}
                  placeholder="节点显示名（如 Mac Studio、Linux GPU）"
                  className="h-9 flex-1 rounded-[8px] border border-line-strong bg-inset px-3 text-[13px] text-ink outline-none placeholder:text-ink-3 focus:border-ink-2 focus:bg-surface"
                />
                <Button
                  type="button"
                  variant="primary"
                  size="sm"
                  disabled={!nodeName.trim() || creating}
                  onClick={() => void handleCreatePair()}
                >
                  {creating ? "生成中…" : "生成命令"}
                </Button>
              </div>
              {pairCmd && (
                <div className="flex flex-col gap-1.5">
                  <CodeBlock
                    filename="在目标主机执行（一次性口令，请勿提交到仓库）"
                    lines={pairCmd.split("\n")}
                    code={pairCmd}
                  />
                  {pairExpiry && (
                    <p className="text-[11.5px] text-ink-3 tabular-nums">
                      有效期至{" "}
                      {new Date(pairExpiry).toLocaleTimeString([], {
                        hour: "2-digit",
                        minute: "2-digit",
                      })}
                    </p>
                  )}
                </div>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
