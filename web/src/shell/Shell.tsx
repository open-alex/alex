import { followLanguage } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { PanelLeft } from "lucide-react";
import { useLocation } from "wouter";
import { api } from "@/api/client";
import { readProgress } from "@/api/waits";
import { reconnectIfCut, useHubEvents } from "@/api/useEvents";
import { FilePreview } from "@/components/preview/FilePreview";
import { usePreviews, closePreview } from "@/components/preview/opened";
import { LEFT_WIDTH, Seats, usePhone, useSeat } from "@/components/look/Look";
import { Safe } from "@/components/Safe";
import { Frame, handOver } from "@/components/shell/Frame";
import { TreeFilter } from "@/components/shell/Tree";
import type { Filter } from "@/components/shell/twigs";
import { Phone } from "@/components/shell/Phone";
import { useDeskId } from "@/components/home/Desk";
import { dropPanes } from "@/components/shell/panes";
import { HOME, placeOf, threadAt } from "@/components/shell/pages";
import { toast } from "@/components/shell/Toast";
import { IconButton } from "@/components/kit/button";
import { setTheme, useDark } from "@/lib/appearance";
import { decisions } from "@/lib/workStatus";
import { RemoteAccess } from "./RemoteAccess";
import { CommandPalette, paletteOpens } from "./CommandPalette";

function modalOpen() {
  return !!document.querySelector('dialog[open], [aria-modal="true"]:not([inert]):not([hidden]), .hm-menu:not([inert])');
}

export function Shell({ children }: { children: ReactNode }) {
  useHubEvents();
  // Use one fallback timer for the sidebar, status panels and conversation list.
  const progress = useQuery({ queryKey: ["progress"], queryFn: readProgress, refetchInterval: 20000 });
  const ownerCount = decisions(progress.data).length;
  const [pathname, navigate] = useLocation();
  const desk = useDeskId();
  const atDesk = !!desk && threadAt(pathname) === desk;
  useEffect(() => {
    if (desk) dropPanes([desk]);
    if (atDesk) navigate(HOME, { replace: true });
  }, [desk, atDesk, navigate]);
  const phone = usePhone();
  const treeFilter = useState<Filter>("recent");
  const [left, turnLeft] = useSeat("left", "900px");
  const [seated, sit] = useState("");
  // 右边开着文件时，「现在」那一栏先让开。
  const { page, open: previewing } = usePreviews();
  const right = previewing ? "" : seated;
  const nextRef = useRef<() => unknown>(() => {});
  const [slots, setSlots] = useState<{ right: HTMLElement | null; bar: HTMLElement | null }>({ right: null, bar: null });
  const onSlots = useMemo(() => ({ right: (right: HTMLElement | null) => setSlots((was) => ({ ...was, right })), bar: (bar: HTMLElement | null) => setSlots((was) => ({ ...was, bar })) }), []);
  const seats = useMemo(() => ({ ...slots, sit, giveWay: previewing ? () => closePreview(page) : undefined, next: ownerCount ? () => void nextRef.current() : undefined }), [slots, previewing, page, ownerCount]);
  const [paletteOpen, setPaletteOpen] = useState(false);
  useEffect(() => paletteOpens(() => setPaletteOpen(true)), []);
  const dark = useDark();

  // The left tree may be filtered or paged. Use the same order as the
  // owner's work list and visit each thread at most once in a cycle.
  const pending = useRef<symbol | null>(null);
  const refetch = progress.refetch;
  useEffect(() => () => { pending.current = null; }, [pathname]);
  const nextConversation = useCallback(async () => {
    if (pending.current) return;
    const request = Symbol();
    pending.current = request;
    const from = window.location.href;
    const stillHere = () => pending.current === request && window.location.href === from;
    try {
      const response = await refetch({ cancelRefetch: false, throwOnError: true });
      if (!stillHere() || modalOpen()) return;
      if (!response.data || response.isError || response.isPaused) {
        toast(t`暂时读不到待处理对话`, { bad: true });
        return;
      }
      const ids = [...new Set(decisions(response.data).flatMap(row => row.thread_id ? [row.thread_id] : []))];
      const current = pathname === HOME ? desk : threadAt(pathname);
      const index = current ? ids.indexOf(current) : -1;
      const target = ids[index + 1] ?? ids[0];
      if (!target || target === current) {
        toast(t`没有其他等你处理的对话`);
        return;
      }
      navigate(target === desk ? HOME : "/c/" + encodeURIComponent(target));
    } catch {
      if (stillHere()) toast(t`暂时读不到待处理对话`, { bad: true });
    } finally {
      if (pending.current === request) pending.current = null;
    }
  }, [navigate, pathname, refetch, desk]);

  useEffect(() => { nextRef.current = nextConversation; });

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing || e.keyCode === 229 || e.repeat || e.getModifierState("AltGraph")) return;
      if (e.key === "Escape") {
        pending.current = null;
        setPaletteOpen(false);
        return;
      }
      if (e.metaKey === e.ctrlKey) return;
      const key = e.key.toLowerCase();
      if (e.altKey) {
        // On macOS Option+A can produce a non-ASCII key value.
        if (e.shiftKey || (e.code !== "KeyA" && key !== "a") || paletteOpen || modalOpen()) return;
        if (e.target instanceof Element && e.target.closest('input, select, textarea, [contenteditable="true"]:not(.composer-editor *)')) return;
        e.preventDefault();
        void nextConversation();
      } else if ((!e.shiftKey && key === "k") || (e.shiftKey && key === "p")) {
        if (!paletteOpen && modalOpen()) return;
        e.preventDefault();
        pending.current = null;
        setPaletteOpen((v) => !v);
      } else if (!e.shiftKey && key === "b") {
        e.preventDefault();
        turnLeft();
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [turnLeft, nextConversation, paletteOpen]);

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
  // 这一页多半在别的窗口后面。有等他的写几件，没有就写几条没看过。
  const due = ownerCount || unread;
  useEffect(() => { document.title = due ? `(${due}) Alex` : "Alex"; }, [due]);

  const room = { "--sh-l": left ? LEFT_WIDTH : "0px", "--sh-r": right || "0px" } as CSSProperties;
  return (
    <Seats value={seats}>
    <TreeFilter value={treeFilter}>
    <div data-lost={lost || undefined} style={room} className="relative flex h-dvh w-full overflow-hidden bg-[var(--canvas)] text-[var(--ink)]">
      {!phone && <Safe name={t`左侧栏`} className="absolute inset-y-0 left-0 w-[var(--sh-l)] py-6"><Frame left={left} right={right} onLeft={turnLeft} owner={ownerCount} lost={lost} onSlots={onSlots} onNext={nextConversation} /></Safe>}
      {/* 页面不在外壳那层样式里面，照外壳留出来的那一块摆着。手机上它就是整个窗口。 */}
      <main className={"flex min-w-0 flex-col overflow-hidden bg-[var(--surface)] " + (phone ? "sh-page flex-1" : "sh-main")} data-place={phone ? undefined : placeOf(pathname)}>
        <RemoteAccess trouble={lost ? { lost, readAt: statusQ.dataUpdatedAt, told: pathname === "/" } : stale ? { lost, readAt: progress.dataUpdatedAt } : undefined} />
        <div className="fp-room"><div className="fp-beside">{!atDesk && children}</div><FilePreview /></div>
        {!phone && !left && placeOf(pathname) === "page" && <IconButton variant="secondary" className="sh-open" hooks={{ "data-act": "toggle-left", "data-n": ownerCount ? String(ownerCount) : undefined }} pressed={false} title={t`打开左侧栏 (⌘B)`} label={ownerCount > 0 ? t`打开左侧栏，等你 ${ownerCount} 件` : t`打开左侧栏`} icon={<PanelLeft />} onClick={() => handOver(turnLeft)} />}
      </main>

      {phone && <Safe name={t`底部导航`} className="flex-none"><Phone owner={ownerCount} /></Safe>}

      <CommandPalette
        open={paletteOpen}
        onOpenChange={setPaletteOpen}
        onNextConversation={nextConversation}
        onToggleTheme={() => setTheme(dark ? "light" : "dark")}
        onToggleSidebar={phone ? undefined : turnLeft}
        dark={dark}
      />
    </div>
    </TreeFilter>
    </Seats>
  );
}
