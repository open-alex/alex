import { t } from "@lingui/core/macro";
import { useLocation, useSearch } from "wouter";
import { Item } from "@/components/look/Menu";
import { usePhone } from "@/components/look/Look";
import { hasRoom, keyOf, matesAt, splitHere, usePanes } from "./panes";
import { keep } from "./tabs";

/** 能不能分。正开着一条对话、它自己又不在眼前，才能。 */
export function useCanSplit(id: string, path?: string) {
  const phone = usePhone(), { groups } = usePanes();
  const [pathname] = useLocation(), search = useSearch(), here = pathname + (search && "?" + search);
  if (!path || phone || !/^\/c(\/|$)/.test(pathname)) return false;
  return keyOf(path) !== id || ![...matesAt(groups, here), keyOf(here)].includes(id);
}

/** 选单里的「分到右边、下边」。path 是要放过去的；对着眼前这条点，放过去的是一条新对话。 */
export function SplitItems({ id, path, onPick }: { id: string; path: string; onPick: () => void }) {
  const put = (edge: "right" | "bottom") => () => {
    onPick();
    keep(id);
    splitHere(path, edge);
  };
  const blank = path === "/c";
  return (
    <>
      <Item icon="splitR" name={blank ? t`右边开一条新对话` : t`分到右边`} disabled={!hasRoom("right")} onPick={put("right")} />
      <Item icon="splitB" name={blank ? t`下边开一条新对话` : t`分到下边`} disabled={!hasRoom("bottom")} onPick={put("bottom")} />
    </>
  );
}
