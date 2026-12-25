import { useState } from "react";
import type { TimelineWhole } from "@/api/client";

/** 眼前的一行在哪儿。part 是哪一轮；block 是行里正读到的那一段，整行换成了回答，还照它对。 */
export type Place = { id: string; part?: string; top: number; block?: Block };
export type Block = { text: string; nth: number; top: number };

/** 离开首页时的样子。点进一条对话再回来还在原处，摊开的也还摊开着；刷新就从头来。 */
export const left = {
  /** 看过这一页了。第一次打开和后来又回来不一样。 */
  been: false,
  follow: true,
  places: [] as Place[],
  /** 看到哪一行为止，后面的是新来的。 */
  read: undefined as string | undefined,
  /** 哪一轮的全文和过程摊开着，哪一轮他自己收起来了。 */
  opened: new Map<string, boolean>(),
  /** 那一轮眼前写着的全文。正在写的换成回答、回答又换了一份，新的读到之前还照这份显示。 */
  shown: new Map<string, TimelineWhole>(),
  /** 那一轮的过程里展开了哪几组。 */
  groups: new Map<string, Record<string, boolean>>(),
  /** 哪一段离开已经带他看过了，记的是从什么时候离开的。 */
  away: "",
};

/** 过程里展开的那几组，写着写着换成了回答也还展开着。 */
export function useGroups(turn: string) {
  const [groups, setGroups] = useState(left.groups.get(turn) ?? {});
  const toggle = (key: string) => {
    const now = { ...groups, [key]: !groups[key] };
    left.groups.set(turn, now);
    setGroups(now);
  };
  return [groups, toggle] as const;
}
