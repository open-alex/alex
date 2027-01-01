import { t } from "@lingui/core/macro";
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, type KeyboardEvent, type PointerEvent as Press, type ReactNode } from "react";
import { Route, Router, Switch, useLocation, useSearch } from "wouter";
import { useHistoryState } from "wouter/use-browser-location";
import { Safe } from "@/components/Safe";
import { Seats, usePhone } from "@/components/look/Look";
import { focusPane, follow, keyOf, navigateIn, placed, resize, usePanes, viewOf, within, type Leaf, type Split } from "./panes";
import "./panes.css";

interface Here {
  id: string;
  path: string;
  state: unknown;
  /** 焦点在这一格。 */
  on: boolean;
  /** 不止这一格。 */
  many: boolean;
  /** 是从哪条对话开出来的旁支 */
  side?: string;
}
const Here = createContext<Here | undefined>(undefined);
/** 自己在哪一格里。 */
export const useHere = () => useContext(Here)!;

/** 一格里读到的地址是这一格自己的，不是地址栏里的。 */
const usePaneLocation = (): [string, typeof navigateIn extends (id: string, ...rest: infer R) => void ? (...rest: R) => void : never] => {
  const { id, path } = useHere();
  return [path.split("?")[0]!, useCallback((to, opts) => navigateIn(id, to, opts), [id])];
};
const usePaneSearch = () => useHere().path.split("?")[1] ?? "";
/** 这一格现在的地址。话送到时人可能已经走了，走了就是空的。 */
export function useStillAt() {
  const { path } = useHere(), at = useRef("");
  useLayoutEffect(() => {
    at.current = path;
    return () => void (at.current = "");
  }, [path]);
  return at;
}

const NO_SEATS = { right: null, bar: null, sit: () => {} };
const pct = (n: number) => `${n * 100}%`;
const same = (a: unknown, b: unknown) => a === b || JSON.stringify(a) === JSON.stringify(b);

/** 对话这一页，能左右上下分开，同时看着、说着好几条。地址是有焦点的那一条。手机上只有一格。 */
export function Panes({ children }: { children: ReactNode }) {
  const phone = usePhone();
  const { groups, solo, aim } = usePanes();
  const [pathname] = useLocation(), search = useSearch(), raw = useHistoryState<unknown>();
  const seats = useContext(Seats), box = useRef<HTMLDivElement>(null);
  const path = pathname + (search && "?" + search);
  const found = phone ? undefined : viewOf(groups, path), on = found?.on.id ?? solo;
  // 换焦点会把状态原样再存一遍，内容没变就还是原来那一份。
  const state = found && same(raw, found.on.state ?? null) ? found.on.state : raw;
  useEffect(() => {
    if (found) follow(on, path, state);
  });
  const { leaves, seams } = placed(found?.group ?? { id: solo, path });
  const drawn = leaves.map((leaf) => (leaf.id === on ? { ...leaf, path, state } : leaf));
  return (
    <div ref={box} className="sh-panes" data-panes={leaves.length}>
      {/* 照编号画，挪了位置也不换先后，滚到哪儿、写到哪儿都不丢。 */}
      {drawn.sort((a, b) => (a.id < b.id ? -1 : 1)).map(({ box: { x, y, w, h }, ...leaf }) => (
        <section key={leaf.id} className="sh-pane" data-pane-id={leaf.id} data-pane-key={keyOf(leaf.path)} data-on={leaf.id === on || undefined} style={{ left: pct(x), top: pct(y), width: pct(w), height: pct(h) }}
          onPointerDownCapture={() => leaf.id !== on && focusPane(leaf.id)} onFocusCapture={() => leaf.id !== on && focusPane(leaf.id)}>
          <Seats value={leaf.id === on ? seats : NO_SEATS}><One leaf={leaf} on={leaf.id === on} many={leaves.length > 1}>{children}</One></Seats>
          {aim?.id === leaf.id && <div className="sh-aim" data-edge={aim.edge} aria-hidden="true" />}
        </section>
      ))}
      {found && seams.map(({ way, dir, at, box: { x, y, w, h } }) => (
        <Seam key={way} {...{ dir, at }} style={dir === "row" ? { left: pct(x + w * at), top: pct(y), height: pct(h) } : { left: pct(x), top: pct(y + h * at), width: pct(w) }}
          room={() => {
            const all = box.current!.getBoundingClientRect();
            return dir === "row" ? { from: all.left + x * all.width, size: w * all.width } : { from: all.top + y * all.height, size: h * all.height };
          }} onMove={(to) => resize(found.group, way, to)} />
      ))}
    </div>
  );
}

function One({ leaf: { id, path, state, side }, on, many, children }: { leaf: Leaf; on: boolean; many: boolean; children: ReactNode }) {
  const here = useMemo(() => ({ id, path, state, on, many, side }), [id, path, state, on, many, side]);
  return <Here value={here}><Router hook={usePaneLocation} searchHook={usePaneSearch}><Safe at={path}><Switch><Route path="/c">{children}</Route><Route path="/c/:threadId">{children}</Route></Switch></Safe></Router></Here>;
}

/** 两格之间的缝：拖着改宽窄，双击对半分，键盘用方向键。 */
function Seam({ dir, at, style, room, onMove }: { dir: Split["dir"]; at: number; style: React.CSSProperties; room: () => { from: number; size: number }; onMove: (at: number) => void }) {
  const to = (next: number) => onMove(within(next, room().size, dir));
  const drag = (e: Press<HTMLElement>) => {
    if (e.button) return;
    e.preventDefault();
    const el = e.currentTarget, { from, size } = room(), off = (dir === "row" ? e.clientX : e.clientY) - from - at * size;
    el.setPointerCapture(e.pointerId);
    el.dataset.held = "";
    const move = (e: PointerEvent) => onMove(within(((dir === "row" ? e.clientX : e.clientY) - from - off) / size, size, dir));
    const end = () => {
      delete el.dataset.held;
      el.removeEventListener("pointermove", move);
      el.removeEventListener("lostpointercapture", end);
    };
    el.addEventListener("pointermove", move);
    el.addEventListener("lostpointercapture", end);
  };
  const keys = (e: KeyboardEvent) => {
    const by = { ArrowLeft: -1, ArrowUp: -1, ArrowRight: 1, ArrowDown: 1 }[e.key];
    if (!by) return;
    e.preventDefault();
    to(at + by * 0.03);
  };
  return <div className="sh-seam" data-dir={dir} style={style} role="separator" tabIndex={0} aria-orientation={dir === "row" ? "vertical" : "horizontal"} aria-valuenow={Math.round(at * 100)} aria-valuemin={0} aria-valuemax={100} aria-label={t`拖动调整大小`} title={t`拖动调整大小，双击对半分`} onPointerDown={drag} onDoubleClick={() => to(0.5)} onKeyDown={keys} />;
}

