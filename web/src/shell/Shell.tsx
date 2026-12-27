import { followLanguage } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { useLocation } from "wouter";
import { api } from "@/api/client";
import { reconnectIfCut, useHubEvents } from "@/api/useEvents";
import { Seats, usePhone, useSeat } from "@/components/look/Look";
import { Frame } from "@/components/shell/Frame";
import { Phone } from "@/components/shell/Phone";
import { setTheme, useDark } from "@/lib/appearance";
import { forOwner } from "@/lib/workStatus";
import { RemoteAccess } from "./RemoteAccess";
import { CommandPalette, paletteOpens } from "./CommandPalette";

export function Shell({ children }: { children: ReactNode }) {
  useHubEvents();
  // Use one fallback timer for the sidebar, status panels and conversation list.
  const progress = useQuery({ queryKey: ["progress"], queryFn: api.progress, refetchInterval: 20000 });
  const ownerCount = forOwner(progress.data).length;
  const [pathname] = useLocation();
  const phone = usePhone();
  const [left, turnLeft] = useSeat("left", "900px");
  const [right, sit] = useState(false);
  const [slots, setSlots] = useState<{ right: HTMLElement | null; bar: HTMLElement | null }>({ right: null, bar: null });
  const onSlots = useMemo(() => ({ right: (right: HTMLElement | null) => setSlots((was) => ({ ...was, right })), bar: (bar: HTMLElement | null) => setSlots((was) => ({ ...was, bar })) }), []);
  const seats = useMemo(() => ({ ...slots, sit }), [slots]);
  const [paletteOpen, setPaletteOpen] = useState(false);
  useEffect(() => paletteOpens(() => setPaletteOpen(true)), []);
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
  // 这一页多半在别的窗口后面。有等他的写几件，没有就写几条没看过。
  const due = ownerCount || unread;
  useEffect(() => { document.title = due ? `(${due}) Alex` : "Alex"; }, [due]);

  const seated = { "--sh-l": left ? "304px" : "0px", "--sh-r": right ? "304px" : "0px" } as CSSProperties;
  return (
    <Seats value={seats}>
    <div data-lost={lost || undefined} style={seated} className="relative flex h-dvh w-full overflow-hidden bg-[var(--canvas)] text-[var(--ink)]">
      {!phone && <Frame left={left} right={right} onLeft={turnLeft} owner={ownerCount} unread={unread} lost={lost} onSlots={onSlots} />}
      {/* 页面不在外壳那层样式里面，照外壳留出来的那一块摆着。手机上它就是整个窗口。 */}
      <main className={"flex min-w-0 flex-col overflow-hidden bg-[var(--surface)] " + (phone ? "sh-page flex-1" : "sh-main")}>
        <RemoteAccess toolbar={slots.bar} trouble={lost ? { lost, readAt: statusQ.dataUpdatedAt, told: pathname === "/" } : stale ? { lost, readAt: progress.dataUpdatedAt } : undefined} />
        {children}
      </main>

      {phone && <Phone owner={ownerCount} unread={unread} />}

      <CommandPalette
        open={paletteOpen}
        onOpenChange={setPaletteOpen}
        onToggleTheme={() => setTheme(dark ? "light" : "dark")}
        onToggleSidebar={phone ? undefined : turnLeft}
        dark={dark}
      />
    </div>
    </Seats>
  );
}
