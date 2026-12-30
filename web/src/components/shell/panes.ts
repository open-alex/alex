import { useSyncExternalStore } from "react";
import { navigate as go } from "wouter/use-browser-location";
import { threadAt } from "./pages";

/** 分屏里的一格：一条对话，或者还没说话的新对话。 */
export interface Leaf {
  id: string;
  path: string;
  /** 地址带着的那份状态，焦点离开又回来要还在。只在这个窗口里。 */
  state?: unknown;
  /** 是从哪条对话开出来的旁支。关掉它就收起来，不留在清单里。 */
  side?: string;
}
/** 一分为二。row 是左右，at 是前一半占多少。 */
export interface Split {
  dir: "row" | "col";
  at: number;
  a: Pane;
  b: Pane;
}
export type Pane = Leaf | Split;
export type Edge = "left" | "right" | "top" | "bottom";
export interface Aim {
  id: string;
  edge: Edge;
}

const KEPT = "alex-panes";
/** 再窄就写不下输入框那一排，再矮就看不到两句话。 */
const LEAST = { row: 320, col: 260 };
const NARROW = 0.12;

const isSplit = (it: Pane): it is Split => "dir" in it;
export const leavesOf = (it: Pane): Leaf[] => (isSplit(it) ? [...leavesOf(it.a), ...leavesOf(it.b)] : [it]);
/** 地址说的是哪条对话。还没开出来的分支各是各的。 */
export function keyOf(path: string) {
  const [pathname = "", search] = path.split("?");
  const from = new URLSearchParams(search).get("from");
  return threadAt(pathname) ?? (from ? "new:" + from : "new");
}
const isTalk = (path: string) => /^\/c(?:[/?]|$)/.test(path);
const here = () => window.location.pathname + window.location.search;
const fresh = () => crypto.getRandomValues(new Uint32Array(2)).join("-");

function sound(it: unknown): it is Pane {
  if (!it || typeof it !== "object") return false;
  if (!("dir" in it)) return "id" in it && typeof it.id === "string" && "path" in it && typeof it.path === "string" && isTalk(it.path);
  const { dir, at, a, b } = it as Split;
  return (dir === "row" || dir === "col") && at >= NARROW && at <= 1 - NARROW && sound(a) && sound(b);
}
function kept(): Split[] {
  try {
    const all = JSON.parse(localStorage.getItem(KEPT) ?? "[]") as unknown[];
    return all.filter((it): it is Split => sound(it) && isSplit(it));
  } catch {
    return [];
  }
}

interface State {
  /** 分在一起的各是一组，一条对话最多在一组里。看着哪一组只看地址：地址是里面哪一条，就摊开那一组，焦点在它上面。 */
  groups: Split[];
  /** 单独看着的那一页也是一格，分开以后还是同一格，写到一半的都在。 */
  solo: string;
  /** 正拖着，松手会落在哪一格的哪一边。 */
  aim?: Aim;
}
let now: State = { groups: kept(), solo: fresh() };
const listeners = new Set<() => void>();
function set(next: Partial<State>) {
  const { groups } = now;
  now = { ...now, ...next };
  if (now.groups !== groups) localStorage.setItem(KEPT, JSON.stringify(now.groups, (key, value: unknown) => (key === "state" ? undefined : value)));
  listeners.forEach((changed) => changed());
}
const watch = (changed: () => void) => {
  listeners.add(changed);
  return () => void listeners.delete(changed);
};
export const usePanes = () => useSyncExternalStore(watch, () => now);

export function viewOf(groups: Split[], path: string) {
  if (!isTalk(path)) return;
  const key = keyOf(path);
  for (const group of groups) {
    const on = leavesOf(group).find((leaf) => keyOf(leaf.path) === key);
    if (on) return { group, on };
  }
}
const view = () => viewOf(now.groups, here());
/** 正看着的这一组里都有哪些对话。没分屏就是空的。 */
export const matesAt = (groups: Split[], path: string) => {
  const found = viewOf(groups, path);
  return found ? leavesOf(found.group).map((leaf) => keyOf(leaf.path)) : [];
};
/** 分在哪一组里的，它的标签不让给别的对话。 */
export const isPaned = (key: string) => now.groups.some((group) => leavesOf(group).some((leaf) => keyOf(leaf.path) === key));

const swap = (it: Pane, id: string, to: (leaf: Leaf) => Pane): Pane => (isSplit(it) ? { ...it, a: swap(it.a, id, to), b: swap(it.b, id, to) } : it.id === id ? to(it) : it);
function without(it: Pane, id: string): Pane | undefined {
  if (!isSplit(it)) return it.id === id ? undefined : it;
  const a = without(it.a, id), b = without(it.b, id);
  return a && b ? { ...it, a, b } : a ?? b;
}
/** 从它那一组里拿出来。只剩一格就不成一组了，剩下的 left 单独看。 */
function take(groups: Split[], id: string) {
  let left: Leaf | undefined;
  const rest = groups.flatMap((group) => {
    if (!leavesOf(group).some((leaf) => leaf.id === id)) return [group];
    const it = without(group, id)!;
    if (isSplit(it)) return [it];
    left = it;
    return [];
  });
  return { rest, left };
}
const change = (id: string, to: (leaf: Leaf) => Leaf) => set({ groups: now.groups.map((group) => (leavesOf(group).some((leaf) => leaf.id === id) ? (swap(group, id, to) as Split) : group)) });

/** 焦点在的那一格跟着地址走。 */
export function follow(id: string, path: string, state: unknown) {
  const leaf = now.groups.flatMap(leavesOf).find((it) => it.id === id);
  if (leaf && (leaf.path !== path || leaf.state !== state)) change(id, (it) => ({ ...it, path, state }));
}

/** 换到这一格。前进后退记的是看过哪条对话，不记在格子之间来回。 */
export function focusPane(id: string) {
  const leaf = view()?.group && leavesOf(view()!.group).find((it) => it.id === id);
  if (leaf && keyOf(leaf.path) !== keyOf(here())) go(leaf.path, { replace: true, state: leaf.state });
}

let fills: ((path: string) => void) | undefined;
/** 没有焦点的那一格里，新对话开出来了：它的标签换成这一条。 */
export const onFilled = (then?: typeof fills) => void (fills = then);

/** 在一格里点了链接、开出了新对话：换的是这一格。去的不是对话，就离开分屏，回来还在。 */
export function navigateIn(id: string, to: string, opts?: { replace?: boolean; state?: unknown }) {
  const url = new URL(to, window.location.href), path = url.pathname + url.search;
  const found = view();
  if (!found || !isTalk(path)) return go(to, opts);
  const leaves = leavesOf(found.group), me = leaves.find((leaf) => leaf.id === id), key = keyOf(path);
  if (!me) return go(to, opts);
  const there = leaves.find((leaf) => leaf !== me && keyOf(leaf.path) === key);
  if (there) return go(to, { ...opts, replace: true });
  const elsewhere = now.groups.flatMap(leavesOf).find((leaf) => leaf !== me && keyOf(leaf.path) === key);
  if (elsewhere) set({ groups: take(now.groups, elsewhere.id).rest });
  const was = keyOf(me.path);
  // 旁支去了别的对话，就不再是旁支，关掉时不能把那一条收起来。
  change(id, (leaf) => ({ ...leaf, path, state: opts?.state, side: was === key || was.startsWith("new") ? leaf.side : undefined }));
  if (found.on.id === id) go(to, opts);
  else if (was.startsWith("new")) fills?.(path);
}

const boxOf = (id: string) => document.querySelector<HTMLElement>(`[data-pane-id="${CSS.escape(id)}"]`)?.getBoundingClientRect();
const dirOf = (edge: Edge) => (edge === "left" || edge === "right" ? "row" : "col");
const fits = (box: DOMRect, edge: Edge) => (dirOf(edge) === "row" ? box.width : box.height) / 2 >= LEAST[dirOf(edge)];
const current = () => view()?.on.id ?? (isTalk(here()) ? now.solo : undefined);
/** 正看着的这一格，那一边还分得出一格。 */
export const hasRoom = (edge: Edge) => {
  const id = current(), box = id && boxOf(id);
  return !!box && fits(box, edge);
};

/** 把一条对话放到一格的旁边。已经分在哪儿的就挪过来。 */
export function splitWith(path: string, { id, edge }: Aim, side?: string) {
  const key = keyOf(path), moved = now.groups.flatMap(leavesOf).find((leaf) => keyOf(leaf.path) === key);
  if (moved?.id === id) return;
  const url = here(), solo: Leaf = { id: now.solo, path: url, state: window.history.state as unknown };
  if (!view() && id === solo.id && keyOf(url) === key) return;
  const { rest, left } = moved ? take(now.groups, moved.id) : { rest: now.groups, left: undefined };
  const at = left?.id === id ? left : id === solo.id && !rest.flatMap(leavesOf).some((leaf) => leaf.id === id) ? solo : undefined;
  const leaf: Leaf = { id: moved?.id ?? fresh(), path: moved?.path ?? path, state: moved?.state, side: moved?.side ?? side };
  const both = (old: Leaf): Split => ({ dir: dirOf(edge), at: 0.5, ...(edge === "left" || edge === "top" ? { a: leaf, b: old } : { a: old, b: leaf }) });
  if (at) set({ groups: [...rest, both(at)], solo: fresh() });
  else set({ groups: rest.map((group) => (leavesOf(group).some((it) => it.id === id) ? (swap(group, id, both) as Split) : group)) });
  go(leaf.path, { state: leaf.state, replace: keyOf(url) === keyOf(leaf.path) });
}
/** 放到正看着的这一格旁边。放不下就不动，回 false。 */
export function splitHere(path: string, edge: Edge, side?: string) {
  const id = current();
  if (!id || !hasRoom(edge)) return false;
  splitWith(path, { id, edge }, side);
  return true;
}

/** 不分屏，单独打开。 */
export const openAlone = (path: string) => go(path);

/** 收掉一格，它那块地方让给挨着的。对话还在，标签也还在。 */
export function closePane(id: string) {
  const found = view();
  if (!found) return;
  const leaves = leavesOf(found.group), n = leaves.findIndex((leaf) => leaf.id === id), next = leaves[n + 1] ?? leaves[n - 1];
  const { rest, left } = take(now.groups, id);
  set({ groups: rest, ...(left && { solo: left.id }) });
  if (found.on.id === id && next) go(next.path, { replace: true, state: next.state });
}
/** 关了这些标签，它们的格子一起收。正看着的在里面，回同一组里还留着的那条的地址。 */
export function dropPanes(keys: string[]) {
  const gone = (leaf: Leaf) => keys.includes(keyOf(leaf.path)) || (keys.includes("new") && keyOf(leaf.path).startsWith("new"));
  const found = view(), stays = found && gone(found.on) ? leavesOf(found.group).find((leaf) => !gone(leaf)) : undefined;
  let { groups, solo } = now;
  for (const leaf of groups.flatMap(leavesOf).filter(gone)) {
    const { rest, left } = take(groups, leaf.id);
    if (left && (left.id === stays?.id || left.id === found?.on.id)) solo = left.id;
    groups = rest;
  }
  if (groups !== now.groups) set({ groups, solo });
  return stays?.path;
}

/** 从整组的顶上往下走到哪一道：a 是前一半，b 是后一半。 */
export function resize(group: Split, way: string, at: number) {
  const turn = (it: Pane, way: string): Pane => (!isSplit(it) ? it : !way ? { ...it, at } : way[0] === "a" ? { ...it, a: turn(it.a, way.slice(1)) } : { ...it, b: turn(it.b, way.slice(1)) });
  const first = leavesOf(group)[0]!.id;
  set({ groups: now.groups.map((it) => (leavesOf(it)[0]!.id === first ? (turn(it, way) as Split) : it)) });
}

export interface Box {
  x: number;
  y: number;
  w: number;
  h: number;
}
/** 每一格、每一道缝在哪儿，都按整块的几分之几算。box 是这道缝分的那一块。 */
export function placed(it: Pane, box: Box = { x: 0, y: 0, w: 1, h: 1 }, way = ""): { leaves: (Leaf & { box: Box })[]; seams: { way: string; dir: Split["dir"]; at: number; box: Box }[] } {
  if (!isSplit(it)) return { leaves: [{ ...it, box }], seams: [] };
  const { x, y, w, h } = box, { at, dir } = it;
  const a = placed(it.a, dir === "row" ? { x, y, w: w * at, h } : { x, y, w, h: h * at }, way + "a");
  const b = placed(it.b, dir === "row" ? { x: x + w * at, y, w: w * (1 - at), h } : { x, y: y + h * at, w, h: h * (1 - at) }, way + "b");
  return { leaves: [...a.leaves, ...b.leaves], seams: [{ way, dir, at, box }, ...a.seams, ...b.seams] };
}
/** 缝最多挪到哪儿，两边都还用得了。 */
export const within = (at: number, room: number, dir: Split["dir"]) => {
  const least = Math.min(0.5, Math.max(NARROW, LEAST[dir] / room));
  return Math.max(least, Math.min(1 - least, at));
};

/** 拖着一条对话到了这儿，松手会落在哪一格的哪一边：离得最近、也分得开的那边。 */
export function aimAt(x: number, y: number, key: string) {
  let aim: Aim | undefined;
  for (const el of document.querySelectorAll<HTMLElement>("[data-pane-id]")) {
    const box = el.getBoundingClientRect(), { paneId: id = "", paneKey } = el.dataset;
    if (x < box.left || x > box.right || y < box.top || y > box.bottom || paneKey === key) continue;
    const far: Record<Edge, number> = { left: (x - box.left) / box.width, right: (box.right - x) / box.width, top: (y - box.top) / box.height, bottom: (box.bottom - y) / box.height };
    const edge = (Object.keys(far) as Edge[]).filter((it) => fits(box, it)).sort((a, b) => far[a] - far[b])[0];
    if (edge) aim = { id, edge };
  }
  if (aim?.id !== now.aim?.id || aim?.edge !== now.aim?.edge) set({ aim });
}
/** 松手了。对得上一格就放进去。keep 是 false 就是反悔了。 */
export function dropAim(path: string, keep: boolean) {
  const { aim } = now;
  if (!aim) return false;
  set({ aim: undefined });
  if (keep) splitWith(path, aim);
  return keep;
}
