import { followLanguage } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  BarChart3,
  BookOpen,
  Clock,
  FolderKanban,
  BookMarked,
  Layers,
  LayoutGrid,
  Link2,
  MessagesSquare,
  Monitor,
  Moon,
  MoreHorizontal,
  PanelLeft,
  Search,
  Settings,
  Sun,
  Target,
} from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { api } from "@/api/client";
import { reconnectIfCut, useHubEvents } from "@/api/useEvents";
import { Button } from "@/components/affect/button-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Popover } from "@/components/affect/popover-clean";
import { Separator } from "@/components/affect/separator-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { RemoteAccess } from "./RemoteAccess";
import { CommandPalette } from "./CommandPalette";

const NAV_WORK = [
  { href: "/", label: t`总台`, icon: LayoutGrid },
  { href: "/progress", label: t`事项`, icon: Target },
  { href: "/c", label: t`对话`, icon: MessagesSquare },
  { href: "/projects", label: t`项目`, icon: FolderKanban },
  { href: "/automations", label: t`自动化`, icon: Clock },
] as const;

const NAV_RES = [
  { href: "/repositories", label: t`仓库`, icon: BookMarked },
  { href: "/channels", label: t`渠道`, icon: Link2 },
  { href: "/nodes", label: t({ message: "设备", context: "导航" }), icon: Monitor },
  { href: "/models", label: t({ message: "模型", context: "导航" }), icon: Layers },
  { href: "/telemetry", label: t`可观测`, icon: BarChart3 },
  { href: "/knowledge", label: t`知识库`, icon: BookOpen },
  { href: "/settings", label: t`设置`, icon: Settings },
] as const;

const MOBILE_NAV = [
  { href: "/", label: t`总台`, icon: LayoutGrid },
  { href: "/c", label: t`对话`, icon: MessagesSquare },
  { href: "/automations", label: t`自动化`, icon: Clock },
  { href: "/nodes", label: t({ message: "设备", context: "导航" }), icon: Monitor },
  { href: "/models", label: t({ message: "模型", context: "导航" }), icon: Layers },
] as const;

function isRouteActive(pathname: string, href: string): boolean {
  if (href === "/progress" && (pathname === "/missions" || pathname.startsWith("/missions/"))) return true;
  if (href === "/") return pathname === "/";
  return pathname === href || pathname.startsWith(`${href}/`);
}

function readInitialDark(): boolean {
  if (typeof window === "undefined") return false;
  const saved = window.localStorage.getItem("alex-theme");
  if (saved) return saved === "dark";
  return window.matchMedia?.("(prefers-color-scheme: dark)").matches ?? false;
}

function formatCompactTokens(n: number): string {
  if (!n || n <= 0) return "0";
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(n >= 100_000 ? 0 : 1)}k`;
  return String(Math.round(n));
}

function UsageSparkline({ buckets }: { buckets: number[] }) {
  const arr = Array.from({ length: 5 }, (_, i) => Math.max(0, buckets[i] ?? 0));
  const max = Math.max(...arr, 1);
  return (
    <svg
      width={22}
      height={12}
      viewBox="0 0 22 12"
      aria-hidden="true"
      className="shrink-0"
    >
      {arr.map((v, i) => {
        const h = v > 0 ? Math.max(2.5, Math.round((v / max) * 11)) : 2;
        return (
          <rect
            key={i}
            x={i * 4.5}
            y={12 - h}
            width={3}
            height={h}
            rx={1}
            fill={v > 0 ? "var(--working)" : "var(--border-strong)"}
            opacity={v > 0 ? 0.55 + (i / 4) * 0.45 : 0.7}
          />
        );
      })}
    </svg>
  );
}

function Unread({ count }: { count: number }) {
  return (
    <span
      data-unread
      role="img"
      aria-label={t`${count} 条对话有没看过的消息`}
      className="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-[var(--primary)] px-1 text-[10px] font-semibold tabular-nums text-[var(--on-primary)]"
    >
      {count}
    </span>
  );
}

export function Shell({ children }: { children: ReactNode }) {
  useHubEvents();
  // Use one fallback timer for the sidebar, status panels and conversation list.
  const progress = useQuery({ queryKey: ["progress"], queryFn: api.progress, refetchInterval: 20000 });
  const ownerCount = progress.data?.owner.length ?? 0;
  const [pathname, navigate] = useLocation();
  const [collapsed, setCollapsed] = useState(false);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [moreOpen, setMoreOpen] = useState(false);
  const [usageOpen, setUsageOpen] = useState(false);
  const [dark, setDark] = useState(readInitialDark);
  const usageAnchorRef = useRef<HTMLButtonElement | null>(null);

  useEffect(() => {
    const root = document.documentElement;
    root.setAttribute("data-theme", dark ? "dark" : "light");
    root.classList.toggle("dark", dark);
    window.localStorage.setItem("alex-theme", dark ? "dark" : "light");
  }, [dark]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen((v) => !v);
      } else if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "b") {
        e.preventDefault();
        setCollapsed((v) => !v);
      } else if (e.key === "Escape") {
        setPaletteOpen(false);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status, refetchInterval: (q) => (q.state.errorUpdatedAt > q.state.dataUpdatedAt ? 2000 : 10000) });
  const qc = useQueryClient();
  // 还没读到过时，每次重试 isError 都会先变回 false，照它写就会一闪一闪，还当成恢复了。
  const lost = statusQ.errorUpdatedAt > statusQ.dataUpdatedAt;
  const stale = !lost && progress.errorUpdatedAt > progress.dataUpdatedAt;
  const wasLost = useRef(false);
  useEffect(() => {
    // Live updates may take up to half a minute more to connect. What happened meanwhile must not wait for them.
    // 断着的时候发出去的读取不会有回音了，不取消就一直等到超时。
    if (wasLost.current && !lost) {
      reconnectIfCut();
      void qc.cancelQueries().then(() => qc.invalidateQueries());
    }
    wasLost.current = lost;
  }, [lost, qc]);
  const config = statusQ.data?.runtime_config;
  useEffect(() => { if (config) followLanguage(config.language ?? "zh"); }, [config]);
  const approvalsQ = useQuery({ queryKey: ["approvals", "pending"], queryFn: () => api.approvals("pending"), refetchInterval: 10000 });
  const feishuQ = useQuery({ queryKey: ["feishu", "status"], queryFn: api.feishuStatus, refetchInterval: 10000 });
  const usageQ = useQuery({
    queryKey: ["telemetry", "usage", "24h"],
    queryFn: () => api.telemetryUsage("24h"),
    refetchInterval: 30000,
  });
  const unread = statusQ.data?.unread_threads ?? 0;
  // The page may well be behind others when something is due.
  useEffect(() => { document.title = unread > 0 ? `(${unread}) Alex` : "Alex"; }, [unread]);
  const pendingCount = approvalsQ.data?.length ?? statusQ.data?.pending_approvals ?? 0;
  const feishuDotColor = feishuQ.data?.last_error
    ? "var(--danger)"
    : feishuQ.data?.needs_owner
      ? "var(--attention)"
      : feishuQ.data?.running
        ? "var(--success)"
        : feishuQ.data?.configured
          ? "var(--ink-3)"
          : null;
  const feishuLabel = feishuQ.data?.last_error
    ? t`异常`
    : feishuQ.data?.needs_owner
      ? t`没填账号`
      : feishuQ.data?.running
        ? t`运行中`
        : feishuQ.data?.configured
          ? t`已停止`
          : t`未接入`;
  const nodesOnline = statusQ.data?.nodes_online ?? 0;
  const nodesTotal = statusQ.data?.nodes_total ?? 0;
  const usageTotals = usageQ.data?.totals;
  const todayTokens = (usageTotals?.input_tokens ?? 0) + (usageTotals?.output_tokens ?? 0);
  const cachePct = Math.round((usageTotals?.cache_hit_rate ?? 0) * 100);
  const hourlyBuckets = usageQ.data?.hourly_tokens ?? [];
  const todayByHarness = usageQ.data?.by_harness ?? [];
  const todayCost = usageTotals?.total_cost_usd ?? 0;
  const compactUsageLine = todayTokens > 0
    ? `${formatCompactTokens(todayTokens)}${usageTotals?.input_tokens ? t` · ${cachePct}% 缓存` : " tok"}`
    : "0 tok";

  return (
    <div data-lost={lost || undefined} className="flex h-dvh w-full overflow-hidden bg-[var(--canvas)] text-[var(--ink)]">
      {/* Desktop seamless L1 sidebar (matches approved refinement prototype) */}
      <aside
        className={`hidden shrink-0 flex-col border-r border-[var(--border)] bg-[var(--canvas)] transition-[width] duration-150 md:flex ${
          collapsed ? "w-[56px] items-center" : "w-[212px]"
        }`}
      >
        <div
          className={`flex h-[40px] w-full shrink-0 items-center border-b border-[var(--hairline)] ${
            collapsed ? "justify-center px-1" : "justify-between gap-2 px-3"
          }`}
        >
          <div className="flex min-w-0 items-center gap-2">
            <span
              aria-hidden="true"
              className="inline-flex size-[22px] shrink-0 items-center justify-center rounded-[6px] border border-[var(--border-strong)] bg-[var(--card)] text-[11.5px] font-semibold text-[var(--ink)]"
            >
              A
            </span>
            {!collapsed && (
              <span className="truncate text-[13px] font-semibold tracking-tight text-[var(--ink)]">Alex</span>
            )}
          </div>
          {!collapsed && (
            <div className="flex shrink-0 items-center gap-0.5">
              <IconButton
                label={t`搜索 (⌘K)`}
                size="sm"
                onClick={() => setPaletteOpen(true)}
                icon={<Search className="size-3.5" strokeWidth={1.75} />}
              />
              <IconButton
                label={t`折叠侧栏 (⌘B)`}
                size="sm"
                onClick={() => setCollapsed(true)}
                icon={<PanelLeft className="size-3.5" strokeWidth={1.75} />}
              />
            </div>
          )}
        </div>

        {collapsed && (
          <div className="pt-2">
            <IconButton
              label={t`搜索 (⌘K)`}
              size="sm"
              onClick={() => setPaletteOpen(true)}
              icon={<Search className="size-3.5" strokeWidth={1.75} />}
            />
          </div>
        )}

        <nav className={`flex min-h-0 flex-1 flex-col overflow-y-auto px-2 py-1 ${collapsed ? "items-center gap-1 pt-2" : "gap-1"}`}>
          <div className={`flex flex-col gap-0.5 ${collapsed ? "items-center" : "w-full"}`}>
            {!collapsed && <div className="px-2 pt-2.5 pb-1 text-[10.5px] font-medium text-[var(--ink-3)]">{t`工作`}</div>}
            {NAV_WORK.map(({ href, label, icon: Icon }) => {
              const active = isRouteActive(pathname, href);
              return (
                <Link
                  key={href}
                  href={href}
                  title={collapsed ? label : undefined}
                  className={`flex h-[30px] items-center gap-2 rounded-[7px] px-2 text-[13px] no-underline transition-colors ${
                    collapsed ? "w-9 justify-center px-0" : "w-full"
                  } ${
                    active
                      ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                      : "text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
                  }`}
                >
                  <Icon className="size-4 shrink-0" strokeWidth={1.75} />
                  {!collapsed && <span className="flex-1 truncate">{label}</span>}
                  {!collapsed && href === "/progress" && ownerCount > 0 && (
                    <span aria-hidden="true" className="rounded-full bg-[var(--attention-soft)] px-1.5 text-[11px] font-medium tabular-nums text-[var(--attention-fg)]">{ownerCount}</span>
                  )}
                  {!collapsed && href === "/c" && unread > 0 && <Unread count={unread} />}
                  {!collapsed && href === "/" && pendingCount > 0 && (
                    <span className="inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-[var(--primary)] px-1.5 text-[10.5px] font-semibold tabular-nums text-[var(--on-primary)]">
                      {pendingCount}
                    </span>
                  )}
                </Link>
              );
            })}
          </div>

          <div className={`flex flex-col gap-0.5 ${collapsed ? "items-center" : "w-full"}`}>
            {!collapsed && <div className="px-2 pt-2.5 pb-1 text-[10.5px] font-medium text-[var(--ink-3)]">{t`资源与配置`}</div>}
            {NAV_RES.map(({ href, label, icon: Icon }) => {
              const active = isRouteActive(pathname, href);
              return (
                <Link
                  key={href}
                  href={href}
                  title={collapsed ? label : undefined}
                  className={`flex h-[30px] items-center gap-2 rounded-[7px] px-2 text-[13px] no-underline transition-colors ${
                    collapsed ? "w-9 justify-center px-0" : "w-full"
                  } ${
                    active
                      ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                      : "text-[var(--ink-2)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
                  }`}
                >
                  <Icon className="size-4 shrink-0" strokeWidth={1.75} />
                  {!collapsed && <span className="flex-1 truncate">{label}</span>}
                  {!collapsed && href === "/channels" && feishuDotColor && (
                    <span
                      className="size-1.5 shrink-0 rounded-full"
                      style={{ background: feishuDotColor }}
                      title={t`飞书${feishuLabel}`}
                    />
                  )}
                  {!collapsed && href === "/nodes" && statusQ.data && (
                    <span
                      data-now
                      className="inline-flex shrink-0 items-center gap-1 font-mono text-[11px] tabular-nums text-[var(--ink-3)]"
                      title={t`在线设备 ${statusQ.data.nodes_online}/${statusQ.data.nodes_total}`}
                    >
                      <span
                        className="size-1.5 rounded-full"
                        style={{ background: statusQ.data.nodes_online > 0 ? "var(--success)" : "var(--ink-3)" }}
                      />
                      {statusQ.data.nodes_online}/{statusQ.data.nodes_total}
                    </span>
                  )}
                </Link>
              );
            })}
          </div>
        </nav>

        {collapsed ? (
          <div className="flex w-full shrink-0 flex-col items-center gap-1 border-t border-[var(--border)] p-2">
            <IconButton
              label={t`今日用量 ${compactUsageLine}`}
              size="sm"
              onClick={() => navigate("/telemetry")}
              icon={<BarChart3 className="size-4" strokeWidth={1.75} />}
            />
            <IconButton
              label={t`切换主题`}
              size="sm"
              onClick={() => setDark((d) => !d)}
              icon={dark ? <Sun className="size-4" strokeWidth={1.75} /> : <Moon className="size-4" strokeWidth={1.75} />}
            />
            <IconButton
              label={t`展开侧栏 (⌘B)`}
              size="sm"
              onClick={() => setCollapsed(false)}
              icon={<PanelLeft className="size-4" strokeWidth={1.75} />}
            />
          </div>
        ) : (
          <div className="flex w-full shrink-0 flex-col gap-1 border-t border-[var(--border)] p-2">
            {/* Row 1: Single-line compact status */}
            <div data-now className="flex min-w-0 items-center gap-1.5 whitespace-nowrap px-1 text-[11px] text-[var(--ink-3)]">
              <Link
                href="/nodes"
                className="inline-flex min-w-0 items-center gap-1 rounded px-0.5 text-[var(--ink-3)] no-underline transition-colors hover:text-[var(--ink)]"
              >
                <span
                  className="size-1.5 shrink-0 rounded-full"
                  style={{ background: nodesOnline > 0 ? "var(--success)" : "var(--ink-3)" }}
                />
                <span className="truncate tabular-nums">{statusQ.data ? t`设备 ${nodesOnline}/${nodesTotal}` : t`设备 —`}</span>
              </Link>
{feishuQ.data?.configured && <>
              <span aria-hidden="true" className="opacity-45">·</span>
              <Link
                href="/channels"
                className="inline-flex min-w-0 items-center gap-1 rounded px-0.5 text-[var(--ink-3)] no-underline transition-colors hover:text-[var(--ink)]"
              >
                <span
                  className="size-1.5 shrink-0 rounded-full"
                  style={{ background: feishuDotColor ?? "var(--border-strong)" }}
                />
                <span className="truncate">{t`飞书${feishuLabel}`}</span>
              </Link></>}
            </div>

            {/* Row 2: Two-line usage button (top: label + 5-bar sparkline, bottom: non-wrapping metric) + 28px theme button */}
            <div className="relative flex w-full items-center gap-1">
              <button
                ref={usageAnchorRef}
                type="button"
                aria-haspopup="dialog"
                aria-expanded={usageOpen}
                onClick={() => setUsageOpen((v) => !v)}
                className={`flex min-w-0 flex-1 flex-col gap-1 rounded-[7px] px-1.5 py-1.5 text-left transition-colors ${
                  usageOpen ? "bg-[var(--fill-strong)]" : "hover:bg-[var(--fill)]"
                }`}
              >
                <div className="flex w-full items-center justify-between gap-1.5">
                  <span className="text-[10.5px] leading-none text-[var(--ink-3)]">{t`今日用量`}</span>
                  <UsageSparkline buckets={hourlyBuckets} />
                </div>
                <div className="truncate whitespace-nowrap font-mono text-[11px] leading-tight tabular-nums text-[var(--ink-2)]">
                  {compactUsageLine}
                </div>
              </button>
              <IconButton
                label={t`切换主题`}
                size="sm"
                className="size-7 shrink-0"
                onClick={() => setDark((d) => !d)}
                icon={dark ? <Sun className="size-3.5" strokeWidth={1.75} /> : <Moon className="size-3.5" strokeWidth={1.75} />}
              />
              <Popover
                open={usageOpen}
                onClose={() => setUsageOpen(false)}
                anchor={usageAnchorRef}
                side="top"
                align="start"
                offset={8}
                width={260}
                className="p-3"
              >
                <div className="flex flex-col gap-2.5">
                  <div className="flex items-center justify-between gap-2 border-b border-[var(--hairline)] pb-2">
                    <span className="text-[12.5px] font-semibold text-[var(--ink)]">{t`今日用量`}</span>
                    <span className="font-mono text-[11px] tabular-nums text-[var(--ink-3)]">
                      {todayTokens > 0 ? `${formatCompactTokens(todayTokens)} tok` : "0 tok"}
                    </span>
                  </div>
                  {todayByHarness.length === 0 ? (
                    <div className="text-[12px] text-[var(--ink-3)]">{t`最近 24 小时暂无用量记录。`}</div>
                  ) : (
                    <div className="flex flex-col gap-1.5">
                      {todayByHarness.map((row) => (
                        <div key={row.key} className="flex items-center justify-between gap-2 text-[12px]">
                          <span className="inline-flex min-w-0 items-center gap-1.5 text-[var(--ink-2)]">
                            <ExecutorLogo executor={row.key} size="xs" variant="glyph" />
                            <span className="truncate">{HARNESS_DISPLAY[row.key]?.label ?? row.label}</span>
                          </span>
                          <span className="shrink-0 font-mono text-[11px] tabular-nums text-[var(--ink-3)]">
                            {t`${formatCompactTokens(row.total_tokens)} · ${row.runs} 次`}</span>
                        </div>
                      ))}
                    </div>
                  )}
                  <div className="flex flex-col gap-1 rounded-lg bg-[var(--sunken)] px-2.5 py-2 text-[11px] text-[var(--ink-2)]">
                    <div className="flex items-center justify-between">
                      <span>{t`输入缓存命中率`}</span>
                      <span className="font-mono tabular-nums text-[var(--ink)]">{usageTotals?.input_tokens ? cachePct + "%" : "—"}</span>
                    </div>
                    <div className="truncate text-[var(--ink-3)] tabular-nums">{t`估 $${todayCost.toFixed(2)} · 订阅制仅作参考口径`}</div>
                  </div>
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={() => {
                      setUsageOpen(false);
                      navigate("/telemetry");
                    }}
                  >{t`查看可观测`}</Button>
                </div>
              </Popover>
            </div>
          </div>
        )}
      </aside>

      {/* Main seamless full-bleed workspace (zero margin/radius/border/shadow) */}
      <main className="flex min-w-0 flex-1 flex-col overflow-hidden bg-[var(--surface)] pb-14 md:pb-0">
        <RemoteAccess trouble={lost ? { lost, readAt: statusQ.dataUpdatedAt } : stale ? { lost, readAt: progress.dataUpdatedAt } : undefined} />
        {children}
      </main>

      {/* Mobile 5-tab bar + 更多 Popover (all 7 destinations reachable on 390px) */}
      <nav className="fixed right-0 bottom-0 left-0 z-20 flex h-14 items-center justify-around border-t border-[var(--border)] bg-[var(--surface)] md:hidden">
        {MOBILE_NAV.map(({ href, label, icon: Icon }) => {
          const active = isRouteActive(pathname, href);
          return (
            <Link
              key={href}
              href={href}
              onClick={() => setMoreOpen(false)}
              className={`flex h-full flex-1 flex-col items-center justify-center gap-0.5 text-[10.5px] no-underline ${
                active ? "font-semibold text-[var(--ink)]" : "text-[var(--ink-3)]"
              }`}
            >
              <span className="relative">
                <Icon className="size-4" strokeWidth={1.75} />
                {href === "/c" && unread > 0 && <span className="absolute -top-1.5 left-2.5"><Unread count={unread} /></span>}
              </span>
              <span>{label}</span>
            </Link>
          );
        })}
        <div className="relative flex h-full flex-1 items-center justify-center">
          <button
            type="button"
            aria-label={t`更多页面`}
            aria-expanded={moreOpen}
            onClick={() => setMoreOpen((v) => !v)}
            className={`flex h-full w-full flex-col items-center justify-center gap-0.5 text-[10.5px] ${
              isRouteActive(pathname, "/missions") || isRouteActive(pathname, "/projects") || isRouteActive(pathname, "/repositories") || isRouteActive(pathname, "/channels") || isRouteActive(pathname, "/telemetry") || isRouteActive(pathname, "/settings") || isRouteActive(pathname, "/knowledge") || isRouteActive(pathname, "/progress") || moreOpen
                ? "font-semibold text-[var(--ink)]"
                : "text-[var(--ink-3)]"
            }`}
          >
            <MoreHorizontal className="size-4" strokeWidth={1.75} />
            <span>{t`更多`}</span>
          </button>
          <Popover
            open={moreOpen}
            onClose={() => setMoreOpen(false)}
            side="top"
            align="end"
            offset={8}
            width={176}
            className="p-1.5"
          >
            <div className="flex flex-col gap-0.5">
              <button
                type="button"
                onClick={() => {
                  setMoreOpen(false);
                  setPaletteOpen(true);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[13px] text-[var(--ink-2)] hover:bg-[var(--fill)]"
              >
                <Search className="size-4 shrink-0" strokeWidth={1.75} />
                <span>{t`搜索`}</span>
              </button>
              <Link
                href="/progress"
                onClick={() => setMoreOpen(false)}
                className={`flex items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] no-underline ${
                  isRouteActive(pathname, "/progress")
                    ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                    : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                }`}
              >
                <Target className="size-4 shrink-0" strokeWidth={1.75} />
                <span>{t`事项`}</span>
              </Link>
              <Link
                href="/channels"
                onClick={() => setMoreOpen(false)}
                className={`flex items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] no-underline ${
                  isRouteActive(pathname, "/channels")
                    ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                    : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                }`}
              >
                <Link2 className="size-4 shrink-0" strokeWidth={1.75} />
                <span>{t`渠道`}</span>
              </Link>
              <Link
                href="/projects"
                onClick={() => setMoreOpen(false)}
                className={`flex items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] no-underline ${
                  isRouteActive(pathname, "/projects")
                    ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                    : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                }`}
              >
                <FolderKanban className="size-4 shrink-0" strokeWidth={1.75} />
                <span>{t`项目`}</span>
              </Link>
              <Link
                href="/repositories"
                onClick={() => setMoreOpen(false)}
                className={`flex items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] no-underline ${
                  isRouteActive(pathname, "/repositories")
                    ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                    : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                }`}
              >
                <BookMarked className="size-4 shrink-0" strokeWidth={1.75} />
                <span>{t`仓库`}</span>
              </Link>
              <Link
                href="/telemetry"
                onClick={() => setMoreOpen(false)}
                className={`flex items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] no-underline ${
                  isRouteActive(pathname, "/telemetry")
                    ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                    : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                }`}
              >
                <BarChart3 className="size-4 shrink-0" strokeWidth={1.75} />
                <span>{t`可观测`}</span>
              </Link>
              <Link
                href="/knowledge"
                onClick={() => setMoreOpen(false)}
                className={`flex items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] no-underline ${
                  isRouteActive(pathname, "/knowledge")
                    ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                    : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                }`}
              >
                <BookOpen className="size-4 shrink-0" strokeWidth={1.75} />
                <span>{t`知识库`}</span>
              </Link>
              <Link
                href="/settings"
                onClick={() => setMoreOpen(false)}
                className={`flex items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] no-underline ${
                  isRouteActive(pathname, "/settings")
                    ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                    : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                }`}
              >
                <Settings className="size-4 shrink-0" strokeWidth={1.75} />
                <span>{t`设置`}</span>
              </Link>
              <Separator className="my-1" />
              <button
                type="button"
                onClick={() => {
                  setDark((d) => !d);
                  setMoreOpen(false);
                }}
                className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[13px] text-[var(--ink-2)] hover:bg-[var(--fill)]"
              >
                {dark ? <Sun className="size-4 shrink-0" strokeWidth={1.75} /> : <Moon className="size-4 shrink-0" strokeWidth={1.75} />}
                <span>{dark ? t`浅色模式` : t`深色模式`}</span>
              </button>
            </div>
          </Popover>
        </div>
      </nav>

      <CommandPalette
        open={paletteOpen}
        onOpenChange={setPaletteOpen}
        onToggleTheme={() => setDark((d) => !d)}
        onToggleSidebar={() => setCollapsed((v) => !v)}
        dark={dark}
      />
    </div>
  );
}
