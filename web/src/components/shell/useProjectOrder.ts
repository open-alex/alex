import { useEffect, useRef, useState, type PointerEvent as Press, type RefObject } from "react";
import { carry } from "./carry";
import type { Group } from "./twigs";
import { useLayout } from "./useLayout";

/** 照他排的先后。没排过的是新的，在最前面；没归项目的一直在最后。 */
export const inHisOrder = (groups: Group[], order: string[] = []) => {
  const at = ({ id }: Group) => (id ? order.indexOf(id) : Infinity);
  return [...groups].sort((a, b) => (at(a) === at(b) ? 0 : at(a) - at(b)));
};

/** 把 id 放到眼前这几个里的第 to 个之前。没列出来的（没有对话的项目）还跟在原来那个旁边。 */
function placed(order: string[], shown: string[], id: string, to: number) {
  const all = [...shown.filter((x) => !order.includes(x)), ...order], next = all.filter((x) => x !== id);
  next.splice(to < shown.length ? next.indexOf(shown[to]!) : next.indexOf(shown[to - 1]!) + 1, 0, id);
  return next;
}

/**
 * 左栏的项目拖着排。跟着光标的是它的名字，要落在哪两个之间就在那里画一条线，松手才存，Esc 和拖到外面都不算。
 * 能排的那一组写 data-place，是项目的编号。手指按着是滚动，手机上从选单里上移、下移。
 */
export function useProjectOrder(box: RefObject<HTMLElement | null>, shown: string[]) {
  const { layout, save } = useLayout();
  const [drag, setDrag] = useState<{ id: string; to?: number }>();
  const put = (id: string, to: number) => save({ projects: placed(layout.projects ?? [], shown, id, to) });
  const latest = useRef({ shown, put });
  latest.current = { shown, put };
  const stop = useRef<() => void>(undefined);
  useEffect(() => () => stop.current?.(), []);

  const onPointerDown = (e: Press) => {
    const row = (e.target as Element).closest<HTMLElement>(".row.ws"), id = row?.closest<HTMLElement>("[data-place]")?.dataset.place;
    if (!row || !id) return;
    const tree = box.current!, list = row.closest<HTMLElement>(".hm-tree-list")!;
    let to: number | undefined;
    stop.current = carry(e, row, row.querySelector(".n")!.textContent!, {
      onStart: () => setDrag({ id }),
      onStep: (x, y) => {
        const all = [...tree.querySelectorAll("[data-place]")].map((el) => el.getBoundingClientRect()), pane = tree.getBoundingClientRect();
        if (!all.length) return;
        // 摊开的一组很高，看离哪条边近，不看过没过它的一半。
        const edges = [...all.map((r) => r.top), all.at(-1)!.bottom], own = latest.current.shown.indexOf(id);
        const near = edges.reduce((best, edge, i) => (Math.abs(edge - y) < Math.abs(edges[best]! - y) ? i : best), 0);
        const next = x < pane.left || x > pane.right || near === own || near === own + 1 ? undefined : near;
        // 靠边拖动时清单每帧都在滚。落点仍按项目边界算，提示线留在可见区域内。
        if (next !== undefined) {
          const view = list.getBoundingClientRect(), group = all[next] ?? all.at(-1)!;
          const lineTop = Math.max(view.top, Math.min(view.bottom - 2, edges[next]! - 2));
          tree.style.setProperty("--drop-line-top", (lineTop - group.top) + "px");
        }
        if (next !== to) setDrag({ id, to: (to = next) });
      },
      onEnd: (keep) => {
        tree.style.removeProperty("--drop-line-top");
        setDrag(undefined);
        if (keep && to !== undefined) latest.current.put(id, to);
      },
    });
  };
  /** 往上往下挪一个，挪不了的没有。 */
  const nudge = (id: string, by: -1 | 1) => {
    const at = shown.indexOf(id), to = at + by;
    return at < 0 || to < 0 || to >= shown.length ? undefined : () => put(id, by < 0 ? to : to + 1);
  };
  return { drag, onPointerDown, nudge };
}
