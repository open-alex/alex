import { useCallback, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  Bot,
  Globe,
  Laptop,
  Network,
  Plus,
  Server,
  Terminal,
  Users,
} from "lucide-react";
import type { ChannelInstanceDTO, NodeDTO, SystemInfoDTO } from "../../api/client";
import { NodeIcon } from "../ade/NodeIcon";
import {
  classifyEndpointRoute,
  foldNodeStatus,
  formatGiB,
  formatVersionTag,
  isLocalNode,
  nodeHostLine,
} from "../../lib/devices";

const SHOW_CLIENTS_KEY = "alex.devices.mapClients";

interface Box {
  l: number;
  t: number;
  r: number;
  b: number;
  cx: number;
  cy: number;
}

interface DrawnEdge {
  id: string;
  d: string;
  className: string;
}

interface DrawnLabel {
  id: string;
  x: number;
  y: number;
  text: string;
  className: string;
}

interface MapClientItem {
  id: string;
  name: string;
  kind: string;
  route: string;
  online: boolean;
  me: boolean;
  icon: "globe" | "bot";
}

interface DeviceMapProps {
  systemInfo: SystemInfoDTO | null;
  activeNodes: NodeDTO[];
  channels: ChannelInstanceDTO[];
  onOpenHub: () => void;
  onOpenNode: (nodeId: string) => void;
  onOpenPair: () => void;
}

function nodeRouteLabel(node: NodeDTO, local: boolean, sys: SystemInfoDTO | null): string {
  if (local) return "本机";
  if (node.state !== "online") return "离线";
  const pub = (sys?.public_url || "").trim().toLowerCase();
  if (pub.startsWith("https://")) return "WSS · TLS";
  return "WSS";
}

export function DeviceMap({
  systemInfo,
  activeNodes,
  channels,
  onOpenHub,
  onOpenNode,
  onOpenPair,
}: DeviceMapProps) {
  const [showClients, setShowClients] = useState<boolean>(() => {
    try {
      return localStorage.getItem(SHOW_CLIENTS_KEY) !== "0";
    } catch {
      return true;
    }
  });
  const [narrow, setNarrow] = useState(false);
  const [hotId, setHotId] = useState<string | null>(null);
  const [edges, setEdges] = useState<DrawnEdge[]>([]);
  const [labels, setLabels] = useState<DrawnLabel[]>([]);
  const [trunkPath, setTrunkPath] = useState<string | null>(null);
  const canvasRef = useRef<HTMLDivElement | null>(null);
  const sigRef = useRef("");

  const toggleShowClients = (next: boolean) => {
    setShowClients(next);
    try {
      localStorage.setItem(SHOW_CLIENTS_KEY, next ? "1" : "0");
    } catch {
      // Ignore storage errors in private browsing contexts.
    }
  };

  const localNode = useMemo(
    () => activeNodes.find((n) => isLocalNode(n, systemInfo)) ?? null,
    [activeNodes, systemInfo],
  );
  const remoteNodes = useMemo(
    () => activeNodes.filter((n) => !isLocalNode(n, systemInfo)),
    [activeNodes, systemInfo],
  );
  const clientItems = useMemo<MapClientItem[]>(() => {
    const webRoute =
      typeof window !== "undefined" ? classifyEndpointRoute(window.location.origin) || "Web UI" : "Web UI";
    const list: MapClientItem[] = [
      {
        id: "web-self",
        name: "当前浏览器会话",
        kind: "Web UI",
        route: webRoute,
        online: true,
        me: true,
        icon: "globe",
      },
    ];
    for (const ch of channels) {
      if (!ch.enabled) continue;
      list.push({
        id: ch.id,
        name: ch.display_name || ch.plugin_id,
        kind: "渠道插件",
        route: ch.status === "connected" ? "长连接" : ch.status === "error" ? "异常" : "待连",
        online: ch.status === "connected",
        me: false,
        icon: "bot",
      });
    }
    return list;
  }, [channels]);

  const onlineCount = useMemo(
    () => activeNodes.filter((n) => n.state === "online").length,
    [activeNodes],
  );
  const runningSlots = useMemo(
    () => activeNodes.reduce((sum, n) => sum + (n.state === "online" ? n.active_slots : 0), 0),
    [activeNodes],
  );
  const versionTag = formatVersionTag(systemInfo?.version, systemInfo?.commit);

  const hostFrameLabel = useMemo(() => {
    const parts: string[] = [];
    if (systemInfo?.hostname) parts.push(systemInfo.hostname.replace(/\.local$/i, ""));
    if (systemInfo?.cpu_cores) parts.push(`${systemInfo.cpu_cores} 核`);
    if (systemInfo?.mem_total_bytes) parts.push(formatGiB(systemInfo.mem_total_bytes, 0));
    return parts.join(" · ") || "当前宿主机";
  }, [systemInfo]);

  const recomputeLayout = useCallback(() => {
    const el = canvasRef.current;
    if (!el) return;
    const minWide = showClients ? 740 : 540;
    const isNarrow = el.clientWidth < minWide;
    if (isNarrow !== narrow) {
      setNarrow(isNarrow);
      return;
    }

    const cr = el.getBoundingClientRect();
    const boxOf = (selector: string): Box | null => {
      const node = el.querySelector(selector);
      if (!node) return null;
      const r = node.getBoundingClientRect();
      return {
        l: r.left - cr.left,
        t: r.top - cr.top,
        r: r.right - cr.left,
        b: r.bottom - cr.top,
        cx: (r.left + r.right) / 2 - cr.left,
        cy: (r.top + r.bottom) / 2 - cr.top,
      };
    };

    const hub = boxOf('[data-map-id="hub"]');
    const machine = boxOf("[data-map-machine]");
    if (!hub || !machine) return;

    const nodeById = new Map(activeNodes.map((n) => [n.id, n]));
    const nextEdges: DrawnEdge[] = [];
    const nextLabels: DrawnLabel[] = [];
    let nextTrunk: string | null = null;

    // 1. Hub -> Local Node vertical connector inside host frame
    const localEl = el.querySelector<HTMLElement>("[data-map-local]");
    if (localEl) {
      const lid = localEl.dataset.mapId || "";
      const lbox = boxOf(`[data-map-id="${CSS.escape(lid)}"]`);
      const ln = nodeById.get(lid);
      if (lbox && ln) {
        const st = foldNodeStatus(ln);
        const toneCls =
          st.tone === "bad"
            ? "is-bad"
            : st.tone === "warn"
              ? "is-warn"
              : ln.state !== "online"
                ? "is-off"
                : ln.active_slots > 0
                  ? "is-flow"
                  : "is-exec";
        nextEdges.push({
          id: `local:${lid}`,
          d: `M${hub.cx},${hub.b} L${lbox.cx},${lbox.t}`,
          className: `dmap-edge ${toneCls}`,
        });
        nextLabels.push({
          id: lid,
          x: hub.cx,
          y: (hub.b + lbox.t) / 2,
          text: "本机",
          className: `dmap-label ${st.tone === "warn" ? "is-warn" : st.tone === "bad" ? "is-bad" : ""}`,
        });
      }
    }

    // 2. Clients / Channels -> Hub dashed access edges
    if (showClients) {
      el.querySelectorAll<HTMLElement>("[data-map-client]").forEach((cel) => {
        const cid = cel.dataset.mapClient || "";
        const cbox = boxOf(`[data-map-client="${CSS.escape(cid)}"]`);
        const item = clientItems.find((x) => x.id === cid);
        if (!cbox || !item) return;
        const cls = `dmap-edge is-access${item.me ? " is-me" : ""}${!item.online ? " is-off" : ""}`;
        if (isNarrow) {
          const midY = (cbox.b + machine.t) / 2;
          nextEdges.push({
            id: `c:${cid}`,
            d: `M${cbox.cx},${cbox.b} C${cbox.cx},${midY} ${hub.cx},${midY} ${hub.cx},${hub.t}`,
            className: cls,
          });
        } else {
          const dx = Math.max(24, (hub.l - cbox.r) * 0.5);
          nextEdges.push({
            id: `c:${cid}`,
            d: `M${cbox.r},${cbox.cy} C${cbox.r + dx},${cbox.cy} ${hub.l - dx},${hub.cy} ${hub.l},${hub.cy}`,
            className: cls,
          });
        }
      });
    }

    // 3. Hub -> Remote Nodes solid/flow/dotted execution edges
    const remoteEls = [...el.querySelectorAll<HTMLElement>("[data-map-node]")];
    if (isNarrow && remoteEls.length > 0) {
      const trunkX = machine.l + 10;
      const lastId = remoteEls[remoteEls.length - 1].dataset.mapNode || "";
      const lastBox = boxOf(`[data-map-node="${CSS.escape(lastId)}"]`);
      if (lastBox) {
        nextTrunk = `M${trunkX},${machine.b} L${trunkX},${lastBox.cy}`;
      }
      for (const rel of remoteEls) {
        const nid = rel.dataset.mapNode || "";
        const rbox = boxOf(`[data-map-node="${CSS.escape(nid)}"]`);
        if (!rbox) continue;
        if (nid === "add") {
          nextEdges.push({ id: "add", d: `M${trunkX},${rbox.cy} L${rbox.l},${rbox.cy}`, className: "dmap-edge is-off" });
          continue;
        }
        const n = nodeById.get(nid);
        if (!n) continue;
        const st = foldNodeStatus(n);
        const toneCls =
          st.tone === "bad"
            ? "is-bad"
            : st.tone === "warn"
              ? "is-warn"
              : n.state !== "online"
                ? "is-off"
                : n.active_slots > 0
                  ? "is-flow"
                  : "is-exec";
        nextEdges.push({ id: nid, d: `M${trunkX},${rbox.cy} L${rbox.l},${rbox.cy}`, className: `dmap-edge ${toneCls}` });
      }
    } else {
      for (const rel of remoteEls) {
        const nid = rel.dataset.mapNode || "";
        const rbox = boxOf(`[data-map-node="${CSS.escape(nid)}"]`);
        if (!rbox) continue;
        if (nid === "add") {
          const dx = Math.max(24, (rbox.l - hub.r) * 0.5);
          nextEdges.push({
            id: "add",
            d: `M${hub.r},${hub.cy} C${hub.r + dx},${hub.cy} ${rbox.l - dx},${rbox.cy} ${rbox.l},${rbox.cy}`,
            className: "dmap-edge is-off",
          });
          continue;
        }
        const n = nodeById.get(nid);
        if (!n) continue;
        const st = foldNodeStatus(n);
        const toneCls =
          st.tone === "bad"
            ? "is-bad"
            : st.tone === "warn"
              ? "is-warn"
              : n.state !== "online"
                ? "is-off"
                : n.active_slots > 0
                  ? "is-flow"
                  : "is-exec";
        const dx = Math.max(24, (rbox.l - hub.r) * 0.48);
        nextEdges.push({
          id: nid,
          d: `M${hub.r},${hub.cy} C${hub.r + dx},${hub.cy} ${rbox.l - dx},${rbox.cy} ${rbox.l},${rbox.cy}`,
          className: `dmap-edge ${toneCls}`,
        });
        const labelX = rbox.l - Math.min(42, (rbox.l - hub.r) * 0.34);
        nextLabels.push({
          id: nid,
          x: labelX,
          y: rbox.cy,
          text: nodeRouteLabel(n, false, systemInfo),
          className: `dmap-label ${
            st.tone === "warn" ? "is-warn" : st.tone === "bad" ? "is-bad" : n.state !== "online" ? "is-off" : ""
          }`,
        });
      }
    }

    const sig = JSON.stringify({ nextEdges, nextLabels, nextTrunk });
    if (sig !== sigRef.current) {
      sigRef.current = sig;
      setEdges(nextEdges);
      setLabels(nextLabels);
      setTrunkPath(nextTrunk);
    }
  }, [activeNodes, clientItems, narrow, showClients, systemInfo]);

  useLayoutEffect(() => {
    recomputeLayout();
  }, [recomputeLayout]);

  useLayoutEffect(() => {
    const el = canvasRef.current;
    if (!el) return;
    const ro = new ResizeObserver(() => recomputeLayout());
    ro.observe(el);
    window.addEventListener("resize", recomputeLayout);
    return () => {
      ro.disconnect();
      window.removeEventListener("resize", recomputeLayout);
    };
  }, [recomputeLayout, activeNodes.length, clientItems.length, showClients]);

  const isDimmed = (targetId: string) => Boolean(hotId && hotId !== "hub" && hotId !== targetId);

  const pointHandlers = (id: string) => ({
    onMouseEnter: () => {
      if (!narrow) setHotId(id);
    },
    onMouseLeave: () => setHotId((cur) => (cur === id ? null : cur)),
    onFocus: () => {
      if (!narrow) setHotId(id);
    },
    onBlur: () => setHotId((cur) => (cur === id ? null : cur)),
  });

  return (
    <section className="ade-lift overflow-hidden">
      <header className="flex flex-wrap items-start gap-x-4 gap-y-2 px-5 pt-4 pb-3">
        <div className="min-w-0 flex-1 basis-56">
          <h2 className="text-[15px] font-semibold tracking-tight text-ink">连接拓扑</h2>
          <p className="mt-0.5 text-[12px] text-ink-2">
            接入方仅访问 Hub，由 Hub 统一向本机与远端执行节点调度任务。
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-x-3.5 gap-y-1 text-[12px] text-ink-2">
          <span className="inline-flex items-center gap-1.5" aria-hidden>
            <svg viewBox="0 0 26 8" className="h-2 w-6">
              <path d="M1 4h24" stroke="currentColor" strokeOpacity="0.45" strokeWidth="2" fill="none" />
            </svg>
            执行调度
          </span>
          {showClients && (
            <span className="inline-flex items-center gap-1.5" aria-hidden>
              <svg viewBox="0 0 26 8" className="h-2 w-6">
                <path
                  d="M1 4h24"
                  stroke="var(--accent)"
                  strokeOpacity="0.7"
                  strokeWidth="1.5"
                  strokeDasharray="4 3"
                  fill="none"
                />
              </svg>
              接入通道
            </span>
          )}
          <label className="inline-flex cursor-pointer items-center gap-1.5 text-ink select-none">
            <input
              type="checkbox"
              checked={showClients}
              onChange={(e) => toggleShowClients(e.target.checked)}
              className="size-3.5 accent-[var(--accent)]"
            />
            显示接入方
          </label>
        </div>
      </header>

      <div className="px-3.5 pb-4 sm:px-5 sm:pb-5">
        <div
          ref={canvasRef}
          className="dmap"
          data-narrow={narrow ? "1" : "0"}
          data-clients={showClients ? "1" : "0"}
        >
          <svg className="dmap-edges" aria-hidden="true">
            {trunkPath && <path className="dmap-edge is-trunk" d={trunkPath} />}
            {edges.map((e) => {
              const targetKey = e.id.startsWith("local:") ? e.id.slice(6) : e.id;
              return (
                <path
                  key={e.id}
                  d={e.d}
                  className={`${e.className}${isDimmed(targetKey) ? " is-dim" : ""}`}
                />
              );
            })}
          </svg>

          {labels.map((l) => (
            <span
              key={l.id}
              className={`${l.className}${isDimmed(l.id) ? " is-dim" : ""}`}
              style={{ left: l.x, top: l.y }}
            >
              {l.text}
            </span>
          ))}

          <div className="dmap-cols">
            {showClients && (
              <div className="dmap-col dmap-clients">
                <div className="dmap-col-label flex items-center gap-1.5 px-0.5 text-[11.5px] font-medium text-ink-3">
                  <Users className="size-3.5" />
                  <span>接入方（{clientItems.length}）</span>
                </div>
                {clientItems.map((c) => (
                  <button
                    key={c.id}
                    type="button"
                    data-map-id={`c:${c.id}`}
                    data-map-client={c.id}
                    onClick={onOpenHub}
                    className={`dmap-card${!c.online ? " is-off" : ""}`}
                    {...pointHandlers(`c:${c.id}`)}
                  >
                    <span className="flex min-w-0 items-center gap-1.5">
                      <span
                        className={`size-2 shrink-0 rounded-full ${
                          c.online ? "bg-[var(--green)]" : "ring-1 ring-ink-3"
                        }`}
                      />
                      {c.icon === "globe" ? (
                        <Globe className="size-3.5 shrink-0 text-ink-2" />
                      ) : (
                        <Bot className="size-3.5 shrink-0 text-ink-2" />
                      )}
                      <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-ink">
                        {c.name}
                      </span>
                      {c.me && (
                        <span className="rounded-[5px] bg-accent-tint px-1.5 py-0.5 text-[10.5px] font-medium text-accent">
                          你
                        </span>
                      )}
                    </span>
                    <span className="flex flex-wrap items-center gap-x-2.5 text-[11.5px] text-ink-2">
                      <span>{c.kind}</span>
                      <span>{c.route}</span>
                    </span>
                  </button>
                ))}
              </div>
            )}

            <div className="dmap-col">
              <div className="dmap-machine" data-map-machine>
                <span className="dmap-machine-label" title={hostFrameLabel}>
                  <Laptop className="size-3.5 shrink-0 text-ink-3" />
                  <span className="truncate">{hostFrameLabel}</span>
                </span>

                <button
                  type="button"
                  data-map-id="hub"
                  onClick={onOpenHub}
                  className="dmap-card is-hub"
                  {...pointHandlers("hub")}
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <span className="inline-flex size-7 shrink-0 items-center justify-center rounded-[8px] bg-accent-tint text-accent">
                      <Network className="size-4" />
                    </span>
                    <span className="min-w-0 flex-1 truncate text-[14.5px] font-semibold text-ink">
                      Hub
                    </span>
                    <span className="inline-flex items-center gap-1 rounded-[5px] bg-[var(--green-tint)] px-1.5 py-0.5 text-[10.5px] font-medium text-[var(--green)]">
                      <span className="size-1.5 rounded-full bg-current" />
                      运行中
                    </span>
                  </span>
                  <span className="text-[11.5px] text-ink-2">
                    控制平面 · <span className="font-mono">{versionTag}</span>
                  </span>
                  <div className="grid grid-cols-3 gap-1.5 pt-0.5 tabular-nums">
                    <div className="rounded-[7px] bg-inset px-2 py-1.5">
                      <span className="block text-[10.5px] text-ink-3">运行中</span>
                      <b className="block truncate text-[12px] font-semibold text-ink">
                        {runningSlots} 槽位
                      </b>
                    </div>
                    <div className="rounded-[7px] bg-inset px-2 py-1.5">
                      <span className="block text-[10.5px] text-ink-3">节点</span>
                      <b className="block truncate text-[12px] font-semibold text-ink">
                        {onlineCount}/{activeNodes.length} 在线
                      </b>
                    </div>
                    <div className="rounded-[7px] bg-inset px-2 py-1.5">
                      <span className="block text-[10.5px] text-ink-3">接入方</span>
                      <b className="block truncate text-[12px] font-semibold text-ink">
                        {clientItems.filter((c) => c.online).length} 在线
                      </b>
                    </div>
                  </div>
                </button>

                {localNode && (() => {
                  const st = foldNodeStatus(localNode);
                  const online = localNode.state === "online";
                  const cpuPct = Math.round(Math.min(1, Math.max(0, localNode.cpu_usage ?? 0)) * 100);
                  const memPct =
                    localNode.mem_total_bytes && localNode.mem_free_bytes != null
                      ? Math.round(
                          Math.max(0, (localNode.mem_total_bytes - localNode.mem_free_bytes) / localNode.mem_total_bytes) *
                            100,
                        )
                      : null;
                  const slotPct =
                    localNode.capacity_slots > 0
                      ? Math.min(100, Math.round((localNode.active_slots / localNode.capacity_slots) * 100))
                      : 0;
                  return (
                    <button
                      type="button"
                      data-map-id={localNode.id}
                      data-map-local="1"
                      onClick={() => onOpenNode(localNode.id)}
                      className={`dmap-card${st.tone === "warn" ? " is-warn" : st.tone === "bad" ? " is-bad" : ""}${!online ? " is-off" : ""}`}
                      title={nodeHostLine(localNode) || localNode.id}
                      {...pointHandlers(localNode.id)}
                    >
                      <span className="flex min-w-0 items-center gap-1.5">
                        <span
                          className={`size-2 shrink-0 rounded-full ${
                            st.tone === "ok"
                              ? "bg-[var(--green)]"
                              : st.tone === "warn"
                                ? "bg-[var(--orange)]"
                                : st.tone === "bad"
                                  ? "bg-[var(--red)]"
                                  : "ring-1 ring-ink-3"
                          }`}
                        />
                        <Terminal className="size-3.5 shrink-0 text-ink-2" />
                        <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-ink">
                          {localNode.name || localNode.id}
                        </span>
                        {st.quiet ? (
                          <span className="rounded-[5px] bg-inset px-1.5 py-0.5 text-[10.5px] font-medium text-ink-2">
                            本机
                          </span>
                        ) : (
                          <span
                            className={`rounded-[5px] px-1.5 py-0.5 text-[10.5px] font-medium ${
                              st.tone === "bad"
                                ? "bg-[var(--red-tint)] text-[var(--red)]"
                                : st.tone === "warn"
                                  ? "bg-[var(--orange-tint)] text-[var(--orange)]"
                                  : "bg-inset text-ink-3"
                            }`}
                          >
                            {st.label}
                          </span>
                        )}
                      </span>
                      <span className="flex flex-wrap items-center gap-x-2.5 text-[11.5px] text-ink-2 tabular-nums">
                        <span className="inline-flex items-center gap-1.5">
                          槽位 {online ? localNode.active_slots : "—"}/{localNode.capacity_slots}
                          <span className="inline-block h-1 w-7 overflow-hidden rounded-full bg-inset">
                            <i className="block h-full rounded-full bg-accent" style={{ width: `${online ? slotPct : 0}%` }} />
                          </span>
                        </span>
                        {online && <span>CPU {cpuPct}%</span>}
                        {online && memPct != null && <span>内存 {memPct}%</span>}
                      </span>
                    </button>
                  );
                })()}
              </div>
            </div>

            <div className="dmap-col dmap-nodes">
              <div className="flex items-center gap-1.5 px-0.5 text-[11.5px] font-medium text-ink-3">
                <Server className="size-3.5" />
                <span>远端节点（{remoteNodes.length}）</span>
              </div>

              {remoteNodes.length > 0 ? (
                remoteNodes.map((n) => {
                  const st = foldNodeStatus(n);
                  const online = n.state === "online";
                  const cpuPct = Math.round(Math.min(1, Math.max(0, n.cpu_usage ?? 0)) * 100);
                  const slotPct =
                    n.capacity_slots > 0 ? Math.min(100, Math.round((n.active_slots / n.capacity_slots) * 100)) : 0;
                  const gpu = n.labels?.gpu?.trim();
                  return (
                    <button
                      key={n.id}
                      type="button"
                      data-map-id={n.id}
                      data-map-node={n.id}
                      onClick={() => onOpenNode(n.id)}
                      className={`dmap-card${st.tone === "warn" ? " is-warn" : st.tone === "bad" ? " is-bad" : ""}${!online ? " is-off" : ""}`}
                      title={nodeHostLine(n) || n.id}
                      {...pointHandlers(n.id)}
                    >
                      <span className="flex min-w-0 items-center gap-1.5">
                        <span
                          className={`size-2 shrink-0 rounded-full ${
                            st.tone === "ok"
                              ? "bg-[var(--green)]"
                              : st.tone === "warn"
                                ? "bg-[var(--orange)]"
                                : st.tone === "bad"
                                  ? "bg-[var(--red)]"
                                  : "ring-1 ring-ink-3"
                          }`}
                        />
                        <NodeIcon node={n} size={14} className="shrink-0 text-ink-2" />
                        <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-ink">
                          {n.name || n.id}
                        </span>
                        {gpu && (
                          <span className="rounded-[5px] bg-accent-tint px-1.5 py-0.5 text-[10.5px] font-medium text-accent uppercase">
                            {gpu}
                          </span>
                        )}
                        {!st.quiet && (
                          <span
                            className={`rounded-[5px] px-1.5 py-0.5 text-[10.5px] font-medium ${
                              st.tone === "bad"
                                ? "bg-[var(--red-tint)] text-[var(--red)]"
                                : st.tone === "warn"
                                  ? "bg-[var(--orange-tint)] text-[var(--orange)]"
                                  : "bg-inset text-ink-3"
                            }`}
                          >
                            {st.label}
                          </span>
                        )}
                      </span>
                      <span className="flex flex-wrap items-center gap-x-2.5 text-[11.5px] text-ink-2 tabular-nums">
                        <span className="inline-flex items-center gap-1.5">
                          槽位 {online ? n.active_slots : "—"}/{n.capacity_slots}
                          <span className="inline-block h-1 w-7 overflow-hidden rounded-full bg-inset">
                            <i className="block h-full rounded-full bg-accent" style={{ width: `${online ? slotPct : 0}%` }} />
                          </span>
                        </span>
                        {online && <span>CPU {cpuPct}%</span>}
                        {narrow && <span>{nodeRouteLabel(n, false, systemInfo)}</span>}
                      </span>
                    </button>
                  );
                })
              ) : (
                <button
                  type="button"
                  data-map-id="add"
                  data-map-node="add"
                  onClick={onOpenPair}
                  className="dmap-card is-ghost"
                >
                  <span className="flex items-center gap-1.5 text-[13px] font-medium text-ink">
                    <Plus className="size-3.5" />
                    <span>配对远端节点</span>
                  </span>
                  <span className="text-[12px] leading-relaxed text-ink-2">
                    将 Linux devbox 或其他 Mac 接入到当前 Hub，通过出站 WSS 协同执行任务。
                  </span>
                </button>
              )}
            </div>
          </div>
        </div>
      </div>
    </section>
  );
}
