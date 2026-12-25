import { useEffect, useState } from "react";
import { useLocation, useSearch } from "wouter";
import { HOME, pageAt, pageOf, threadAt } from "./pages";

/** 标签栏上开着的一格：一条对话，或者菜单里的页。那些页共用一格，换页时换名字，记着上次停在哪个地址。 */
export interface Tab {
  key: string;
  path: string;
  /** 对话的名字和谁做的，记着是为了列表里翻不到它的时候还写得出来 */
  title?: string;
  harness?: string;
}
export const PAGE = "page";

/** 只记在这台浏览器里。 */
const KEPT = "alex-tabs";
function kept(): Tab[] {
  try {
    const all = JSON.parse(localStorage.getItem(KEPT) ?? "[]") as Tab[];
    return Array.isArray(all) ? all.filter((tab) => typeof tab?.key === "string" && typeof tab.path === "string") : [];
  } catch {
    return [];
  }
}

/** 眼前这个地址是哪一格。总台那一格一直在，不记在这里。 */
export function tabAt(pathname: string, search = ""): Tab | undefined {
  const id = threadAt(pathname);
  if (id) return { key: id, path: `/c/${id}` };
  return pageAt(pathname) === pageOf(HOME) ? undefined : { key: PAGE, path: pathname + (search && "?" + search) };
}

/** 开着哪些标签。选中的是哪个只看地址，所以前进、后退、刷新都对得上；地址到了没开着的，就开出来。 */
export function useTabs() {
  const [pathname, navigate] = useLocation();
  const search = useSearch();
  const [opened, setOpened] = useState(kept);
  const at = tabAt(pathname, search);
  const tabs = !at ? opened : opened.some((tab) => tab.key === at.key) ? opened.map((tab) => (tab.key === at.key && tab.path !== at.path ? { ...tab, path: at.path } : tab)) : [...opened, at];
  const saved = JSON.stringify(tabs);
  useEffect(() => {
    localStorage.setItem(KEPT, saved);
    setOpened((was) => (JSON.stringify(was) === saved ? was : (JSON.parse(saved) as Tab[])));
  }, [saved]);

  /** 关的是正看着的，落到右边那个；没有就左边，再没有就总台。 */
  const close = (key: string) => {
    const i = tabs.findIndex((tab) => tab.key === key), left = tabs.filter((tab) => tab.key !== key);
    setOpened(left);
    if (key === at?.key) navigate((left[i] ?? left[i - 1])?.path ?? HOME);
  };
  const learn = (key: string, title: string, harness?: string) =>
    setOpened((was) => was.map((tab) => (tab.key === key && (tab.title !== title || tab.harness !== harness) ? { ...tab, title, harness } : tab)));
  return { tabs, current: at?.key ?? HOME, close, learn };
}
