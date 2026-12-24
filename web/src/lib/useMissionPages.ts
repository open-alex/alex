import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type MissionInfo, type MissionPage } from "@/api/client";

type Pages = { rows: MissionInfo[]; next: string; total: number };
const FULL = 50;

/** 去掉重复的，留最近动过的那份，最近动过的在前。 */
export function latestFirst(rows: MissionInfo[]) {
  const found = new Map<string, MissionInfo>();
  for (const m of rows) {
    const had = found.get(m.ID);
    if (!had || Date.parse(m.UpdatedAt) >= Date.parse(had.UpdatedAt)) found.set(m.ID, m);
  }
  return [...found.values()].sort((a, b) => Date.parse(b.UpdatedAt) - Date.parse(a.UpdatedAt));
}

const join = (rows: MissionInfo[], page: MissionPage, next: string): Pages => ({
  rows: latestFirst([...rows, ...(page.missions ?? [])]), next, total: page.total,
});

/** 动过的都会排到第一页，所以更新时只重读第一页，已经翻出来的不重读。整页都是没见过的，中间就可能漏了，从头再翻。 */
function renew(old: Pages | undefined, page: MissionPage): Pages {
  const had = new Map(old?.rows.map((m) => [m.ID, m.UpdatedAt]));
  const fresh = (page.missions ?? []).filter((m) => had.get(m.ID) !== m.UpdatedAt).length;
  return old && fresh < FULL ? join(old.rows, page, old.next) : join([], page, page.next);
}

/** 全部事项一页一页取。没了结的不管多早，都已经在第一页里。 */
export function useMissionPages(words = "", enabled = true) {
  const qc = useQueryClient();
  const key = ["missions", "pages", words];
  const q = useQuery({
    queryKey: key,
    queryFn: async ({ signal }) => {
      const page = await api.missionPage(words, "", signal);
      return renew(qc.getQueryData<Pages>(key), page);
    },
    enabled,
  });
  const more = useMutation({
    mutationFn: ({ words, next }: { words: string; next: string }) => api.missionPage(words, next),
    onSuccess: (page, { words, next }) =>
      qc.setQueryData<Pages>(["missions", "pages", words], (old) => (old?.next === next ? join(old.rows, page, page.next) : old)),
  });
  const { rows = [], next = "", total } = q.data ?? {};
  return {
    ...q, rows, total,
    /** 还有更早的。 */
    more: !!next,
    turning: more.isPending,
    stuck: more.isError && more.variables.words === words,
    turn: () => more.mutate({ words, next }),
  };
}
