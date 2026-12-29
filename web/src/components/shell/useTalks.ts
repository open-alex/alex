import { useMemo } from "react";
import { useThreadList } from "@/components/chat/useThreadPages";
import { useWorkStatus } from "@/lib/workStatus";
import { talkOf } from "./twigs";

/** 树一次取这么多条，接口一次最多也只给这么多。 */
const PAGE = 200;

/** 只看哪些：找几个字，一台设备上的，群里的，归档的。都是空的就是平常那样，群里的和归档的不在里面。 */
export interface Narrow {
  words: string;
  /** 设备的编号 */
  node: string;
  place: "" | "groups" | "archived";
}
export const WHOLE: Narrow = { words: "", node: "", place: "" };

/** 树上的那些对话，桌面的左栏和手机的抽屉是同一份。 */
export function useTalks({ words, node, place }: Narrow = WHOLE, enabled = true) {
  const list = useThreadList(words, { size: PAGE, node, archived: place === "archived", groups: place === "groups" ? "only" : place ? "too" : undefined, pinned: !place, inGroups: true }, enabled), { rows, activities } = list;
  const work = useWorkStatus().data;
  const talks = useMemo(() => rows.map((th) => talkOf(th, activities.get(th.ID)!, work)), [rows, activities, work]);
  return {
    talks, total: list.total, rest: list.more ? Math.max(0, (list.total ?? 0) - rows.length) : 0, busy: list.busy, failed: list.failed, ready: list.current,
    onMore: () => void list.next(), onRetry: () => void list.retry(),
  };
}
export type Talks = ReturnType<typeof useTalks>;
