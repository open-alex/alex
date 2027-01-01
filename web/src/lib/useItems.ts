import { t } from "@lingui/core/macro";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useMemo, useRef, useState } from "react";
import { api, type ResultAsk } from "@/api/client";
import { find, gather, type Item } from "./items";
import { useMissionPages } from "./useMissionPages";
import { useSettled } from "./useSettled";
import { missionDisplay, useWorkStatus } from "./workStatus";

const STEP = 40;
/** What was there stays when more of the same cannot be read. */
function useResults(ask: ResultAsk, enabled = true) {
  const read = useQuery({ queryKey: ["results", ask], queryFn: () => api.results(ask), enabled, placeholderData: keepPreviousData }), had = useRef<{ q?: string; data: typeof read.data }>(undefined);
  if (read.data && !read.isPlaceholderData) had.current = { q: ask.q, data: read.data };
  return { ...read, data: read.data ?? (read.isError && had.current?.q === ask.q ? had.current?.data : undefined) };
}

/** Every item, read from the three places that know about them. Each answers for itself: what one of them cannot say is
 *  missing until it can, and the rest is shown. `id` is one that has to be there however old it is. */
export function useItems(words: string, id?: string) {
  const [most, setMost] = useState(STEP);
  const said = words.trim().replace(/^#/, ""), sought = useSettled(said);
  const progress = useWorkStatus();
  const results = useResults({ q: "", limit: String(most) }), now = useQuery({ queryKey: ["progress", "results"], queryFn: () => api.results({ for: "progress" }) });
  const missions = useMissionPages();
  const found = { results: useResults({ q: sought, limit: String(most) }, !!sought), missions: useMissionPages(sought, !!sought) };
  const data = progress.data, total = results.data?.groups.reduce((n, g) => n + g.count, 0) ?? 0;

  const sources = useMemo(() => {
    // What ended before the oldest result that was read may have made one that is still to come, and would stand here under another name until then.
    const since = !sought && total > (results.data?.results.length ?? 0) ? Math.min(...results.data!.results.map((r) => Date.parse(r.changed_at || r.at))) : 0;
    const live = new Set([...data?.owner ?? [], ...data?.doing ?? [], ...data?.waiting ?? []].map((it) => it.thread_id));
    const recent = (now.data?.results ?? []).filter((r) => data?.desk || !since || r.state !== "done" || r.mission_id || live.has(r.thread_id) || Date.parse(r.changed_at || r.at) >= since);
    const seen = new Map([...recent, ...found.results.data?.results ?? [], ...results.data?.results ?? []].map((r) => [r.id, r]));
    const goals = new Map([...found.missions.rows, ...missions.rows].map((m) => [m.ID, m]));
    const noted = new Set(data?.home?.map((m) => (m.remainder || m.classified) && m.id));
    const read = data && !data.desk && since ? { ...data, done: data.done.filter((it) => it.mission_id || noted.has(it.matter) || Date.parse(it.since) >= since) } : data;
    return { progress: read, results: [...seen.values()], missions: [...goals.values()], missionTitle: (m: Parameters<typeof missionDisplay>[0]) => missionDisplay(m, data).title };
  }, [data, sought, total, now.data, results.data, found.results.data, missions.rows, found.missions.rows]);
  const listed = useMemo(() => gather(sources), [sources]);

  // A link may lead to something that is not among the latest. Then it is read by its number.
  const ready = ![progress, results, missions].some((q) => q.isLoading), known = find(listed, id);
  const alone = useQuery({
    queryKey: ["item", id], enabled: !!id && ready && !known, retry: false,
    queryFn: async () => id!.startsWith("mis_") ? { mission: (await api.missionDetail(id!)).mission } : id!.startsWith("thr_") ? { thread: (await api.threadDetail(id!)).thread } : { result: await api.result(id!) },
  });
  const items = useMemo((): Item[] => {
    const { mission, result, thread } = known ? {} : alone.data as { mission?: Item["mission"]; result?: Item["results"][number]; thread?: { ID: string; Title: string; Status: string; UpdatedAt: string } } ?? {};
    if (mission || result) return gather({ ...sources, missions: mission ? [...sources.missions, mission] : sources.missions, results: result ? [...sources.results, result] : sources.results });
    // What broke off is not done because nobody waits for it.
    const broke = !!thread && ["failed", "paused_quota", "interrupted", "outcome_unknown"].includes(thread.Status);
    return thread ? [...listed, { id: thread.ID, ids: [thread.ID], title: thread.Title, state: broke ? "off" : "done", unsaid: !broke || undefined, apart: broke || undefined, broke: broke ? { thread_id: thread.ID, title: thread.Title, detail: thread.Status === "interrupted" ? t`你停止了上一轮，还没有安排下一步。` : t`上一轮没做完，还没有安排下一步。`, phase: "failed", since: thread.UpdatedAt } : undefined, at: thread.UpdatedAt, thread: thread.ID, results: [], ops: [] }] : listed;
  }, [alone.data, known, listed, sources]);

  // Until the words are asked for, what was read for other words, or for none, says nothing about them.
  const hit = useMemo(() => new Set(!sought || sought !== said ? [] : [...!found.results.isPlaceholderData ? found.results.data?.results.map((r) => r.id) ?? [] : [], ...found.missions.rows.map((m) => m.ID)]), [said, sought, found.results.data, found.results.isPlaceholderData, found.missions.rows]);
  const from = sought ? found : { results, missions }, whole = from.results.data?.groups.reduce((n, g) => n + g.count, 0) ?? 0, had = from.results.data?.results.length ?? 0;
  const moreResults = whole > had, asked = sought !== said || (!!sought && (found.results.isFetching && found.results.isPlaceholderData || found.results.isLoading || found.missions.isLoading));
  return {
    items, data, progress, ready,
    readAt: progress.dataUpdatedAt,
    /** What could not be read at all. */
    lost: [progress, results, missions].filter((q) => q.data === undefined && !q.isLoading),
    /** The Hub found it by words that are not in the list. */
    hit: (it: Item) => it.ids.some((one) => hit.has(one)),
    searching: asked,
    /** The search itself could not be made. What matches in what is here is still shown. */
    unsought: !!sought && !asked && (found.results.isError || found.missions.isError) ? [found.results, found.missions].filter((q) => q.isError) : [],
    one: { loading: !!id && !known && (!ready || alone.isLoading), gone: alone.isError, again: () => void alone.refetch() },
    older: {
      more: moreResults || from.missions.more,
      // A word that is still being typed hides most of the list. That is no reason to read on in all of it.
      turning: sought !== said || from.results.isFetching && from.results.isPlaceholderData || from.missions.turning,
      stuck: from.missions.stuck || from.results.isError,
      seen: had + from.missions.rows.length,
      turn: () => {
        if (from.results.isError) void from.results.refetch();
        else if (moreResults) setMost((n) => n + STEP);
        if (from.missions.more) from.missions.turn();
      },
    },
    /** How many there are of each, as far back as anything is kept. */
    kept: { results: total, missions: missions.total },
    refetch: () => Promise.all([progress.refetch(), results.refetch(), now.refetch(), missions.refetch()]),
    refreshing: progress.isFetching,
  };
}
export type Items = ReturnType<typeof useItems>;
