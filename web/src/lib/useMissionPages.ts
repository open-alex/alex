import { useInfiniteQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { api, type MissionInfo } from "@/api/client";

/** 全部事项一页一页取。没了结的不管多早，都已经在第一页里，所以后面会重复。 */
export function useMissionPages(words = "", enabled = true) {
  const q = useInfiniteQuery({
    queryKey: ["missions", "pages", words],
    queryFn: ({ pageParam, signal }) => api.missionPage(words, pageParam, signal),
    initialPageParam: "",
    getNextPageParam: (last) => last.next || undefined,
    enabled,
  });
  const pages = q.data?.pages;
  const rows = useMemo(() => pages?.flatMap((page) => page.missions ?? []) ?? [], [pages]);
  return { ...q, rows, total: pages?.at(-1)?.total };
}

/** 去掉重复的，最近动过的在前。 */
export const latestFirst = (rows: MissionInfo[]) =>
  [...new Map(rows.map((m) => [m.ID, m])).values()].sort((a, b) => Date.parse(b.UpdatedAt) - Date.parse(a.UpdatedAt));
