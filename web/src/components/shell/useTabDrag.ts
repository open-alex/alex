import { useEffect, useRef, type PointerEvent as Press, type RefObject } from "react";
import { flushSync } from "react-dom";
import { play } from "./motion";

/** 拖到两头多近的地方，标签栏自己往那边滚 */
const NEAR = 28;

/** 标签横着拖着排，和 Chrome 一样：跟着指针走，别的当场让开，松手才存，Esc 放回去。总台不动，也没有谁能排到它前面。手指按着是滚动，不拖。 */
export function useTabDrag(strip: RefObject<HTMLElement | null>, onDrop: (key: string, to: number) => void) {
  const latest = useRef(onDrop);
  latest.current = onDrop;
  const stop = useRef<() => void>(undefined);
  useEffect(() => () => stop.current?.(), []);

  return (e: Press<HTMLElement>, key: string) => {
    const root = strip.current!, tab = e.currentTarget, from = e.clientX;
    let x = from, frame = 0, to = -1, begun: { all: HTMLElement[]; at: number; lefts: number[]; wides: number[]; scroll: number } | undefined;

    const begin = () => {
      const all = [...root.querySelectorAll<HTMLElement>(".tab:not([data-tid=home])")], at = all.indexOf(tab);
      if (at < 0) return stop.current?.();
      begun = { all, at, lefts: all.map((el) => el.offsetLeft), wides: all.map((el) => el.offsetWidth), scroll: root.scrollLeft };
      root.dataset.sorting = "";
      tab.dataset.lifted = "";
      frame = requestAnimationFrame(step);
    };
    const step = () => {
      const { all, at, lefts, wides, scroll } = begun!, wide = wides[at]!, seen = root.getBoundingClientRect(), home = root.querySelector<HTMLElement>("[data-tid=home]")!.offsetWidth;
      if (x < seen.left + home + NEAR) root.scrollLeft -= 8;
      else if (x > seen.right - NEAR) root.scrollLeft += 8;
      const by = Math.max(lefts[0]! - lefts[at]!, Math.min(x - from + root.scrollLeft - scroll, lefts.at(-1)! + wides.at(-1)! - lefts[at]! - wide));
      // 边上过了别人的中线就换过去。
      const left = lefts[at]! + by, right = left + wide;
      to = at;
      all.forEach((el, i) => {
        if (i === at) return void (el.style.transform = `translateX(${by}px)`);
        const middle = lefts[i]! + wides[i]! / 2, moves = i > at ? right > middle : left < middle;
        if (moves) to += i > at ? 1 : -1;
        el.style.transform = moves ? `translateX(${i > at ? -wide : wide}px)` : "";
      });
      frame = requestAnimationFrame(step);
    };
    const move = (e: PointerEvent) => {
      x = e.clientX;
      if (!begun && Math.abs(x - from) >= 5) begin();
    };
    const quit = () => {
      stop.current = undefined;
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", no);
      window.removeEventListener("keydown", esc, true);
      cancelAnimationFrame(frame);
      if (!begun) return;
      delete root.dataset.sorting;
      delete tab.dataset.lifted;
      for (const el of begun.all) el.style.transform = "";
    };
    const end = (keep: boolean) => {
      const was = tab.getBoundingClientRect().left, at = begun?.at;
      quit();
      if (at === undefined) return;
      if (keep && to >= 0 && to !== at) flushSync(() => latest.current(key, to));
      play(tab, [{ transform: `translateX(${was - tab.getBoundingClientRect().left}px)` }, { transform: "none" }], { duration: 180 });
    };
    const up = () => end(true), no = () => end(false);
    const esc = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || !begun) return;
      e.preventDefault();
      e.stopPropagation();
      end(false);
    };
    stop.current?.();
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", no);
    window.addEventListener("keydown", esc, true);
    stop.current = quit;
  };
}
