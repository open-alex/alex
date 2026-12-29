import { useEffect, useRef, useState } from "react";
import { useLocation, useSearch } from "wouter";
import { HOME, pageAt, pageOf, threadAt } from "./pages";

/** 标签栏上开着的一格：一条对话、还没说话的新对话，或者菜单里的页。那些页共用一格，换页时换名字，记着上次停在哪个地址。 */
export interface Tab {
  key: string;
  path: string;
  /** 对话的名字和谁做的，记着是为了列表里翻不到它的时候还写得出来 */
  title?: string;
  harness?: string;
}
export const PAGE = "page";
/** 还没说话的那条新对话，和浏览器的新标签页一样自己占一格 */
export const FRESH = "new";
const FRESH_AT = "/c";

/** 只记在这台浏览器里。 */
const KEPT = "alex-tabs";
function kept(): Tab[] {
  try {
    const all = JSON.parse(localStorage.getItem(KEPT) ?? "[]") as Tab[];
    return Array.isArray(all) ? all.filter((tab) => typeof tab?.key === "string" && typeof tab.path === "string" && !(tab.key === PAGE && tab.path === FRESH_AT)) : [];
  } catch {
    return [];
  }
}

/** 眼前这个地址是哪一格。总台那一格一直在，不记在这里。 */
export function tabAt(pathname: string, search = ""): Tab | undefined {
  const id = threadAt(pathname);
  if (id) return { key: id, path: `/c/${id}` };
  if (pathname === FRESH_AT) return { key: FRESH, path: FRESH_AT };
  return pageAt(pathname) === pageOf(HOME) ? undefined : { key: PAGE, path: pathname + (search && "?" + search) };
}

/** 眼前这一格开着就更新地址，没开着就开在最后。从新对话那一格去了一条没开着的对话，就用那一格，不多留一格空的。 */
function arrange(opened: Tab[], at: Tab | undefined, last?: string): Tab[] {
  if (!at) return opened;
  if (opened.some((tab) => tab.key === at.key)) return opened.map((tab) => (tab.key === at.key && tab.path !== at.path ? { ...tab, path: at.path } : tab));
  if (last === FRESH && at.key !== PAGE && opened.some((tab) => tab.key === FRESH)) return opened.map((tab) => (tab.key === FRESH ? at : tab));
  return [...opened, at];
}

/** 开着哪些标签。选中的是哪个只看地址，所以前进、后退、刷新都对得上；地址到了没开着的，就开出来。 */
export function useTabs() {
  const [pathname, navigate] = useLocation();
  const search = useSearch();
  const [opened, setOpened] = useState(kept);
  const at = tabAt(pathname, search);
  const last = useRef(at?.key);
  const tabs = arrange(opened, at, last.current);
  const saved = JSON.stringify(tabs);
  useEffect(() => {
    localStorage.setItem(KEPT, saved);
    setOpened((was) => (JSON.stringify(was) === saved ? was : (JSON.parse(saved) as Tab[])));
  }, [saved]);
  useEffect(() => {
    last.current = at?.key;
  }, [at?.key]);

  /** 关的是正看着的，落到右边那个；没有就左边，再没有就总台。 */
  const close = (key: string) => {
    const i = tabs.findIndex((tab) => tab.key === key), left = tabs.filter((tab) => tab.key !== key);
    setOpened(left);
    if (key === at?.key) navigate((left[i] ?? left[i - 1])?.path ?? HOME);
  };
  const learn = (key: string, title: string, harness?: string) =>
    setOpened((was) => was.map((tab) => (tab.key === key && (tab.title !== title || tab.harness !== harness) ? { ...tab, title, harness } : tab)));
  /** 挪到第几个，从总台后面数起。 */
  const move = (key: string, to: number) => {
    const tab = tabs.find((it) => it.key === key), next = tabs.filter((it) => it.key !== key);
    if (!tab || to < 0 || to > next.length) return;
    next.splice(to, 0, tab);
    setOpened(next);
  };
  return { tabs, current: at?.key ?? HOME, close, learn, move };
}
