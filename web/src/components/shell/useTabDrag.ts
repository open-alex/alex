import { useEffect, useRef, type PointerEvent as Press, type RefObject } from "react";
import { flushSync } from "react-dom";
import { play } from "./motion";

/** 拖到两头多近的地方，标签栏自己往那边滚 */
const NEAR = 28;

/** 一起挪的那些：拖的是一组里的一个，就只在这一组里排；不然一整组连着它的名字是一块。 */
function units(root: HTMLElement, held: HTMLElement): HTMLElement[][] {
  const { group } = held.dataset, inside = !!group && held.matches(".tab");
  if (inside) return [...root.querySelectorAll<HTMLElement>(`.tab[data-group="${CSS.escape(group)}"]:not([data-folded])`)].map((el) => [el]);
  return [...root.querySelectorAll<HTMLElement>(".tab:not([data-tid=home]), .tab-group")].reduce<HTMLElement[][]>((all, el) => {
    if (el.dataset.group && el.dataset.group === all.at(-1)?.[0]!.dataset.group) all.at(-1)!.push(el);
    else all.push([el]);
    return all;
  }, []);
}

/** 往下拖出标签栏这么远，就不是在排了 */
const OUT = 14;

/** 拖出标签栏以后：out 是刚出来，step 是到了哪儿，end 是松手了，回 true 就是有地方放下。 */
interface Away {
  name: (key: string) => string | undefined;
  out: (key: string) => void;
  step: (key: string, x: number, y: number) => void;
  end: (key: string, keep: boolean) => boolean;
}

/** 标签横着拖着排，和 Chrome 一样：跟着指针走，别的当场让开，松手才存，Esc 放回去。往下拖出标签栏，就是要放到正文里去，见 away。总台不动，也没有谁能排到它前面。手指按着是滚动，不拖。onDrop 收到的是往右挪了几格。 */
export function useTabDrag(strip: RefObject<HTMLElement | null>, onDrop: (key: string, by: number) => void, away: Away) {
  const latest = useRef(onDrop), out = useRef(away);
  latest.current = onDrop;
  out.current = away;
  const stop = useRef<() => void>(undefined);
  useEffect(() => () => stop.current?.(), []);

  return (e: Press<HTMLElement>, key: string) => {
    const root = strip.current!, tab = e.currentTarget, from = e.clientX, name = tab.matches(".tab") ? out.current.name(key) : undefined;
    let x = from, y = e.clientY, ghost: HTMLElement | undefined, frame = 0, to = -1, begun: { all: HTMLElement[][]; at: number; lefts: number[]; wides: number[]; scroll: number } | undefined;

    const begin = () => {
      const all = units(root, tab), at = all.findIndex((unit) => unit.includes(tab));
      if (at < 0) return stop.current?.();
      begun = { all, at, lefts: all.map((unit) => unit[0]!.offsetLeft), wides: all.map((unit) => unit.at(-1)!.offsetLeft + unit.at(-1)!.offsetWidth - unit[0]!.offsetLeft), scroll: root.scrollLeft };
      root.dataset.sorting = "";
      for (const el of all[at]!) el.dataset.lifted = "";
      frame = requestAnimationFrame(step);
    };
    /** 又回到标签栏里，或者松手了 */
    const back = (keep = false) => {
      if (!ghost) return false;
      ghost.remove();
      ghost = undefined;
      delete document.documentElement.dataset.carrying;
      return out.current.end(key, keep);
    };
    const step = () => {
      const { all, at, lefts, wides, scroll } = begun!, wide = wides[at]!, seen = root.getBoundingClientRect(), home = root.querySelector<HTMLElement>("[data-tid=home]")!.offsetWidth;
      if (name !== undefined && y > seen.bottom + OUT) {
        if (!ghost) {
          ghost = document.createElement("div");
          ghost.className = "hm-lifted";
          ghost.textContent = name;
          ghost.setAttribute("aria-hidden", "true");
          root.closest(".look")!.append(ghost);
          document.documentElement.dataset.carrying = "";
          window.getSelection()?.removeAllRanges();
          for (const el of all.flat()) el.style.transform = "";
          out.current.out(key);
        }
        to = at;
        ghost.style.transform = `translate(${x + 12}px, ${y + 8}px)`;
        out.current.step(key, x, y);
        frame = requestAnimationFrame(step);
        return;
      }
      if (ghost) back();
      if (x < seen.left + home + NEAR) root.scrollLeft -= 8;
      else if (x > seen.right - NEAR) root.scrollLeft += 8;
      const by = Math.max(lefts[0]! - lefts[at]!, Math.min(x - from + root.scrollLeft - scroll, lefts.at(-1)! + wides.at(-1)! - lefts[at]! - wide));
      // 边上过了别人的中线就换过去。
      const left = lefts[at]! + by, right = left + wide;
      to = at;
      all.forEach((unit, i) => {
        const middle = lefts[i]! + wides[i]! / 2, moves = i !== at && (i > at ? right > middle : left < middle);
        if (moves) to += i > at ? 1 : -1;
        const shift = i === at ? by : !moves ? 0 : i > at ? -wide : wide;
        for (const el of unit) el.style.transform = shift || i === at ? `translateX(${shift}px)` : "";
      });
      frame = requestAnimationFrame(step);
    };
    const move = (e: PointerEvent) => {
      ({ clientX: x, clientY: y } = e);
      if (!begun && (Math.abs(x - from) >= 5 || (name !== undefined && y > root.getBoundingClientRect().bottom + OUT))) begin();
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
      for (const el of begun.all.flat()) {
        delete el.dataset.lifted;
        el.style.transform = "";
      }
    };
    const end = (keep: boolean) => {
      const was = tab.getBoundingClientRect().left, held = begun, left = !!ghost;
      back(keep);
      quit();
      if (!held) return;
      // 松手的那一下不算点了它。
      const quiet = (e: MouseEvent) => e.stopPropagation();
      window.addEventListener("click", quiet, { capture: true, once: true });
      window.setTimeout(() => window.removeEventListener("click", quiet, true));
      if (keep && !left && to >= 0) {
        // 该让开的已经让开了，不再滑一遍。
        root.dataset.dropped = "";
        flushSync(() => latest.current(key, to - held.at));
        delete root.dataset.dropped;
      }
      const by = was - tab.getBoundingClientRect().left;
      for (const el of held.all[held.at]!) play(el, [{ transform: `translateX(${by}px)` }, { transform: "none" }], { duration: 180 });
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
    stop.current = () => {
      back();
      quit();
    };
  };
}
