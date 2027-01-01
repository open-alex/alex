import { useEffect, useRef, useState, type PointerEvent as Press, type RefObject } from "react";
import { flushSync } from "react-dom";
import { play } from "./motion";
import { allowed, CUT, cut, HOME, same } from "./pages";

const rowsIn = (box: HTMLElement) => [...box.querySelectorAll<HTMLElement>("[data-p]")];
/** 一份名单里会挪位置的那几行，给 Slides 用。 */
export const slots = (box: HTMLElement) => rowsIn(box).filter((el) => !("drag" in el.dataset)).map((el) => [el.dataset.p!, el] as const);

/** 它该在的地方，不算正在滑的那一段。 */
function topIn(box: HTMLElement, el: HTMLElement) {
  let top = box.getBoundingClientRect().top + box.clientTop - box.scrollTop;
  for (let at: HTMLElement | null = el; at && at !== box; at = at.offsetParent as HTMLElement | null) top += at.offsetTop;
  return top;
}

/**
 * 菜单拖着排。跟着指针走，别的当场让开；松手才存，Esc 放回去。
 * 左栏和调整面板都用它，记号是每一行上的 data-p。从菜单拖进「更多」会换一个父节点，元素是新的，所以每一步都按 data-p 重新找。
 * grip 是从哪里按住才算拖；不写就是整行都行，但手指按着是滚动，不拖。ok 是哪些先后不许，不写就按菜单的规矩。
 */
export function useSorting(box: RefObject<HTMLElement | null>, list: string[], onDrop: (list: string[], path: string) => void, grip?: string, ok: (list: string[]) => boolean = allowed) {
  const [drag, setDrag] = useState<{ path: string; list: string[] }>();
  const latest = useRef({ list, onDrop });
  latest.current = { list, onDrop };
  const stop = useRef<() => void>(undefined);
  useEffect(() => () => stop.current?.(), []);

  const onPointerDown = (e: Press) => {
    const target = e.target as Element, row = target.closest<HTMLElement>("[data-p]"), path = row?.dataset.p, root = box.current!;
    if (!path || path === CUT || e.button || target.closest(".ibtn, .switch") || (grip ? !target.closest(grip) : e.pointerType === "touch")) return;
    if (grip) e.preventDefault();
    const from = latest.current.list, start = { y: e.clientY, top: row!.getBoundingClientRect().top, height: row!.offsetHeight };
    const look = root.closest<HTMLElement>(".look") ?? root;
    let y = e.clientY, on = false, frame = 0, now = from;
    const mine = () => root.querySelector<HTMLElement>(`[data-p="${path}"]`)!;
    const put = (next: string[]) => flushSync(() => setDrag({ path, list: next }));

    const step = () => {
      const want = y - start.y + start.top, middle = want + start.height / 2;
      const seen = rowsIn(root).filter((el) => el.dataset.p !== path && !el.closest("[inert]"));
      let at = seen.filter((el) => topIn(root, el) + el.offsetHeight / 2 < middle).length;
      if (path === HOME) at = Math.min(at, seen.findIndex((el) => el.dataset.p === CUT));
      const after = seen[at - 1]?.dataset.p, next = now.filter((p) => p !== path);
      next.splice(after ? next.indexOf(after) + 1 : 0, 0, path);
      if (!same(next, now) && ok(next)) put((now = next));
      const el = mine();
      el.style.transform = `translateY(${want - topIn(root, el)}px)`;
    };
    const move = (e: PointerEvent) => {
      y = e.clientY;
      if (!on) {
        if (Math.abs(y - start.y) < 5) return;
        on = true;
        look.dataset.sorting = "";
        put(from);
      }
      frame ||= requestAnimationFrame(() => {
        frame = 0;
        if (on) step();
      });
    };
    const quit = () => {
      stop.current = undefined;
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", no);
      window.removeEventListener("keydown", esc, true);
      cancelAnimationFrame(frame);
      delete look.dataset.sorting;
    };
    const end = (keep: boolean) => {
      quit();
      if (!on) return;
      if (keep) step();
      on = false;
      const left = mine().getBoundingClientRect().top;
      mine().style.transform = "";
      flushSync(() => {
        if (keep && !same(now, from)) latest.current.onDrop(now, path);
        setDrag(undefined);
      });
      // 落回原位的路上还浮在别的上面。
      const el = mine();
      el.dataset.drag = "";
      const down = play(el, [{ transform: `translateY(${left - topIn(root, el)}px)` }, { transform: "none" }], { duration: 220 });
      if (down) down.onfinish = down.oncancel = () => delete el.dataset.drag;
      else delete el.dataset.drag;
      // 松手会跟着一下点击，那不是要打开这一页。
      const eat = (e: Event) => {
        e.stopPropagation();
        e.preventDefault();
      };
      window.addEventListener("click", eat, { capture: true, once: true });
      window.setTimeout(() => window.removeEventListener("click", eat, true));
    };
    const up = () => end(true), no = () => end(false);
    const esc = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || !on) return;
      e.preventDefault();
      e.stopPropagation();
      end(false);
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", no);
    window.addEventListener("keydown", esc, true);
    stop.current = quit;
  };
  return { list: drag?.list ?? list, dragging: drag?.path, onPointerDown };
}

/** 往上往下挪一格。挪不了的不给。 */
export function moved(list: string[], path: string, by: -1 | 1): string[] | undefined {
  const at = list.indexOf(path), to = at + by;
  if (to < 0 || to >= list.length) return;
  const next = [...list];
  next.splice(to, 0, next.splice(at, 1)[0]!);
  return allowed(next) ? next : undefined;
}

/** 收进「更多」，或者放到菜单里，都挨着那条线。 */
export function flipped(list: string[], path: string): string[] | undefined {
  const kept = cut(list)[0].includes(path), next = list.filter((p) => p !== path);
  next.splice(next.indexOf(CUT) + (kept ? 1 : 0), 0, path);
  return allowed(next) ? next : undefined;
}
