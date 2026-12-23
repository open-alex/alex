import { useInfiniteQuery, useQueryClient, type InfiniteData } from "@tanstack/react-query";
import { useMemo } from "react";
import { api, type ThreadFilter, type ThreadInfo, type ThreadPage } from "@/api/client";

const SIZE = 50;
const changed = (th: ThreadInfo) => Date.parse(th.UpdatedAt) || 0;

/**
 * 按筛选一页一页取对话。事件来了从第一页起整条重读，所以两页之间不会漏掉谁。
 */
export function useThreadPages(filter: ThreadFilter, enabled = true) {
  const qc = useQueryClient();
  const atHand = (): InfiniteData<ThreadPage, string> | undefined => {
    const threads = qc.getQueryData<ThreadInfo[]>(["threads"]);
    return threads && !filter.node && !filter.archived ? { pages: [{ threads, next: "" }], pageParams: [""] } : undefined;
  };
  const q = useInfiniteQuery({
    queryKey: ["threads", "pages", filter],
    queryFn: ({ pageParam, signal }) => api.threadPage(filter, SIZE, pageParam, signal),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    // 换设备时先留着原来的，从首页过来先用首页取到的。搜索时不留：上一个词的结果会冒充这个词的。
    placeholderData: filter.q ? undefined : (before: InfiniteData<ThreadPage, string> | undefined) => before ?? atHand(),
    enabled,
  });
  const pages = q.data?.pages;
  const read = useMemo(() => {
    // 第一页还带着更早的、没了结的那些。翻到它们之前，按时间排的地方先不放，不然会插在半路。
    const early = new Set<string>();
    const all = new Map<string, ThreadInfo>();
    pages?.forEach((page, i) =>
      page.threads?.forEach((th, at) => {
        if (i > 0) early.delete(th.ID);
        else if (at >= SIZE) early.add(th.ID);
        if (!all.has(th.ID)) all.set(th.ID, th);
      }),
    );
    if (!pages?.at(-1)?.next) early.clear();
    return { rows: [...all.values()].sort((a, b) => changed(b) - changed(a)), early, total: pages?.at(-1)?.total };
  }, [pages]);
  return {
    ...read,
    more: q.hasNextPage,
    busy: q.isFetching,
    failed: q.isError,
    error: q.error,
    next: q.fetchNextPage,
    retry: q.refetch,
  };
}
