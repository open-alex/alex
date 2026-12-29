import { t } from "@lingui/core/macro";
import { useEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type RefObject } from "react";
import "./process.css";

export interface Ask {
  id: string;
  text: string;
  /** 看到这一问时才去取它的结论。 */
  answer: () => string;
}

/** 预览里只要字，不要 Markdown 的记号。 */
export const plain = (md: string) => md
  .replace(/^\s*```.*$/gm, "").replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1").replace(/^\s*(?:#{1,6}|>|[-*+]|\d+\.)\s+/gm, "")
  .replace(/^\s*\|?[\s:|-]+\|\s*$/gm, "").replace(/\s*\|\s*/g, " ").replace(/\*\*|__|`/g, "").replace(/\s+/g, " ").trim();

const rowOf = (pane: HTMLElement, id: string) => pane.querySelector<HTMLElement>(`[data-line="${CSS.escape(id)}"]`);

/** 现在看到哪一问了：最后一个已经翻到上半截的。停在最下面就是最后一问。 */
function here(pane: HTMLElement, asks: Ask[]) {
  if (pane.scrollHeight - pane.scrollTop - pane.clientHeight <= 4) return asks.length - 1;
  const edge = pane.getBoundingClientRect().top + pane.clientHeight / 3;
  let lo = 0, hi = asks.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1, row = rowOf(pane, asks[mid]!.id);
    if (row && row.getBoundingClientRect().top > edge) hi = mid;
    else lo = mid + 1;
  }
  return Math.max(0, lo - 1);
}

/** 左边的一排刻度，一问一道。停上去看那一问和它的结论，点了就到那儿。只有桌面有。 */
export function Asks({ asks, pane, onGo }: { asks: Ask[]; pane: RefObject<HTMLDivElement | null>; onGo: (id: string) => void }) {
  const [at, setAt] = useState(asks.length - 1);
  const [over, setOver] = useState<number>();
  const [top, setTop] = useState(0);
  const rail = useRef<HTMLElement>(null);
  const latest = useRef(asks);
  latest.current = asks;
  useEffect(() => {
    const box = pane.current;
    if (!box) return;
    let frame = 0;
    const look = () => {
      frame ||= requestAnimationFrame(() => {
        frame = 0;
        setAt(here(box, latest.current));
      });
    };
    look();
    box.addEventListener("scroll", look, { passive: true });
    const seen = new ResizeObserver(look);
    seen.observe(box);
    if (box.firstElementChild) seen.observe(box.firstElementChild);
    return () => {
      cancelAnimationFrame(frame);
      box.removeEventListener("scroll", look);
      seen.disconnect();
    };
  }, [pane, asks.length]);
  if (asks.length < 2) return null;

  const show = (i: number, tick: HTMLElement) => {
    setOver(i);
    setTop(tick.offsetTop + tick.offsetHeight / 2);
  };
  const keys = (e: KeyboardEvent) => {
    const by = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (!by) return;
    e.preventDefault();
    const all = [...rail.current!.querySelectorAll("button")];
    all[Math.max(0, Math.min(all.length - 1, all.indexOf(e.target as HTMLButtonElement) + by))]?.focus();
  };
  const seen = over === undefined ? undefined : asks[over], answer = seen?.answer();
  return (
    <nav ref={rail} className="ax-asks" aria-label={t`这条对话里的提问`} data-asks-rail onKeyDown={keys} onPointerLeave={() => setOver(undefined)} onBlur={() => setOver(undefined)}>
      {asks.map((ask, i) => (
        <button key={ask.id} type="button" aria-label={ask.text} aria-current={i === at || undefined} tabIndex={i === Math.min(at, asks.length - 1) ? 0 : -1}
          style={{ "--far": over === undefined ? 9 : Math.abs(over - i) } as CSSProperties}
          onPointerEnter={(e) => show(i, e.currentTarget)} onFocus={(e) => e.currentTarget.matches(":focus-visible") && show(i, e.currentTarget)} onClick={() => onGo(ask.id)}><i /></button>
      ))}
      {seen && <div className="ax-peek" data-ask-peek aria-hidden="true" style={{ top }}><b>{seen.text}</b>{answer && <span>{answer}</span>}</div>}
    </nav>
  );
}
