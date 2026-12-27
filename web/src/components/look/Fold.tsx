import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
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

/** 展开、收起一段，只动高度。 */
export function Fold({ open, part, className = "", children }: { open: boolean; part: string; className?: string; children: ReactNode }) {
  const stays = useStays(open, 320);
  return <div className={`hm-fold ${className}`} data-open={open} data-fold={part} inert={!open}><div>{stays && children}</div></div>;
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
