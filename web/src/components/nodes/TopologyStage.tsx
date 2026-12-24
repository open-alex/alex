import { t } from "@lingui/core/macro";
import { ChevronDown, ChevronUp, Globe, Server, Terminal } from "lucide-react";
import { useCallback, useLayoutEffect, useRef, useState } from "react";
import { useLocation } from "wouter";
import type { NodeInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { ChannelLogo, ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { cannotConnect } from "@/components/nodes/NodeVersion";

interface Props {
  nodes: NodeInfo[];
  slotActive: number;
  slotCap: number;
  feishuRunning?: boolean;
  feishuConfigured?: boolean;
  feishuError?: boolean;
}

interface LinkCurve {
  key: string;
  d: string;
  stroke: string;
  opacity: number;
  dashed?: boolean;
  busy?: boolean;
  width: number;
}

function bezier(x1: number, y1: number, x2: number, y2: number): string {
  const dx = Math.max(36, Math.abs(x2 - x1) * 0.48);
  return `M ${x1.toFixed(1)} ${y1.toFixed(1)} C ${(x1 + dx).toFixed(1)} ${y1.toFixed(1)}, ${(x2 - dx).toFixed(1)} ${y2.toFixed(1)}, ${x2.toFixed(1)} ${y2.toFixed(1)}`;
}

export function TopologyStage({
  nodes,
  slotActive,
  slotCap,
  feishuRunning = false,
  feishuConfigured = false,
  feishuError = false,
}: Props) {
  const [open, setOpen] = useState(true);
  const [, navigate] = useLocation();
  const stageRef = useRef<HTMLDivElement | null>(null);
  const hubRef = useRef<HTMLDivElement | null>(null);
  const ingressRefs = useRef<Record<string, HTMLDivElement | null>>({});
  const nodeRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  const [curves, setCurves] = useState<LinkCurve[]>([]);
  const [stageSize, setStageSize] = useState({ w: 0, h: 0 });

  const online = nodes.filter((n) => n.Status === "online").length;
  const shownNodes = nodes.slice(0, 6);
  const extraCount = Math.max(0, nodes.length - shownNodes.length);

  const feishuSub = feishuRunning
    ? t`监听中`
    : feishuError
      ? t`连接异常`
      : feishuConfigured
        ? t`已停止`
        : t`未接入`;

  const ingressItems = [
    { key: "web", label: "Web ADE", sub: t`本机控制台`, active: true, error: false },
    { key: "cli", label: "alex CLI", sub: "HTTP / SSE", active: true, error: false },
    { key: "feishu", label: t`飞书 IM`, sub: feishuSub, active: feishuRunning, error: !feishuRunning && feishuError },
  ];

  const recompute = useCallback(() => {
    const stage = stageRef.current;
    const hub = hubRef.current;
    if (!stage || !hub) return;
    const sr = stage.getBoundingClientRect();
    if (sr.width < 10 || sr.height < 10) return;

    const hr = hub.getBoundingClientRect();
    const hubLeftX = hr.left - sr.left;
    const hubRightX = hr.right - sr.left;
    const hubMidY = hr.top - sr.top + hr.height / 2;

    const next: LinkCurve[] = [];

    for (const item of ingressItems) {
      const el = ingressRefs.current[item.key];
      if (!el) continue;
      const r = el.getBoundingClientRect();
      const x1 = r.right - sr.left;
      const y1 = r.top - sr.top + r.height / 2;
      next.push({
        key: `in-${item.key}`,
        d: bezier(x1, y1, hubLeftX, hubMidY),
        stroke: item.active ? "var(--ink-3)" : "var(--border-strong)",
        opacity: item.active ? 0.52 : 0.55,
        dashed: !item.active,
        width: 1.4,
      });
    }

    for (const n of shownNodes) {
      const el = nodeRefs.current[n.ID];
      if (!el) continue;
      const r = el.getBoundingClientRect();
      const x2 = r.left - sr.left;
      const y2 = r.top - sr.top + r.height / 2;
      const isOnline = n.Status === "online";
      const isBusy = isOnline && (n.ActiveSlots ?? 0) > 0;
      next.push({
        key: `node-${n.ID}`,
        d: bezier(hubRightX, hubMidY, x2, y2),
        stroke: isBusy ? "var(--working)" : isOnline ? "var(--success)" : "var(--border-strong)",
        opacity: isOnline ? 0.78 : 0.65,
        dashed: !isOnline || isBusy,
        busy: isBusy,
        width: isBusy ? 1.8 : 1.45,
      });
    }

    const nextW = Math.round(sr.width);
    const nextH = Math.round(sr.height);
    setStageSize((prev) => (prev.w === nextW && prev.h === nextH ? prev : { w: nextW, h: nextH }));
    setCurves((prev) => {
      if (prev.length === next.length) {
        let same = true;
        for (let i = 0; i < prev.length; i++) {
          const a = prev[i];
          const b = next[i];
          if (
            a.key !== b.key ||
            a.d !== b.d ||
            a.stroke !== b.stroke ||
            a.opacity !== b.opacity ||
            Boolean(a.dashed) !== Boolean(b.dashed) ||
            Boolean(a.busy) !== Boolean(b.busy) ||
            a.width !== b.width
          ) {
            same = false;
            break;
          }
        }
        if (same) return prev;
      }
      return next;
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [shownNodes.map((n) => `${n.ID}:${n.Status}:${n.ActiveSlots}`).join("|"), feishuRunning, feishuConfigured, feishuError]);

  const recomputeRef = useRef(recompute);
  recomputeRef.current = recompute;

  useLayoutEffect(() => {
    if (!open) return;
    recompute();
    const raf = window.requestAnimationFrame(() => recomputeRef.current());
    return () => window.cancelAnimationFrame(raf);
  }, [open, recompute]);

  useLayoutEffect(() => {
    if (!open) return;
    const stage = stageRef.current;
    if (!stage || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => recomputeRef.current());
    ro.observe(stage);
    return () => {
      ro.disconnect();
    };
  }, [open]);

  return (
    <section className="overflow-hidden rounded-xl border border-[var(--border)] bg-[var(--card)]">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="flex w-full items-center justify-between gap-3 px-4 py-3 text-left transition-colors hover:bg-[var(--fill)]/35"
      >
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-[13px] font-semibold">{t`控制面与数据面拓扑`}</span>
          <Badge size="sm" tone={online > 0 ? "success" : "neutral"} dot>
            {t`${online}/${nodes.length} 设备在线`}</Badge>
          <Badge size="sm">{t`正在做 ${slotActive}/${slotCap}`}</Badge>
        </div>
        <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-[11.5px] text-[var(--ink-3)]">
          {open ? t`收起` : t`展开`}
          {open ? <ChevronUp className="size-3.5" strokeWidth={1.75} /> : <ChevronDown className="size-3.5" strokeWidth={1.75} />}
        </span>
      </button>

      {open && (
        <div
          className="border-t border-[var(--hairline)] px-5 py-6 max-md:px-3.5 max-md:py-4"
          style={{
            backgroundImage: "radial-gradient(var(--border-strong) 1px, transparent 1px)",
            backgroundSize: "16px 16px",
          }}
        >
          {/* Desktop DOM-measured bezier topology */}
          <div ref={stageRef} className="relative mx-auto hidden max-w-[960px] items-center justify-between gap-10 md:flex">
            {stageSize.w > 0 && stageSize.h > 0 && (
              <svg
                width={stageSize.w}
                height={stageSize.h}
                viewBox={`0 0 ${stageSize.w} ${stageSize.h}`}
                className="pointer-events-none absolute inset-0"
                aria-hidden="true"
              >
                {curves.map((c) => (
                  <path
                    key={c.key}
                    d={c.d}
                    fill="none"
                    stroke={c.stroke}
                    strokeOpacity={c.opacity}
                    strokeWidth={c.width}
                    strokeDasharray={c.dashed ? (c.busy ? "5 4" : "4 4") : undefined}
                    className={c.busy ? "alex-topo-busy" : undefined}
                    style={c.busy ? undefined : { transition: "stroke 180ms ease, stroke-opacity 180ms ease" }}
                  />
                ))}
              </svg>
            )}

            {/* Left ingress column */}
            <div className="relative z-10 flex w-[184px] shrink-0 flex-col gap-3">
              {ingressItems.map((item) => (
                <div
                  key={item.key}
                  ref={(el) => {
                    ingressRefs.current[item.key] = el;
                  }}
                  className={`flex items-center gap-2.5 rounded-xl border bg-[var(--card)] px-3 py-2.5 ${
                    item.active ? "border-[var(--border-strong)]" : "border-dashed border-[var(--border-strong)] opacity-80"
                  }`}
                >
                  <span className="inline-flex size-7 shrink-0 items-center justify-center rounded-lg border border-[var(--border)] bg-[var(--sunken)]">
                    {item.key === "feishu" ? (
                      <ChannelLogo channel="feishu" size="sm" variant="glyph" />
                    ) : item.key === "cli" ? (
                      <Terminal className="size-3.5 text-[var(--ink-2)]" strokeWidth={1.75} />
                    ) : (
                      <Globe className="size-3.5 text-[var(--ink-2)]" strokeWidth={1.75} />
                    )}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="truncate text-[12.5px] font-semibold text-[var(--ink)]">{item.label}</div>
                    <div className="flex items-center gap-1.5 text-[10.5px] text-[var(--ink-3)]">
                      <span
                        className="size-1.5 rounded-full"
                        style={{
                          background: item.active
                            ? "var(--success)"
                            : item.error
                              ? "var(--danger)"
                              : "var(--ink-3)",
                        }}
                      />
                      <span>{item.sub}</span>
                    </div>
                  </div>
                </div>
              ))}
            </div>

            {/* Center Hub card */}
            <div
              ref={hubRef}
              className={`relative z-10 flex w-[176px] shrink-0 flex-col items-center gap-1.5 rounded-2xl border-2 bg-[var(--card)] px-4 py-5 text-center ${
                online > 0 ? "border-[var(--success)]/45" : "border-[var(--border-strong)]"
              }`}
            >
              <span className="inline-flex size-9 items-center justify-center rounded-xl border border-[var(--border)] bg-[var(--sunken)]">
                <Server className="size-4 text-[var(--ink)]" strokeWidth={1.75} />
              </span>
              <div className="text-[13.5px] font-semibold tracking-tight text-[var(--ink)]">Alex Hub</div>
              <div className="text-[10.5px] text-[var(--ink-3)]">{t`控制面 · SQLite WAL`}</div>
              <Badge size="sm" tone={online > 0 ? "success" : "neutral"} dot className="mt-0.5">
                {t`${online} 设备在线`}</Badge>
            </div>

            {/* Right compute nodes column */}
            <div className="relative z-10 flex w-[238px] shrink-0 flex-col gap-3">
              {shownNodes.length === 0 ? (
                <div className="rounded-xl border border-dashed border-[var(--border-strong)] bg-[var(--card)] px-4 py-5 text-center text-[12px] text-[var(--ink-3)]">{t`尚未配对设备`}</div>
              ) : (
                shownNodes.map((n) => {
                  const isOnline = n.Status === "online";
                  const isBusy = isOnline && (n.ActiveSlots ?? 0) > 0;
                  return (
                    <button
                      key={n.ID}
                      ref={(el) => {
                        nodeRefs.current[n.ID] = el;
                      }}
                      type="button"
                      onClick={() => navigate(`/nodes/${encodeURIComponent(n.ID)}`)}
                      className={`flex flex-col gap-2 rounded-xl border bg-[var(--card)] px-3.5 py-2.5 text-left transition-colors hover:border-[var(--border-strong)] ${
                        isBusy
                          ? "border-[var(--working)]/45"
                          : isOnline
                            ? "border-[var(--border-strong)]"
                            : "border-dashed border-[var(--border)] opacity-75"
                      }`}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-2">
                          <span
                            className="size-2 shrink-0 rounded-full"
                            style={{ background: isBusy ? "var(--working)" : isOnline ? "var(--success)" : "var(--ink-3)" }}
                          />
                          <span className="truncate text-[12.5px] font-semibold text-[var(--ink)]">{n.Name}</span>
                        </div>
                        <span className="shrink-0 font-mono text-[10.5px] tabular-nums text-[var(--ink-3)]">
                          {isOnline ? `${n.ActiveSlots ?? 0}/${n.SlotCap ?? slotCap}` : cannotConnect(n) ? t`连不上` : t`离线`}
                        </span>
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {(n.Harnesses ?? []).length === 0 ? (
                          <span className="text-[10.5px] text-[var(--ink-3)]">{t`无可用执行器`}</span>
                        ) : (
                          (n.Harnesses ?? []).map((h) => {
                            const hState = h.Health?.state ?? "healthy";
                            const isErr = isOnline && (h.Status === "stuck" || h.Status === "unavailable" || hState === "unavailable");
                            const isWarn =
                              isOnline &&
                              !isErr &&
                              (h.Status === "degraded" ||
                                h.Status === "needs_auth" ||
                                hState === "degraded" ||
                                hState === "needs_auth" ||
                                hState === "rate_limited");
                            const ready = isOnline && !isErr && !isWarn && (!h.Status || h.Status === "ready") && hState === "healthy";
                            const label = HARNESS_DISPLAY[h.Harness]?.label ?? h.Harness;
                            const suffix =
                              isErr
                                ? h.Status === "stuck" ? t`启动没反应` : t`不可用`
                                : h.Status === "needs_auth" || hState === "needs_auth"
                                  ? t`待认证`
                                  : hState === "rate_limited"
                                    ? t`限流`
                                    : isWarn
                                      ? t`降级`
                                      : "";
                            return (
                              <span
                                key={h.Harness}
                                title={`${label}${ready ? t` · 就绪` : suffix ? ` · ${suffix}` : t` · 不可用`}`}
                                className={`inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[10.5px] ${
                                  isErr
                                    ? "border-[var(--danger)]/40 bg-[var(--danger-soft)] text-[var(--danger-fg)]"
                                    : isWarn
                                      ? "border-[var(--attention)]/40 bg-[var(--attention-soft)] text-[var(--attention-fg)]"
                                      : "border-[var(--border)] bg-[var(--surface)] text-[var(--ink-2)]"
                                }`}
                              >
                                <ExecutorLogo executor={h.Harness} size="xs" variant="glyph" muted={!ready && !isWarn && !isErr} />
                                <span>{label}</span>
                                {suffix && <span className="font-medium opacity-90">{suffix}</span>}
                              </span>
                            );
                          })
                        )}
                      </div>
                    </button>
                  );
                })
              )}
              {extraCount > 0 && (
                <div className="text-center text-[10.5px] text-[var(--ink-3)]">{t`另有 ${extraCount} 台设备未在图内展开`}</div>
              )}
            </div>
          </div>

          {/* Mobile stacked summary (zero clipping) */}
          <div className="flex flex-col gap-3 md:hidden">
            <div className="flex flex-wrap items-center justify-center gap-2">
              {ingressItems.map((item) => (
                <span
                  key={item.key}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border)] bg-[var(--card)] px-2.5 py-1 text-[11.5px]"
                >
                  {item.key === "feishu" ? (
                    <ChannelLogo channel="feishu" size="xs" variant="glyph" />
                  ) : item.key === "cli" ? (
                    <Terminal className="size-3 text-[var(--ink-2)]" strokeWidth={1.75} />
                  ) : (
                    <Globe className="size-3 text-[var(--ink-2)]" strokeWidth={1.75} />
                  )}
                  <span>{item.label}</span>
                </span>
              ))}
            </div>
            <div className="flex items-center justify-center">
              <div className="flex items-center gap-2 rounded-xl border border-[var(--border-strong)] bg-[var(--card)] px-3.5 py-2 text-[12.5px] font-semibold">
                <Server className="size-3.5 text-[var(--ink-2)]" strokeWidth={1.75} />
                <span>Alex Hub</span>
                <Badge size="sm" tone={online > 0 ? "success" : "neutral"} dot>{t`${online} 在线`}</Badge>
              </div>
            </div>
            <div className="flex flex-col gap-2">
              {nodes.map((n) => {
                const isOnline = n.Status === "online";
                const isBusy = isOnline && (n.ActiveSlots ?? 0) > 0;
                return (
                  <button
                    key={n.ID}
                    type="button"
                    onClick={() => navigate(`/nodes/${encodeURIComponent(n.ID)}`)}
                    className="flex items-center justify-between gap-2 rounded-xl border border-[var(--border)] bg-[var(--card)] px-3 py-2 text-left text-[12px]"
                  >
                    <span className="flex min-w-0 items-center gap-2">
                      <span
                        className="size-2 shrink-0 rounded-full"
                        style={{ background: isBusy ? "var(--working)" : isOnline ? "var(--success)" : "var(--ink-3)" }}
                      />
                      <span className="truncate font-medium">{n.Name}</span>
                    </span>
                    <span className="flex shrink-0 items-center gap-1">
                      {(n.Harnesses ?? []).map((h) => (
                        <ExecutorLogo
                          key={h.Harness}
                          executor={h.Harness}
                          size="xs"
                          variant="glyph"
                          muted={!isOnline || (h.Status !== undefined && h.Status !== "ready")}
                        />
                      ))}
                    </span>
                  </button>
                );
              })}
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
