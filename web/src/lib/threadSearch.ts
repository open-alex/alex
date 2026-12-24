import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { api, type ThreadInfo } from "@/api/client";
import { threadActivity } from "@/components/chat/threadActivity";
import { useWorkStatus } from "@/lib/workStatus";

/**
 * 按标题、状态、设备、执行器和说过的话找对话。标题会换成概括的说法，本人记得的往往是自己说过的原话。
 * threads 是手边已有的，更早的由 Hub 去找。没有要找的字时，原样还回来。
 */
export function useThreadSearch(threads: ThreadInfo[], query: string) {
  const words = query.trim().toLowerCase();
  const asked = words.length >= 2;
  const progress = useWorkStatus().data;
  const hub = useQuery({
    queryKey: ["threads", "find", words],
    queryFn: ({ signal }) => api.findThreads(words, signal),
    enabled: asked,
    placeholderData: keepPreviousData, // 每打一个字都换一次，上一次的留到新的来
  });
  // 断网时请求会先攒着，不算失败，也没有结果。
  const failed = asked && (hub.isPaused || hub.isError || hub.failureCount > 0);
  const more = asked && !(failed && hub.isPlaceholderData) ? hub.data : undefined;
  const all = useMemo(() => {
    const known = new Set(threads.map((th) => th.ID));
    return [...threads, ...(more ?? []).filter((th) => !known.has(th.ID))];
  }, [threads, more]);
  const activities = useMemo(() => new Map(all.map((th) => [th.ID, threadActivity(th, progress)])), [all, progress]);
  const found = useMemo(() => {
    if (!words) return all;
    const theirs = new Set(more?.map((th) => th.ID));
    return all.filter(
      (th) =>
        theirs.has(th.ID) ||
        activities.get(th.ID)?.search.includes(words) ||
        [th.Title, th.ID, th.latest_session?.node_name || th.latest_session?.node_id, th.latest_session?.harness].some((v) =>
          v?.toLowerCase().includes(words),
        ),
    );
  }, [all, words, more, activities]);
  return { found, activities, searching: asked && hub.isFetching, failed };
}
