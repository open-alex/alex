import { useInfiniteQuery, useQueryClient, type InfiniteData } from "@tanstack/react-query";
import { useEffect, useMemo, useState } from "react";
import { useRoute } from "wouter";
import { api, type ThreadFilter, type ThreadInfo, type ThreadPage } from "@/api/client";
import { useWorkStatus } from "@/lib/workStatus";
import { threadActivity } from "./threadActivity";

const SIZE = 50;
const changed = (th: ThreadInfo) => Date.parse(th.UpdatedAt) || 0;
type Read = InfiniteData<ThreadPage, string> | undefined;

/**
 * 按筛选一页一页取对话。事件来了从第一页起整条重读，所以两页之间不会漏掉谁。
 */
function useThreadPages(filter: ThreadFilter, enabled: boolean, size = SIZE) {
  const qc = useQueryClient();
  const atHand = (): Read => {
    const threads = qc.getQueryData<ThreadInfo[]>(["threads"]);
    return threads && !filter.node && !filter.archived && !filter.groups ? { pages: [{ threads, next: "" }], pageParams: [""] } : undefined;
  };
  const q = useInfiniteQuery({
    queryKey: ["threads", "pages", filter, size],
    queryFn: ({ pageParam, signal }) => api.threadPage(filter, size, pageParam, signal),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    // 换设备、多打一个字，都先留着原来的，换成别的词就不留。从首页过来先用首页取到的。
    placeholderData: (before: Read, of) => {
      const { q: was = "" } = (of?.queryKey[2] ?? {}) as ThreadFilter;
      return filter.q ? (was && (filter.q.includes(was) || was.includes(filter.q)) ? before : undefined) : before ?? atHand();
    },
    enabled,
  });
  // 断网时请求先攒着，不算失败，也没有结果。
  const failed = q.isError || (!!filter.q && enabled && (q.isPaused || q.failureCount > 0));
  // 搜不了的时候，上一个词的结果不能冒充这个词的。
  const pages = failed && q.isPlaceholderData ? undefined : q.data?.pages;
  const read = useMemo(() => {
    // 第一页还带着更早的、没了结的那些。翻到它们之前，按时间排的地方先不放，不然会插在半路。
    const early = new Set<string>();
    const all = new Map<string, ThreadInfo>();
    pages?.forEach((page, i) =>
      page.threads?.forEach((th, at) => {
        if (i > 0) early.delete(th.ID);
        else if (at >= size) early.add(th.ID);
        if (!all.has(th.ID)) all.set(th.ID, th);
      }),
    );
    if (!pages?.at(-1)?.next) early.clear();
    return { rows: [...all.values()].sort((a, b) => changed(b) - changed(a)), early, total: pages?.at(-1)?.total };
  }, [pages, size]);
  return {
    ...read,
    more: q.hasNextPage,
    busy: q.isFetching,
    failed,
    current: !!q.data && !q.isPlaceholderData,
    next: q.fetchNextPage,
    retry: q.refetch,
  };
}

/**
 * 全部对话，或者找到的那些。接口按标题和说过的话找：标题会换成概括的说法，本人记得的往往是自己说过的原话。
 * 它在等什么、在哪台设备上，只有页面知道，在已经取到的里面找。inGroups 是找的时候也找群里的，size 是一页取多少条。
 */
export function useThreadList(query: string, { node = "", archived = false, groups, pinned, inGroups, size }: Omit<ThreadFilter, "q"> & { inGroups?: boolean; size?: number } = {}, enabled = true) {
  const words = query.trim().toLowerCase();
  const asked = useSettled(words);
  const list = useThreadPages({ node, archived, groups, pinned }, enabled, size);
  const found = useThreadPages({ q: asked, node, archived, groups: groups ?? (inGroups ? "too" : undefined) }, enabled && asked !== "");
  const progress = useWorkStatus().data;
  const [home] = useRoute("/");
  const read = useMemo(() => {
    const activities = new Map([...list.rows, ...(asked ? found.rows : [])].map((th) => [th.ID, threadActivity(th, progress, home)]));
    if (!words) return { rows: list.rows, activities, total: list.total };
    const says = (th: ThreadInfo) =>
      [activities.get(th.ID)?.search, th.ID, th.group?.name, th.group?.by, th.latest_session?.node_name || th.latest_session?.node_id, th.latest_session?.harness].some((v) => v?.toLowerCase().includes(words));
    const hits = asked ? found.rows : [];
    const known = new Set(hits.map((th) => th.ID));
    const rows = [...hits, ...list.rows.filter((th) => !known.has(th.ID) && says(th))].sort((a, b) => changed(b) - changed(a));
    return { rows, activities, total: Math.max(rows.length, (found.more && found.total) || 0) };
  }, [list.rows, list.total, found.rows, found.total, found.more, progress, words, asked, home]);
  const source = asked ? found : list;
  return { ...source, ...read, words, asked, current: source.current && asked === words };
}

/** 停下来不打字了才算数，免得每个字都去问一遍。 */
function useSettled(words: string): string {
  const [settled, setSettled] = useState(words);
  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(words), words ? 160 : 0);
    return () => window.clearTimeout(timer);
  }, [words]);
  return words && settled;
}
