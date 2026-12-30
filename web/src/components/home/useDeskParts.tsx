import { useQueries } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { api, type DraftCuts, type TimelineRow, type TimelineWhole, type ToolRunSummary } from "@/api/client";
import { compareTime, cutWords, separateRuns } from "@/components/chat/LiveExecutionTimeline";
import { RunPart } from "@/components/chat/RunPart";
import { useDeskTrace } from "./DeskControls";
import { left } from "./left";
import { useLiveTurn } from "./useLiveTurn";

/** Only the main conversation has an inline live process on the home page.
 * Its original question stays the anchor even when a later question is
 * heard mid-turn, and the live controls only appear once at the end. */
export function useDeskParts(rows: TimelineRow[], settled: Set<string>) {
  const running = rows.find((r) => r.thread.desk && r.turn && !settled.has(r.turn) && (r.state === "running" || r.state === "owner"));
  const live = useLiveTurn(running?.thread.id ?? "", running?.id ?? "");
  const show = useDeskTrace(rows.find((r) => r.thread.desk)?.thread.id ?? "");
  const before = new Map<string, ReactNode[]>();
  const split = new Map<string, string>();
  const first = new Map<string, number>();
  rows.forEach((r, i) => {
    if (r.turn && !first.has(r.turn)) first.set(r.turn, i);
  });
  // Keep the common case lazy. Only fetch a finished process for which
  // another line intervenes between the question and its result.
  const crossed = rows.filter((r, i) => r.thread.desk && r.turn && (r.kind === "answer" || r.kind === "failed") &&
    i > (first.get(r.turn) ?? i) + 1);
  const history = useQueries({ queries: crossed.map((row) => {
    const id = row.wrote ?? row.id;
    return { queryKey: ["timelineRow", id], queryFn: ({ signal }: { signal: AbortSignal }) => api.timelineRow(id, signal), staleTime: 60_000 };
  }) });

  function put(turn: string, end: number, steps: ToolRunSummary[], wrote: TimelineWhole["before"], session: string, cuts: DraftCuts | undefined, draftId: string, text: string, draftAt?: string) {
    const start = first.get(turn)!;
    const markers = rows.slice(start + 1, end);
    const cut = cutWords(cuts, markers.map((m) => m.id));
    const draft = cut.remaining(draftId, text);
    const words = wrote?.map((w) => ({ ...w, text: cut.remaining(w.id, w.text) }));
    const { before: parts, tail } = separateRuns(steps.map(cut.step), markers);
    const draftEnd = draft === text && draftAt && draft && markers.find((m) => compareTime(draftAt, m.at) < 0);
    for (let i = 0; i < markers.length; i++) {
      const marker = markers[i]!;
      const chunk = parts.get(marker.id) ?? [];
      const answers = (words ?? []).filter((a) => a.at && compareTime(a.at, marker.at) < 0 && (i === 0 || compareTime(a.at, markers[i - 1]?.at) >= 0));
      const text = [...answers.map((a) => a.text), cut.before.get(marker.id) ?? (draftEnd === marker ? draft : "")].filter(Boolean).join("\n\n");
      if (!chunk.length && !text) continue;
      const nodes = before.get(marker.id) ?? [];
      nodes.push(<RunPart key={turn + marker.id} turn={turn} steps={chunk} text={text} session={session}
        source={i ? rows[start]?.text : undefined} onOpenDiff={() => show?.("")} />);
      before.set(marker.id, nodes);
    }
    return { tail, draft: draftEnd ? "" : draft ?? "", last: markers.at(-1) };
  }

  crossed.forEach((row, index) => {
    const whole = history[index]?.data ?? left.shown.get(row.turn!);
    if (!whole) return;
    const result = put(row.turn!, rows.indexOf(row) + 1, whole.tool_runs ?? [], whole.before, whole.session_id ?? "", whole.cuts, whole.id, whole.text);
    split.set(row.id, result.draft);
  });

  if (!running || !running.turn) return { before, split };
  const turn = running.turn;
  const all = [...live.wrote.flatMap((w) => w.steps), ...live.tail];
  const wrote = live.wrote.map(({ message }) => ({ id: message.ID, text: message.Content, at: message.CreatedAt }));
  const { tail, draft, last } = put(turn, rows.length, all, wrote, live.detail?.session?.ID ?? "", live.detail?.cuts, live.draftId, live.liveDraft, live.draftAt);
  const remaining = live.wrote.filter(({ message }) => !last || compareTime(message.CreatedAt, last.at) >= 0)
    .map(({ message, steps }) => ({ message, steps: tail.filter((s) => steps.some((w) => w.id === s.id)) }));
  return { before, split, running, live, rest: { wrote: remaining, tail: tail.filter((s) => live.tail.some((w) => w.id === s.id)), liveDraft: draft } };
}
