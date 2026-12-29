import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { reducedMotion } from "@/lib/motion";

/** 关上以后再留一会儿，收完了才拆。 */
export function useStays(open: boolean, ms: number) {
  const [stays, setStays] = useState(open);
  if (open && !stays) setStays(true);
  useEffect(() => {
    if (open || !stays) return;
    const id = window.setTimeout(() => setStays(false), reducedMotion() ? 0 : ms);
    return () => window.clearTimeout(id);
  }, [open, stays, ms]);
  return open || stays;
}

/** 自己收起的，一帧最多走这么多毫秒。 */
const STEP = 20;

/** 没人点、自己收起的一段。这时常常正忙着换成回答，掉了帧就晚一点收完，不把落下的一步补齐。收着的时候是 true。 */
function useItself(box: RefObject<HTMLElement | null>, closes: boolean) {
  const [closing, setClosing] = useState(false);
  useLayoutEffect(() => {
    if (!closes) return;
    const moves = box.current!.getAnimations();
    if (!moves.length) return;
    const end = Math.max(...moves.map((move) => Number(move.effect!.getComputedTiming().endTime)));
    for (const move of moves) move.pause();
    setClosing(true);
    let at = 0, last = performance.now();
    let frame = requestAnimationFrame(function step() {
      const now = performance.now();
      at += Math.min(now - last, STEP);
      last = now;
      if (at < end) {
        for (const move of moves) move.currentTime = at;
        frame = requestAnimationFrame(step);
        return;
      }
      for (const move of moves) move.finish();
      setClosing(false);
    });
    return () => {
      cancelAnimationFrame(frame);
      setClosing(false);
    };
  }, [box, closes]);
  return closing;
}

/** 展开、收起一段，只动高度。itself 是这一次不是他点的。 */
export function Fold({ open, part, className = "", itself = false, children }: { open: boolean; part: string; className?: string; itself?: boolean; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  const closing = useItself(box, !open && itself);
  const stays = useStays(open || closing, 320);
  return <div ref={box} className={`hm-fold ${className}`} data-open={open} data-fold={part} inert={!open}><div>{stays && children}</div></div>;
}

/** 里面整个换过一份，就从原来的高度长到新的高度，不跳一下。of 是换没换的记号。 */
export function Grows({ of, className, children }: { of: string; className?: string; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  const was = useRef({ of, height: 0 });
  useLayoutEffect(() => {
    // 只有摘要和全文互换时需要高度。普通对话每来一段字都不必重新量所有气泡。
    if (!of) return;
    const height = box.current!.offsetHeight;
    if (was.current.of !== of && Math.abs(height - was.current.height) > 1 && !reducedMotion())
      box.current!.animate([{ height: `${was.current.height}px`, overflow: "clip" }, { height: `${height}px`, overflow: "clip" }], { duration: 300, easing: "cubic-bezier(.22,1,.36,1)" });
    was.current = { of, height };
  });
  return <div ref={box} className={className}>{children}</div>;
}

export const Spin = () => <span className="companion-orow-spin" aria-hidden="true" />;
