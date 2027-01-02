import { useInfiniteQuery, useQuery, useQueryClient, type InfiniteData } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef } from "react";
import { api, type TimelinePage, type TimelineRow } from "@/api/client";

type Pages = InfiniteData<TimelinePage, string>;
const keyOf = (topic: string) => (topic ? ["timeline", topic] : ["timeline"]);

/** 从早到晚的一条线。往上翻时一页一页接在前面。topic 是只看哪一件，不写就是全部。 */
export function useTimeline(topic = "") {
  const qc = useQueryClient();
  const query = useInfiniteQuery({
    queryKey: keyOf(topic),
    queryFn: ({ pageParam, signal }) => api.timeline(topic, pageParam, signal),
    initialPageParam: "",
    getNextPageParam: (page) => page.before || undefined,
    // 点进一条对话看一阵再回来，翻出来的旧的还在。
    gcTime: 60 * 60_000,
    // 换成只看一件、换回来，先留着眼前的，读到了一次换过去，中间不空一下也不跳。
    placeholderData: (was) => was,
  });
  // 眼前这些是哪一件的。换的时候还没读到，就还是上一个。
  const of = useRef(topic);
  if (!query.isPlaceholderData) of.current = topic;
  const pages = query.data?.pages;
  const rows = useMemo(() => {
    // 翻页的时候有一行换了位置，两页里就都有它，留新的那份。
    const seen = new Set<string>();
    const all: TimelineRow[] = [];
    for (const page of pages ?? []) {
      const mine = (page.rows ?? []).filter((r) => !seen.has(r.id));
      for (const r of mine) seen.add(r.id);
      all.unshift(...mine);
    }
    return all;
  }, [pages]);
  const checks = useMemo(() => (pages ?? []).flatMap((page) => page.checks ?? []).sort((a, b) => Date.parse(a.at) - Date.parse(b.at)), [pages]);
  /** 回到最下面以后，翻出来的旧的就放掉，免得每来一句都把它们重读一遍。 */
  const trim = useCallback(() => {
    // 放掉旧的不算又读了一遍：刚送到、还没读到的那句照这个时间认，不能提前收走。
    qc.setQueryData<Pages>(keyOf(topic), (d) =>
      d && d.pages.length > 2 ? { pages: d.pages.slice(0, 2), pageParams: d.pageParams.slice(0, 2) } : undefined, { updatedAt: qc.getQueryState(keyOf(topic))?.dataUpdatedAt });
  }, [qc, topic]);
  return { query, rows, checks, trim, newest: pages?.[0], of: of.current };
}

/** 全文和过程，点开才取。 */
export const useWhole = (id: string, enabled: boolean) =>
  useQuery({ queryKey: ["timelineRow", id], queryFn: ({ signal }) => api.timelineRow(id, signal), enabled, staleTime: 60_000 });

/** 最新一行在眼前就告诉 Alex。一直开着看的，每分钟说一次，用来分清在看和走开了。 */
export function useSeeing(id: string | undefined, near: boolean, isNear: () => boolean) {
  useEffect(() => {
    if (!id || !near) return;
    const tell = () => {
      if (document.visibilityState === "visible" && isNear()) void api.timelineSeen(id).catch(() => {});
    };
    tell();
    const again = window.setInterval(tell, 60_000);
    document.addEventListener("visibilitychange", tell);
    return () => {
      window.clearInterval(again);
      document.removeEventListener("visibilitychange", tell);
    };
  }, [id, near, isNear]);
}
