import { followLanguage } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  BarChart3,
  BookOpen,
  Bot,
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
  Search,
  Settings,
  Sun,
  Target,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { api } from "@/api/client";
import { reconnectIfCut, useHubEvents } from "@/api/useEvents";
import { Popover } from "@/components/affect/popover-clean";
import { Separator } from "@/components/affect/separator-clean";
import { Seats, usePhone, useSeat } from "@/components/look/Look";
import { Frame } from "@/components/shell/Frame";
import { setTheme, useDark } from "@/lib/appearance";
import { RemoteAccess } from "./RemoteAccess";
import { CommandPalette, paletteOpens } from "./CommandPalette";

const MOBILE_NAV = [
  { href: "/", label: t`总台`, icon: LayoutGrid },
  { href: "/progress", label: t`事项`, icon: Target },
  { href: "/c", label: t`对话`, icon: MessagesSquare },
  { href: "/automations", label: t`自动化`, icon: Clock },
  { href: "/nodes", label: t({ message: "设备", context: "导航" }), icon: Monitor },
] as const;

const MOBILE_MORE = [
  { href: "/models", label: t({ message: "模型", context: "导航" }), icon: Layers },
  { href: "/channels", label: t`渠道`, icon: Link2 },
  { href: "/profiles", label: t({ message: "Profile", context: "导航" }), icon: Bot },
  { href: "/projects", label: t`项目`, icon: FolderKanban },
  { href: "/repositories", label: t`仓库`, icon: BookMarked },
  { href: "/telemetry", label: t`可观测`, icon: BarChart3 },
  { href: "/knowledge", label: t`知识库`, icon: BookOpen },
  { href: "/settings", label: t`设置`, icon: Settings },
] as const;

function isRouteActive(pathname: string, href: string): boolean {
  if (href === "/progress" && (pathname === "/missions" || pathname.startsWith("/missions/"))) return true;
  if (href === "/") return pathname === "/";
  return pathname === href || pathname.startsWith(`${href}/`);
}

/** 有几件在等你，压在图标角上。 */
function OwnerCount({ n }: { n: number }) {
  return n > 0 && (
    <span aria-hidden="true" data-owner-count className="absolute -top-1.5 left-2.5 min-w-4 rounded-full bg-[var(--attention-fg)] px-1 text-center text-[10px] leading-4 font-medium tabular-nums text-[var(--surface)]">
      {n}
    </span>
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
  useEffect(() => { document.title = ownerCount ? `(${ownerCount}) Alex` : "Alex"; }, [ownerCount]);
  const [pathname] = useLocation();
  const phone = usePhone();
  const [left, turnLeft] = useSeat("left", "900px");
  const [right, sit] = useState(false);
  const [slots, setSlots] = useState<{ right: HTMLElement | null; bar: HTMLElement | null }>({ right: null, bar: null });
  const onSlots = useMemo(() => ({ right: (right: HTMLElement | null) => setSlots((was) => ({ ...was, right })), bar: (bar: HTMLElement | null) => setSlots((was) => ({ ...was, bar })) }), []);
  const seats = useMemo(() => ({ ...slots, sit }), [slots]);
  const [paletteOpen, setPaletteOpen] = useState(false);
  useEffect(() => paletteOpens(() => setPaletteOpen(true)), []);
  const [moreOpen, setMoreOpen] = useState(false);
  const dark = useDark();

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen((v) => !v);
      } else if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "b") {
        e.preventDefault();
        turnLeft();
      } else if (e.key === "Escape") {
        setPaletteOpen(false);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [turnLeft]);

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
  const unread = statusQ.data?.unread_threads ?? 0;
  // The page may well be behind others when something is due.
  useEffect(() => { document.title = unread > 0 ? `(${unread}) Alex` : "Alex"; }, [unread]);

  const seated = { "--sh-l": left ? "304px" : "0px", "--sh-r": right ? "304px" : "0px" } as CSSProperties;
  return (
    <Seats value={seats}>
    <div data-lost={lost || undefined} style={seated} className="relative flex h-dvh w-full overflow-hidden bg-[var(--canvas)] text-[var(--ink)]">
      {!phone && <Frame left={left} right={right} onLeft={turnLeft} owner={ownerCount} unread={unread} lost={lost} onSlots={onSlots} />}
      {/* 页面不在外壳那层样式里面，照外壳留出来的那一块摆着。手机上它就是整个窗口。 */}
      <main className={"flex min-w-0 flex-col overflow-hidden bg-[var(--surface)] " + (phone ? "flex-1 pb-14" : "sh-main")}>
        <RemoteAccess trouble={lost ? { lost, readAt: statusQ.dataUpdatedAt, told: pathname === "/" } : stale ? { lost, readAt: progress.dataUpdatedAt } : undefined} />
        {children}
      </main>

      {/* Mobile 5-tab bar; everything else is in 更多 */}
      {phone && <nav className="fixed right-0 bottom-0 left-0 z-20 flex h-14 items-center justify-around border-t border-[var(--border)] bg-[var(--surface)]">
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
                {href === "/progress" && <OwnerCount n={ownerCount} />}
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
              moreOpen || MOBILE_MORE.some(({ href }) => isRouteActive(pathname, href))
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
              {MOBILE_MORE.map(({ href, label, icon: Icon }) => (
                <Link
                  key={href}
                  href={href}
                  onClick={() => setMoreOpen(false)}
                  className={`flex items-center gap-2 rounded-lg px-2.5 py-2 text-[13px] no-underline ${
                    isRouteActive(pathname, href)
                      ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                      : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                  }`}
                >
                  <Icon className="size-4 shrink-0" strokeWidth={1.75} />
                  <span>{label}</span>
                </Link>
              ))}
              <Separator className="my-1" />
              <button
                type="button"
                onClick={() => {
                  setTheme(dark ? "light" : "dark");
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
      </nav>}

      <CommandPalette
        open={paletteOpen}
        onOpenChange={setPaletteOpen}
        onToggleTheme={() => setTheme(dark ? "light" : "dark")}
        onToggleSidebar={turnLeft}
        dark={dark}
      />
    </div>
    </Seats>
  );
}
