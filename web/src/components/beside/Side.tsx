import { t } from "@lingui/core/macro";
import { useLayoutEffect, useRef, useState, type PointerEvent as Press, type ReactNode } from "react";

const WIDE = "alex-browser-wide";
/** 两边至少各这么宽，不然只放得下一边。 */
const LEAST = 360;

/** 对话旁边的一格：浏览器、终端。中间那条线可以拖，放不下两边就占满。 */
export function Side({ full, onFull, children }: { full: boolean; onFull?: () => void; /** over 是占满了，onFull 是还能换 */ children: (over: boolean, onFull?: () => void) => ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  const [room, setRoom] = useState(0);
  const [part, setPart] = useState(() => Number(localStorage.getItem(WIDE)) || 0.55);
  useLayoutEffect(() => {
    const all = box.current!.parentElement!;
    const seen = new ResizeObserver(() => setRoom(all.clientWidth));
    seen.observe(all);
    setRoom(all.clientWidth);
    return () => seen.disconnect();
  }, []);
  const tight = room > 0 && room < LEAST * 2, over = full || tight;
  const within = (to: number) => Math.min(Math.max(to, LEAST / room), 1 - LEAST / room);
  const save = (to: number) => {
    setPart(within(to));
    localStorage.setItem(WIDE, String(within(to)));
  };
  const drag = (e: Press<HTMLElement>) => {
    if (e.button) return;
    e.preventDefault();
    const el = e.currentTarget, right = box.current!.getBoundingClientRect().right;
    el.setPointerCapture(e.pointerId);
    el.dataset.held = "";
    const move = (to: PointerEvent) => save((right - to.clientX) / room);
    const end = () => {
      delete el.dataset.held;
      el.removeEventListener("pointermove", move);
      el.removeEventListener("lostpointercapture", end);
    };
    el.addEventListener("pointermove", move);
    el.addEventListener("lostpointercapture", end);
  };
  return (
    <div ref={box} className="bw-side" data-over={over || undefined} style={over ? undefined : { width: Math.round(within(part) * room) }}>
      {children(over, tight ? undefined : onFull)}
      {!over && <div className="sh-seam" data-dir="row" role="separator" tabIndex={0} aria-orientation="vertical" aria-valuenow={Math.round(within(part) * 100)} aria-valuemin={0} aria-valuemax={100} aria-label={t`拖动调整大小`} title={t`拖动调整大小`}
        onPointerDown={drag} onDoubleClick={() => save(0.55)} onKeyDown={(e) => {
          const by = { ArrowLeft: 1, ArrowRight: -1 }[e.key];
          if (!by) return;
          e.preventDefault();
          save(part + by * 0.03);
        }} />}
    </div>
  );
}
