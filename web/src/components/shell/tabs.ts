import { useEffect, useRef, useState } from "react";
import { useDeskId } from "@/components/home/Desk";
import { useLocation, useSearch } from "wouter";
import { useHistoryState } from "wouter/use-browser-location";
import { dropPanes, isPaned, onFilled } from "./panes";
import { HOME, pageAt, pageOf, threadAt } from "./pages";
import type { Talk } from "./twigs";

/** 标签栏上开着的一格：一条对话、还没说话的新对话，或者菜单里的页。那些页共用一格，换页时换名字，记着上次停在哪个地址。 */
export interface Tab {
  key: string;
  path: string;
  /** 对话的名字、谁做的、归哪个项目，记着是为了列表里翻不到它的时候还写得出来 */
  title?: string;
  harness?: string;
  project?: { id: string; name: string };
  /** 从左栏点开看一眼的，下一次点开的就用这一格。最多一个 */
  glance?: boolean;
}
export const PAGE = "page";
/** 还没说话的那条新对话，和浏览器的新标签页一样自己占一格 */
export const FRESH = "new";
const FRESH_AT = "/c";

/** 一次关掉的那些。before 是关之前的样子，放回去时照它找位置；at 是当时正看着的，关的里面有它才记。 */
interface Closed {
  before: Tab[];
  gone: string[];
  at?: string;
}
const UNDO = 20;

/** 开着哪些、哪几组收着，只记在这台浏览器里；刚关了什么只记在这个窗口里。 */
const KEPT = "alex-tabs", SHUT = "alex-tabs-shut", CLOSED = "alex-tabs-closed";
function read<T>(from: Storage, key: string, fits: (it: T) => boolean): T[] {
  try {
    const all = JSON.parse(from.getItem(key) ?? "[]") as T[];
    return Array.isArray(all) ? all.filter(fits) : [];
  } catch {
    return [];
  }
}
const kept = () => read<Tab>(localStorage, KEPT, (tab) => typeof tab?.key === "string" && typeof tab.path === "string" && !(tab.key === PAGE && tab.path === FRESH_AT));

/** 眼前这个地址是哪一格。总台那一格一直在，不记在这里。 */
export function tabAt(pathname: string, search = ""): Tab | undefined {
  const id = threadAt(pathname);
  if (id) return { key: id, path: `/c/${id}` };
  const from = new URLSearchParams(search).get("from");
  if (pathname === FRESH_AT) return { key: FRESH, path: FRESH_AT + (from ? "?from=" + encodeURIComponent(from) : "") };
  return pageAt(pathname) === pageOf(HOME) ? undefined : { key: PAGE, path: pathname + (search && "?" + search) };
}

const has = (tabs: Tab[], key: string) => tabs.some((tab) => tab.key === key);
const mates = (a: Tab, b: Tab) => !!a.project && a.project.id === b.project?.id;
const fixed = (tab: Tab): Tab => ({ ...tab, glance: undefined });
const swapped = (tabs: Tab[], at: number, tab: Tab) => tabs.map((it, i) => (i === at ? tab : it));

/** 放在 to 那儿；同一个项目的已经开着，就排到它们最后面。 */
function put(tabs: Tab[], tab: Tab, to: number): Tab[] {
  const last = tabs.map((it) => mates(it, tab)).lastIndexOf(true), at = last < 0 ? to : last + 1;
  return [...tabs.slice(0, at), tab, ...tabs.slice(at)];
}

/** 同一个项目的挨在一起，跟着最前面的那个。 */
const gather = (tabs: Tab[]) => tabs.flatMap((tab, i) => (!tab.project ? [tab] : tabs.findIndex((it) => mates(it, tab)) === i ? tabs.filter((it) => mates(it, tab)) : []));

/** 排的时候一起挪的那些：同一个项目的是一块，别的各是一块。 */
export const blocks = (tabs: Tab[]) => tabs.reduce<Tab[][]>((all, tab) => {
  const last = all.at(-1);
  if (last && mates(last[0]!, tab)) last.push(tab);
  else all.push([tab]);
  return all;
}, []);

/** 名字、谁做的、归哪个项目，照左栏的来。 */
const told = (tab: Tab, talk?: Talk): Tab => (talk ? { ...tab, title: talk.title, harness: talk.harness, project: talk.project && { id: talk.project.id, name: talk.project.name } } : tab);

/** 归到别的项目了，就挪到那一组的最后。 */
const filled = (tabs: Tab[], talks: Talk[]) => tabs.reduce((all, tab) => {
  const now = told(tab, talks.find((talk) => talk.id === tab.key)), at = all.findIndex((it) => it.key === tab.key);
  return !now.project || mates(now, tab) ? swapped(all, at, now) : put(all.filter((_, i) => i !== at), now, at);
}, tabs);

/**
 * 眼前这一格开着就更新地址，没开着就开在最后。
 * 从新对话那一格去了一条没开着的对话，就用那一格，不多留一格空的；从左栏点开看一眼的，用上次看一眼的那一格。
 */
function arrange(opened: Tab[], at: Tab | undefined, last: string | undefined, glance: boolean, talks: Talk[]): Tab[] {
  if (!at) return opened;
  if (has(opened, at.key)) return opened.map((tab) => (tab.key === at.key && tab.path !== at.path ? { ...tab, path: at.path } : tab));
  const seen = glance && at.key !== PAGE;
  const gives = (tab: Tab) => !isPaned(tab.key) && ((tab.key === FRESH && last === FRESH && at.key !== PAGE) || (seen && !!tab.glance));
  const from = opened.indexOf(opened.find((tab) => tab.key === FRESH && gives(tab)) ?? opened.find(gives)!);
  const left = opened.filter((tab) => !gives(tab));
  const to = from < 0 ? left.length : opened.slice(0, from).filter((tab) => !gives(tab)).length;
  return put(left, { ...told(at, talks.find((talk) => talk.id === at.key)), glance: seen || undefined }, to);
}

let shutting: ((key: string) => void) | undefined;
/** 不经标签栏关掉一个，比如收起来的旁支。不记进「撤销关闭」。 */
export const shutTab = (key: string) => shutting?.(key);
let closing: ((key: string) => void) | undefined;
/** 关掉一个标签，和点它的叉一样：正看着它就去旁边那个，也能「撤销关闭」。没有标签栏的时候回 false。 */
export const closeTab = (key: string) => !!closing && (closing(key), true);
let keeping: ((key: string) => void) | undefined;
/** 看一眼的那一格留下来，不再让给下一条：在里面说了话，双击了它，或者拖过它。 */
export const keep = (key: string) => keeping?.(key);

/** 开着哪些标签。选中的是哪个只看地址，所以前进、后退、刷新都对得上；地址到了没开着的，就开出来。 */
export function useTabs(talks: Talk[]) {
  const [pathname, navigate] = useLocation();
  const search = useSearch();
  const glance = !!useHistoryState<{ glance?: boolean } | null>()?.glance;
  const [opened, setOpened] = useState(kept);
  const [shut, setShut] = useState(() => read<string>(localStorage, SHUT, (id) => typeof id === "string"));
  const [closed, setClosed] = useState(() => read<Closed>(sessionStorage, CLOSED, (it) => Array.isArray(it?.before) && Array.isArray(it.gone)));
  const desk = useDeskId();
  const at = desk && threadAt(pathname) === desk ? undefined : tabAt(pathname, search);
  const last = useRef(at?.key);
  const tabs = gather(filled(arrange(opened.filter((tab) => tab.key !== desk), at, last.current, glance, talks), talks));
  const saved = JSON.stringify(tabs);
  useEffect(() => {
    localStorage.setItem(KEPT, saved);
    setOpened((was) => (JSON.stringify(was) === saved ? was : (JSON.parse(saved) as Tab[])));
  }, [saved]);
  useEffect(() => {
    last.current = at?.key;
  }, [at?.key]);
  useEffect(() => {
    keeping = (key) => setOpened((was) => was.map((tab) => (tab.key === key && tab.glance ? fixed(tab) : tab)));
    return () => void (keeping = undefined);
  }, []);

  useEffect(() => {
    shutting = (key) => setOpened((was) => was.filter((tab) => tab.key !== key));
    onFilled((path) => setOpened((was) => {
      const tab = tabAt(path)!, n = was.findIndex((it) => it.key === FRESH);
      return n < 0 || has(was, tab.key) ? was : swapped(was, n, tab);
    }));
    return () => {
      shutting = undefined;
      onFilled();
    };
  }, []);

  // 一组散了就不再记着它收着，下次凑成一组是摊开的。
  const folded = shut.filter((id) => blocks(tabs).some((block) => block.length > 1 && block[0]!.project!.id === id));
  const folds = JSON.stringify(folded);
  useEffect(() => {
    localStorage.setItem(SHUT, folds);
    setShut((was) => (JSON.stringify(was) === folds ? was : (JSON.parse(folds) as string[])));
  }, [folds]);
  const fold = (id: string) => setShut(folded.includes(id) ? folded.filter((it) => it !== id) : [...folded, id]);

  // 关掉以后又自己打开了的，不用再放回来。
  const undoable = closed.filter(({ gone }) => gone.some((key) => key !== desk && !has(tabs, key)));
  const remember = (next: Closed[]) => {
    sessionStorage.setItem(CLOSED, JSON.stringify(next));
    setClosed(next);
  };
  /** 关的里面有正看着的，分着屏就落到旁边那一格；不然落到右边还开着的那个；没有就左边，再没有就总台。 */
  const close = (keys: string[]) => {
    const gone = keys.filter((key) => has(tabs, key)), left = tabs.filter((tab) => !gone.includes(tab.key));
    if (!gone.length) return;
    const i = tabs.findIndex((tab) => tab.key === at?.key), here = !!at && gone.includes(at.key);
    remember([...undoable, { before: tabs, gone, at: here ? tabs[i]!.path : undefined }].slice(-UNDO));
    setOpened(left);
    // The strip stands only over conversations. When this leads to the desk it is gone before it would have kept this.
    localStorage.setItem(KEPT, JSON.stringify(left));
    const stays = dropPanes(gone);
    if (here) navigate(stays ?? (tabs.slice(i).find((tab) => left.includes(tab)) ?? tabs.slice(0, i).reverse().find((tab) => left.includes(tab)))?.path ?? HOME);
  };
  useEffect(() => {
    closing = (key) => close([key]);
    return () => void (closing = undefined);
  });
  /** 最近一次关掉的放回原来的位置；当时正看着的也在里面，就回到它。 */
  const undo = () => {
    const it = undoable.at(-1);
    if (!it) return;
    remember(undoable.slice(0, -1));
    setOpened(it.before.reduce((all, tab, i) => {
      if (!it.gone.includes(tab.key) || has(all, tab.key)) return all;
      const before = it.before.slice(0, i).reverse().find((x) => has(all, x.key)), to = all.findIndex((x) => x.key === before?.key) + 1;
      return [...all.slice(0, to), fixed(tab), ...all.slice(to)];
    }, tabs));
    if (it.at) navigate(it.at);
  };
  const learn = (key: string, title: string, harness?: string) =>
    setOpened((was) => was.map((tab) => (tab.key === key && (tab.title !== title || tab.harness !== harness) ? { ...tab, title, harness } : tab)));
  /** 往右挪几格，负的是往左。一组里的只在组里排；组外面的把一整组当一格；key 是项目的编号就挪那一整组。挪过的就留下来。 */
  const move = (key: string, by: number) => {
    const all = blocks(tabs), at = all.findIndex((block) => has(block, key) || (block.length > 1 && block[0]!.project!.id === key));
    if (at < 0) return;
    const inside = all[at]!.length > 1 && has(all[at]!, key);
    const list = inside ? all[at]!.map((tab) => [tab]) : all, from = inside ? list.findIndex((block) => has(block, key)) : at, to = from + by;
    if (to < 0 || to >= list.length) return;
    const next = list.filter((_, i) => i !== from);
    next.splice(to, 0, list[from]!);
    setOpened((inside ? all.flatMap((block, i) => (i === at ? next.flat() : block)) : next.flat()).map((tab) => (tab.key === key ? fixed(tab) : tab)));
  };
  return { tabs, current: at?.key ?? HOME, folded, fold, close, undo: undoable.length ? undo : undefined, learn, move };
}
