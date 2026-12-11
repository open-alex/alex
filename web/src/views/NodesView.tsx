import { useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  ChevronRight,
  Menu,
  Network,
  PanelLeft,
  Plus,
  RefreshCw,
  Server,
  Trash2,
  X,
} from "lucide-react";
import {
  api,
  type ChannelInstanceDTO,
  type NodeDTO,
  type SystemInfoDTO,
} from "../api/client";
import { NodeIcon } from "../components/ade/NodeIcon";
import { SlidingTabs, type SlidingTabItem } from "../components/ade/SlidingTabs";
import { Button } from "../components/beautifui/Button";
import CodeBlock from "../components/beautifui/CodeBlock";
import { DeviceMap } from "../components/devices/DeviceMap";
import { HubTabView } from "../components/devices/HubTabView";
import { NodeCard } from "../components/devices/NodeCard";
import { NodeDetailView, type NodeDetailTab } from "../components/devices/NodeDetailView";
import { isImeComposing } from "../lib/keyboard";
import {
  foldNodeStatus,
  formatVersionTag,
  isHarnessTripped,
  isLocalNode,
  isNodeRevoked,
} from "../lib/devices";
import { formatRelativeTime } from "../lib/topology";

type DevicesTab = "overview" | "hub" | "nodes";

interface NodesViewProps {
  nodes: NodeDTO[];
  onOpenMobileRail?: () => void;
  showSidebarToggle?: boolean;
  onExpandSidebar?: () => void;
  onRefresh: () => Promise<void>;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

interface AttentionItem {
  key: string;
  tone: "bad" | "warn";
  text: string;
  actionLabel: string;
  onAction: () => void;
}

export default function NodesView({
  nodes,
  onOpenMobileRail,
  showSidebarToggle = false,
  onExpandSidebar,
  onRefresh,
  onNotify,
}: NodesViewProps) {
  const [tab, setTab] = useState<DevicesTab>("overview");
  const [systemInfo, setSystemInfo] = useState<SystemInfoDTO | null>(null);
  const [channels, setChannels] = useState<ChannelInstanceDTO[]>([]);
  const [refreshing, setRefreshing] = useState(false);

  const [detailNodeId, setDetailNodeId] = useState<string | null>(null);
  const [detailInitialTab, setDetailInitialTab] = useState<NodeDetailTab>("overview");
  const [showAllAttention, setShowAllAttention] = useState(false);

  const [pairOpen, setPairOpen] = useState(false);
  const [nodeName, setNodeName] = useState("");
  const [pairCmd, setPairCmd] = useState("");
  const [pairExpiry, setPairExpiry] = useState("");
  const [creating, setCreating] = useState(false);

  const [revokingId, setRevokingId] = useState<string | null>(null);
  const [updatingSlotsId, setUpdatingSlotsId] = useState<string | null>(null);
  const [removeTarget, setRemoveTarget] = useState<NodeDTO | null>(null);
  const [removing, setRemoving] = useState(false);

  const loadAux = useCallback(async () => {
    const [sysRes, chRes] = await Promise.allSettled([
      api.getSystemInfo(),
      api.listChannelInstances(),
    ]);
    if (sysRes.status === "fulfilled") setSystemInfo(sysRes.value);
    if (chRes.status === "fulfilled") setChannels(chRes.value);
  }, []);

  useEffect(() => {
    void loadAux();
  }, [loadAux, nodes.length]);

  useEffect(() => {
    if (!pairOpen && !removeTarget) return;
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key === "Escape") {
        if (removeTarget && !removing) setRemoveTarget(null);
        else if (pairOpen && !creating) setPairOpen(false);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [pairOpen, creating, removeTarget, removing]);

  const handleRefreshAll = useCallback(async () => {
    setRefreshing(true);
    try {
      await Promise.all([onRefresh(), loadAux()]);
    } finally {
      setRefreshing(false);
    }
  }, [onRefresh, loadAux]);

  const openNodeDetail = useCallback((nodeId: string, initial: NodeDetailTab = "overview") => {
    setDetailInitialTab(initial);
    setDetailNodeId(nodeId);
  }, []);

  const handleCreatePair = async () => {
    const clean = nodeName.trim();
    if (!clean) return;
    setCreating(true);
    try {
      const res = await api.createPairingToken(clean, 600);
      const hubOrigin = systemInfo?.public_url || window.location.origin || "http://127.0.0.1:9740";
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

  const handleRevoke = useCallback(
    async (node: NodeDTO) => {
      if (
        !window.confirm(
          `确认吊销节点「${node.name || node.id}」？节点将立即断开连接，其仓库绑定会标记为失效。`,
        )
      ) {
        return;
      }
      setRevokingId(node.id);
      try {
        await api.revokeNode(node.id);
        onNotify("info", `已吊销节点「${node.name || node.id}」`);
        await handleRefreshAll();
      } catch (err) {
        onNotify("error", err instanceof Error ? err.message : "吊销节点失败");
      } finally {
        setRevokingId(null);
      }
    },
    [handleRefreshAll, onNotify],
  );

  const handleUpdateSlots = useCallback(
    async (node: NodeDTO, capacitySlots: number) => {
      setUpdatingSlotsId(node.id);
      try {
        const updated = await api.updateNode(node.id, { capacity_slots: capacitySlots });
        onNotify(
          "success",
          `已将「${node.name || node.id}」并发槽位调整为 ${updated.capacity_slots}${
            node.state === "online" ? "（已实时同步到节点）" : "（节点重连后自动生效）"
          }`,
        );
        await handleRefreshAll();
      } catch (err) {
        onNotify("error", err instanceof Error ? err.message : "修改节点槽位失败");
      } finally {
        setUpdatingSlotsId(null);
      }
    },
    [handleRefreshAll, onNotify],
  );

  const handleConfirmRemove = async () => {
    if (!removeTarget) return;
    setRemoving(true);
    try {
      await api.deleteNode(removeTarget.id);
      const removedName = removeTarget.name || removeTarget.id;
      if (detailNodeId === removeTarget.id) {
        setDetailNodeId(null);
      }
      setRemoveTarget(null);
      onNotify("success", `已从 Hub 永久移除节点「${removedName}」`);
      await handleRefreshAll();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "移除节点失败");
    } finally {
      setRemoving(false);
    }
  };

  const activeNodes = useMemo(
    () =>
      [...nodes]
        .filter((n) => !isNodeRevoked(n))
        .sort((a, b) => {
          const la = isLocalNode(a, systemInfo) ? 0 : 1;
          const lb = isLocalNode(b, systemInfo) ? 0 : 1;
          if (la !== lb) return la - lb;
          return (a.name || a.id).localeCompare(b.name || b.id);
        }),
    [nodes, systemInfo],
  );

  const revokedNodes = useMemo(() => nodes.filter((n) => isNodeRevoked(n)), [nodes]);

  const localNode = useMemo(
    () => activeNodes.find((n) => isLocalNode(n, systemInfo)) ?? null,
    [activeNodes, systemInfo],
  );

  const detailNode = useMemo(
    () => (detailNodeId ? nodes.find((n) => n.id === detailNodeId) ?? null : null),
    [nodes, detailNodeId],
  );

  const attentionItems = useMemo<AttentionItem[]>(() => {
    const list: AttentionItem[] = [];
    for (const n of activeNodes) {
      const st = foldNodeStatus(n);
      if (st.kind === "online") continue;
      if (st.kind === "circuit_open") {
        const isAllBad = st.tone === "bad";
        list.push({
          key: `${n.id}:circuit`,
          tone: isAllBad ? "bad" : "warn",
          text: `${n.name || n.id} ${
            isAllBad ? "全部执行器已熔断，调度已暂停分配。" : "部分执行器处于限流冷却态，调度已自动避让。"
          }`,
          actionLabel: "查看执行器",
          onAction: () => openNodeDetail(n.id, "harness"),
        });
      } else if (st.kind === "outdated") {
        list.push({
          key: `${n.id}:outdated`,
          tone: "warn",
          text: `${n.name || n.id} 运行旧版节点程序，缺少部分目录浏览或挂载能力。`,
          actionLabel: "查看节点",
          onAction: () => openNodeDetail(n.id, "diagnostics"),
        });
      } else if (st.kind === "offline") {
        list.push({
          key: `${n.id}:offline`,
          tone: "warn",
          text: `${n.name || n.id} ${
            n.last_heartbeat_at
              ? `已离线（上次心跳 ${formatRelativeTime(n.last_heartbeat_at)}）。`
              : "当前未连接到 Hub。"
          }`,
          actionLabel: "查看详情",
          onAction: () => openNodeDetail(n.id, "access"),
        });
      }
    }
    if (revokedNodes.length > 0) {
      const first = revokedNodes[0];
      list.push({
        key: "revoked-cleanup",
        tone: "warn",
        text: `有 ${revokedNodes.length} 台已吊销节点（${revokedNodes.map((n) => n.name || n.id).join("、")}）仍保留在归档列表中，确认卸载后可永久移除。`,
        actionLabel: "永久移除",
        onAction: () => setRemoveTarget(first),
      });
    }
    return list.sort((a, b) => (a.tone === "bad" ? 0 : 1) - (b.tone === "bad" ? 0 : 1));
  }, [activeNodes, revokedNodes, openNodeDetail]);

  const onlineCount = activeNodes.filter((n) => n.state === "online").length;
  const usedSlots = activeNodes.reduce(
    (sum, n) => sum + (n.state === "online" ? n.active_slots : 0),
    0,
  );
  const totalSlots = activeNodes.reduce(
    (sum, n) => sum + (n.state === "online" ? n.capacity_slots : 0),
    0,
  );
  const slotRatio = totalSlots > 0 ? Math.min(1, usedSlots / totalSlots) : 0;

  const hubCommit = systemInfo?.commit;
  const sameVersionCount = activeNodes.filter(
    (n) => !hubCommit || !n.node_commit || n.node_commit === hubCommit,
  ).length;

  const totalHarnesses = activeNodes.reduce(
    (sum, n) => sum + (n.harness_instances?.length ?? 0),
    0,
  );
  const degradedHarnesses = activeNodes.reduce(
    (sum, n) =>
      sum + (n.harness_health ?? []).filter((h) => isHarnessTripped(h.state)).length,
    0,
  );
  const readyHarnesses = Math.max(0, totalHarnesses - degradedHarnesses);

  const nodeWarnCount = activeNodes.filter((n) => {
    const f = foldNodeStatus(n);
    return f.tone === "warn" || f.tone === "bad" || f.kind === "offline";
  }).length;

  const tabItems = useMemo<readonly SlidingTabItem<DevicesTab>[]>(
    () => [
      { id: "overview", label: "总览" },
      { id: "hub", label: "Hub" },
      {
        id: "nodes",
        label: (
          <span className="inline-flex items-center gap-1.5">
            <span>节点</span>
            <span
              className={`rounded-full px-1.5 text-[11px] leading-4 tabular-nums ${
                nodeWarnCount > 0
                  ? "bg-[var(--orange-tint)] font-medium text-[var(--orange)]"
                  : "bg-inset text-ink-3"
              }`}
            >
              {activeNodes.length}
            </span>
          </span>
        ),
      },
    ],
    [activeNodes.length, nodeWarnCount],
  );

  const visibleAttention = showAllAttention ? attentionItems : attentionItems.slice(0, 4);
  const versionTag = formatVersionTag(systemInfo?.version, systemInfo?.commit);

  const openPairDialog = () => {
    setPairCmd("");
    setPairExpiry("");
    setNodeName("");
    setPairOpen(true);
  };

  const renderRevokedFold = () => {
    if (revokedNodes.length === 0) return null;
    return (
      <details className="group mt-3 text-[12.5px] text-ink-3">
        <summary className="inline-flex cursor-pointer list-none items-center gap-1.5 py-1 hover:text-ink">
          <ChevronRight className="size-3.5 transition-transform group-open:rotate-90" />
          <span>已吊销节点（{revokedNodes.length}）</span>
        </summary>
        <div className="mt-2.5 flex flex-col gap-2">
          {revokedNodes.map((n) => (
            <div
              key={n.id}
              className="ade-lift flex flex-wrap items-center justify-between gap-3 px-4 py-2.5 opacity-80 transition-opacity hover:opacity-100"
            >
              <button
                type="button"
                onClick={() => openNodeDetail(n.id, "access")}
                className="flex min-w-0 flex-1 items-center gap-2.5 text-left"
              >
                <NodeIcon node={n} size={16} tile="sm" status="offline" />
                <div className="min-w-0">
                  <div className="truncate text-[13px] font-medium text-ink line-through">
                    {n.name || n.id}
                  </div>
                  <div className="truncate font-mono text-[11px] text-ink-3">
                    {n.id}
                    {n.hostname ? ` · ${n.hostname}` : ""} · 凭据已吊销
                  </div>
                </div>
              </button>
              <div className="flex shrink-0 items-center gap-2">
                <span className="rounded-[5px] bg-inset px-1.5 py-0.5 text-[11px] text-ink-3">
                  已吊销
                </span>
                <Button
                  type="button"
                  variant="secondary"
                  size="xs"
                  onClick={() => setRemoveTarget(n)}
                  className="text-[var(--red)]"
                >
                  <Trash2 className="size-3" />
                  永久移除
                </Button>
              </div>
            </div>
          ))}
        </div>
      </details>
    );
  };

  const uninstallLines = removeTarget
    ? (removeTarget.labels?.os || "").toLowerCase() === "macos"
      ? [
          `launchctl bootout gui/$(id -u) ~/Library/LaunchAgents/io.github.open-alex.node.${removeTarget.id}.plist`,
          `rm -f ~/Library/LaunchAgents/io.github.open-alex.node.${removeTarget.id}.plist`,
          `rm -rf ~/.alex/nodes/${removeTarget.id}`,
        ]
      : [
          `systemctl --user disable --now alex-node-${removeTarget.id}.service`,
          `rm -f ~/.config/systemd/user/alex-node-${removeTarget.id}.service`,
          `rm -rf ~/.alex/nodes/${removeTarget.id}`,
        ]
    : [];

  return (
    <div className="flex h-full min-w-0 flex-1 flex-col overflow-hidden bg-page">
      {/* Top Bar (Mobile always, Desktop when sidebar collapsed) */}
      <header
        className={`flex h-[52px] shrink-0 items-center justify-between gap-2 border-b border-line bg-page px-3.5 sm:px-5 ${
          showSidebarToggle ? "" : "md:hidden"
        }`}
      >
        <div className="flex min-w-0 items-center gap-2">
          {onOpenMobileRail && (
            <button
              type="button"
              aria-label="打开导航"
              onClick={onOpenMobileRail}
              className="inline-flex size-7 items-center justify-center rounded-lg text-ink-2 hover:bg-hover hover:text-ink md:hidden"
            >
              <Menu className="size-4" />
            </button>
          )}
          {showSidebarToggle && onExpandSidebar && (
            <button
              type="button"
              title="展开侧栏 (⌘B)"
              aria-label="展开侧栏"
              onClick={onExpandSidebar}
              className="hidden size-7 items-center justify-center rounded-lg text-ink-3 transition-colors hover:bg-hover hover:text-ink md:inline-flex"
            >
              <PanelLeft className="size-4" />
            </button>
          )}
          <span className="truncate text-[14px] font-semibold text-ink">
            {detailNode ? detailNode.name || detailNode.id : "Hub 与节点"}
          </span>
        </div>
        {!detailNode && (
          <Button type="button" variant="primary" size="xs" onClick={openPairDialog}>
            <Plus className="size-3" />
            配对节点
          </Button>
        )}
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden">
        <div className="mx-auto w-full max-w-[1040px] px-4 pt-4 pb-12 sm:px-8 sm:pt-7">
          {detailNode ? (
            <NodeDetailView
              key={`${detailNode.id}:${detailInitialTab}`}
              node={detailNode}
              systemInfo={systemInfo}
              initialTab={detailInitialTab}
              refreshing={refreshing}
              revoking={revokingId === detailNode.id}
              updatingSlots={updatingSlotsId === detailNode.id}
              onBack={() => setDetailNodeId(null)}
              onRefresh={handleRefreshAll}
              onRevoke={handleRevoke}
              onUpdateSlots={handleUpdateSlots}
              onOpenRemove={setRemoveTarget}
              onNotify={onNotify}
            />
          ) : (
            <>
              {/* Desktop / Tablet Page Header */}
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

              <div className="mb-5">
                <SlidingTabs items={tabItems} value={tab} onChange={setTab} variant="segmented" />
              </div>

              {tab === "overview" && (
                <div className="flex flex-col gap-4">
                  {attentionItems.length > 0 && (
                    <div
                      className={`overflow-hidden rounded-[12px] ${
                        attentionItems.some((i) => i.tone === "bad")
                          ? "bg-[var(--red-tint)] shadow-[inset_0_0_0_1px_color-mix(in_oklch,var(--red)_25%,transparent)]"
                          : "bg-[var(--orange-tint)] shadow-[inset_0_0_0_1px_color-mix(in_oklch,var(--orange)_25%,transparent)]"
                      }`}
                    >
                      {visibleAttention.map((item) => (
                        <div
                          key={item.key}
                          className="flex min-h-11 flex-wrap items-center justify-between gap-2 px-4 py-2 text-[12.5px] [&+&]:border-t [&+&]:border-[color-mix(in_oklch,var(--orange)_18%,transparent)]"
                        >
                          <div className="flex min-w-0 flex-1 basis-52 items-center gap-2 text-ink">
                            <AlertTriangle
                              className={`size-4 shrink-0 ${
                                item.tone === "bad" ? "text-[var(--red)]" : "text-[var(--orange)]"
                              }`}
                            />
                            <span className="text-pretty">{item.text}</span>
                          </div>
                          <button
                            type="button"
                            onClick={item.onAction}
                            className={`ml-auto shrink-0 text-[12px] font-medium hover:underline ${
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
                          className="w-full border-t border-[color-mix(in_oklch,var(--orange)_18%,transparent)] px-4 py-2 text-left text-[12px] text-ink-2 hover:text-ink"
                        >
                          {showAllAttention ? "收起" : `展开其余 ${attentionItems.length - 4} 项`}
                        </button>
                      )}
                    </div>
                  )}

                  {/* Unified 4-column Figure KPI Card */}
                  <section className="ade-lift">
                    <div className="grid grid-cols-2 gap-x-6 gap-y-5 px-5 py-4 md:grid-cols-4">
                      <div className="flex min-w-0 flex-col gap-1.5">
                        <span className="text-[12px] text-ink-2">运行槽位</span>
                        <div className="text-[22px] leading-tight font-semibold text-ink tabular-nums">
                          {usedSlots}
                          <span className="ml-1 text-[12.5px] font-normal text-ink-3">
                            / {totalSlots}
                          </span>
                        </div>
                        <div className="h-1 overflow-hidden rounded-full bg-inset">
                          <div
                            className="h-full rounded-full bg-accent transition-[width] duration-300"
                            style={{ width: `${Math.round(slotRatio * 100)}%` }}
                          />
                        </div>
                        <span className="text-[12px] text-ink-2">
                          {usedSlots > 0 ? `${usedSlots} 项任务执行中` : "当前全部空闲"}
                        </span>
                      </div>

                      <div className="flex min-w-0 flex-col gap-1.5">
                        <span className="text-[12px] text-ink-2">在线节点</span>
                        <div className="text-[22px] leading-tight font-semibold text-ink tabular-nums">
                          {onlineCount}
                          <span className="ml-1 text-[12.5px] font-normal text-ink-3">
                            / {activeNodes.length}
                          </span>
                        </div>
                        <span className="text-[12px] text-ink-2">
                          {onlineCount === activeNodes.length
                            ? "全部在线"
                            : `${activeNodes.length - onlineCount} 台离线`}
                        </span>
                      </div>

                      <div className="flex min-w-0 flex-col gap-1.5">
                        <span className="text-[12px] text-ink-2">版本一致</span>
                        <div className="text-[22px] leading-tight font-semibold text-ink tabular-nums">
                          {sameVersionCount}
                          <span className="ml-1 text-[12.5px] font-normal text-ink-3">
                            / {activeNodes.length}
                          </span>
                        </div>
                        <span className="truncate font-mono text-[12px] text-ink-2">
                          Hub {versionTag}
                        </span>
                      </div>

                      <div className="flex min-w-0 flex-col gap-1.5">
                        <span className="text-[12px] text-ink-2">执行器就绪</span>
                        <div className="text-[22px] leading-tight font-semibold text-ink tabular-nums">
                          {readyHarnesses}
                          <span className="ml-1 text-[12.5px] font-normal text-ink-3">
                            / {totalHarnesses}
                          </span>
                        </div>
                        <span className="text-[12px] text-ink-2">
                          {degradedHarnesses > 0
                            ? `${degradedHarnesses} 处限流待恢复`
                            : "全部健康"}
                        </span>
                      </div>
                    </div>
                  </section>

                  <DeviceMap
                    systemInfo={systemInfo}
                    activeNodes={activeNodes}
                    channels={channels}
                    onOpenHub={() => setTab("hub")}
                    onOpenNode={(id) => openNodeDetail(id, "overview")}
                    onOpenPair={openPairDialog}
                  />

                  <section className="pt-1">
                    <div className="mb-3 flex flex-wrap items-end justify-between gap-2">
                      <div>
                        <h2 className="text-[15px] font-semibold tracking-tight text-ink tabular-nums">
                          执行节点（{activeNodes.length}）
                        </h2>
                        <p className="mt-0.5 text-[12px] text-ink-2">
                          本机节点排在首位；健康在线状态静默展示，异常才标色。
                        </p>
                      </div>
                      <Button type="button" variant="secondary" size="xs" onClick={openPairDialog}>
                        <Plus className="size-3" />
                        配对新节点
                      </Button>
                    </div>

                    {activeNodes.length === 0 ? (
                      <div className="ade-lift flex flex-col items-center gap-2.5 px-6 py-12 text-center">
                        <Server className="size-6 text-ink-3" strokeWidth={1.5} />
                        <p className="text-[13.5px] font-medium text-ink">还没有配对执行节点</p>
                        <p className="text-[12.5px] text-ink-3">
                          点击「配对新节点」生成一次性口令以接入 Mac 或 Linux 主机。
                        </p>
                      </div>
                    ) : (
                      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                        {activeNodes.map((n) => (
                          <NodeCard
                            key={n.id}
                            node={n}
                            systemInfo={systemInfo}
                            onOpen={(id) => openNodeDetail(id, "overview")}
                          />
                        ))}
                      </div>
                    )}
                    {renderRevokedFold()}
                  </section>
                </div>
              )}

              {tab === "nodes" && (
                <div className="flex flex-col gap-3">
                  <div className="flex flex-wrap items-end justify-between gap-2">
                    <div>
                      <h2 className="text-[15px] font-semibold tracking-tight text-ink tabular-nums">
                        执行节点（{activeNodes.length}）
                      </h2>
                      <p className="mt-0.5 text-[12px] text-ink-2">
                        所有活跃的宿主机执行节点，点击卡片进入完整详情页。
                      </p>
                    </div>
                    <Button type="button" variant="secondary" size="xs" onClick={openPairDialog}>
                      <Plus className="size-3" />
                      配对新节点
                    </Button>
                  </div>
                  {activeNodes.length === 0 ? (
                    <div className="ade-lift px-6 py-12 text-center text-[13px] text-ink-3">
                      暂无活跃执行节点。
                    </div>
                  ) : (
                    <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                      {activeNodes.map((n) => (
                        <NodeCard
                          key={n.id}
                          node={n}
                          systemInfo={systemInfo}
                          onOpen={(id) => openNodeDetail(id, "overview")}
                        />
                      ))}
                    </div>
                  )}
                  {renderRevokedFold()}
                </div>
              )}

              {tab === "hub" && (
                <HubTabView
                  systemInfo={systemInfo}
                  localNode={localNode}
                  onOpenNode={(id) => openNodeDetail(id, "overview")}
                  onOpenPair={openPairDialog}
                />
              )}
            </>
          )}
        </div>
      </div>

      {/* Pair New Node Modal */}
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
                    if (isImeComposing(ev)) return;
                    if (ev.key === "Enter") {
                      ev.preventDefault();
                      void handleCreatePair();
                    }
                  }}
                  placeholder="节点显示名（如 Devbox、MBP 16）"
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

      {/* Permanent Remove Node Dialog */}
      {removeTarget && (
        <div
          className="ade-sheet-backdrop fixed inset-0 z-50 flex items-center justify-center bg-black/28 p-4 backdrop-blur-[5px] dark:bg-black/58"
          onMouseDown={(ev) => {
            if (ev.target === ev.currentTarget && !removing) setRemoveTarget(null);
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
                <h2 className="text-[16px] font-semibold text-ink">
                  永久移除节点「{removeTarget.name || removeTarget.id}」
                </h2>
                <p className="mt-0.5 text-[12.5px] text-ink-2">
                  将从 Hub 数据库清理该节点记录、已吊销凭据与关联绑定；宿主机本地文件需在目标机器按需卸载。
                </p>
              </div>
              <button
                type="button"
                disabled={removing}
                onClick={() => setRemoveTarget(null)}
                aria-label="关闭"
                className="inline-flex size-7 items-center justify-center rounded-lg text-ink-3 hover:bg-hover hover:text-ink"
              >
                <X className="size-4" />
              </button>
            </header>
            <div className="flex flex-col gap-3 px-5 pb-4">
              <CodeBlock
                filename="目标 Linux 宿主机卸载参考命令"
                lines={uninstallLines}
                code={uninstallLines.join("\n")}
              />
            </div>
            <footer className="flex items-center justify-end gap-2 border-t border-line-soft px-5 py-3">
              <Button
                type="button"
                variant="secondary"
                size="sm"
                disabled={removing}
                onClick={() => setRemoveTarget(null)}
              >
                取消
              </Button>
              <Button
                type="button"
                variant="primary"
                size="sm"
                disabled={removing}
                onClick={() => void handleConfirmRemove()}
                className="bg-[var(--red)] text-white hover:opacity-90"
              >
                {removing ? "移除中…" : "确认永久移除"}
              </Button>
            </footer>
          </div>
        </div>
      )}
    </div>
  );
}
