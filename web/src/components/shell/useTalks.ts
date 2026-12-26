import { useMemo } from "react";
import { useThreadList } from "@/components/chat/useThreadPages";
import { useWorkStatus } from "@/lib/workStatus";
import type { TreeProps } from "./Tree";
import { talkOf } from "./twigs";

/** 树一次取这么多条，接口一次最多也只给这么多。 */
const PAGE = 200;

/** 树上的那些对话，桌面的左栏和手机的抽屉是同一份。 */
export function useTalks() {
  const list = useThreadList("", { size: PAGE }), { rows, activities } = list;
  const work = useWorkStatus().data;
  const talks = useMemo(() => rows.map((th) => talkOf(th, activities.get(th.ID)!, work)), [rows, activities, work]);
  return {
    talks, rest: list.more ? Math.max(0, (list.total ?? 0) - rows.length) : 0, busy: list.busy, failed: list.failed, ready: list.current,
    onMore: () => void list.next(), onRetry: () => void list.retry(),
  } satisfies Partial<TreeProps>;
}
