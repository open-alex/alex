import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { reducedMotion } from "@/lib/motion";

const NEAR = 100;

/**
 * 正在看的那一行不动：上面接上更早的、下面来了新的、哪一行变高了，都留在原处。
 * 停在最下面时跟着往下走；往上翻一点就不跟，翻回最下面再跟。
 */
export function usePlace(onTop: () => void) {
  const pane = useRef<HTMLDivElement>(null);
  const flow = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  const top = useRef(0);
  /** 眼前的几行各在哪儿。第一行没了，就照第二行对。 */
  const places = useRef<{ id: string; top: number }[]>([]);
  /** 刚点的那个收起按钮：上面的字收走以后，它还在手指底下。 */
  const pinned = useRef<{ at: Element; top: number; until: number }>(undefined);
  const [atEnd, setAtEnd] = useState(true);

  const look = useCallback(() => {
    const box = pane.current;
    if (!box || !flow.current) return;
    const from = box.getBoundingClientRect().top;
    const to = from + box.clientHeight;
    const now: typeof places.current = [];
    for (const row of flow.current.querySelectorAll<HTMLElement>("[data-line]")) {
      const at = row.getBoundingClientRect();
      if (at.bottom <= from) continue;
      if (at.top >= to) break;
      now.push({ id: row.dataset.line!, top: at.top - from });
    }
    places.current = now;
    top.current = box.scrollTop;
    setAtEnd(box.scrollHeight - box.scrollTop - box.clientHeight <= NEAR);
  }, []);

  const settle = useCallback(() => {
    const box = pane.current;
    // 跟着往下滚，会把刚打开的选单一起带出屏幕。
    if (!box || box.querySelector(":popover-open:not([role=tooltip])")) return;
    if (follow.current) box.scrollTop = box.scrollHeight;
    else if (pinned.current?.at.isConnected && performance.now() < pinned.current.until) {
      box.scrollTop += pinned.current.at.getBoundingClientRect().top - pinned.current.top;
    } else {
      const from = box.getBoundingClientRect().top;
      for (const { id, top } of places.current) {
        const row = flow.current?.querySelector(`[data-line="${CSS.escape(id)}"]`);
        if (!row) continue;
        const off = row.getBoundingClientRect().top - from - top;
        if (Math.abs(off) > 0.5) box.scrollTop += off;
        break;
      }
    }
    look();
  }, [look]);

  useLayoutEffect(settle);
  useEffect(() => {
    const seen = new ResizeObserver(settle);
    if (pane.current) seen.observe(pane.current);
    if (flow.current) seen.observe(flow.current);
    return () => seen.disconnect();
  }, [settle]);

  const onScroll = () => {
    const box = pane.current!;
    const left = box.scrollHeight - box.scrollTop - box.clientHeight;
    if (box.scrollTop < top.current - 1 && left > 2) follow.current = false;
    else if (left <= 40) follow.current = true;
    look();
    if (box.scrollTop < 600) onTop();
  };

  return {
    pane, flow, atEnd, onScroll,
    /** 他自己展开、收起一处，那一处不动，也不跟到最下面去。正在写的那一轮按钮在字下面，看着最新的就接着跟。 */
    hold: (at: Element) => {
      const below = at.hasAttribute("data-below");
      if (below && follow.current) return;
      follow.current = false;
      pinned.current = below || at.getAttribute("aria-expanded") === "true"
        ? { at, top: at.getBoundingClientRect().top, until: performance.now() + 400 } : undefined;
    },
    toEnd: (now = false) => {
      if (now || reducedMotion()) {
        follow.current = true;
        settle();
      } else pane.current?.scrollTo({ top: pane.current.scrollHeight, behavior: "smooth" });
    },
    /** 把这一行放到眼前，离上沿 gap 那么远。没有这一行就什么都不做。 */
    toLine: (id: string, gap: number, smooth = false) => {
      const row = flow.current?.querySelector(`[data-line="${CSS.escape(id)}"]`);
      const box = pane.current;
      if (!row || !box) return undefined;
      follow.current = false;
      box.scrollTo({ top: box.scrollTop + row.getBoundingClientRect().top - box.getBoundingClientRect().top - gap, behavior: smooth && !reducedMotion() ? "smooth" : "auto" });
      if (!smooth) look();
      return row as HTMLElement;
    },
  };
}
