import { useQueries } from "@tanstack/react-query";
import { useLocation } from "wouter";
import type { ReactNode } from "react";
import { api, type DraftCuts, type TimelineRow, type TimelineWhole, type ToolRunSummary } from "@/api/client";
import { JUST_SAID, useDraftPlace } from "@/lib/liveTail";
import { compareTime } from "@/lib/compareTime";
import { cutWords, separateRuns, turnParts } from "@/components/chat/LiveExecutionTimeline";
import { RunPart } from "@/components/chat/RunPart";
import { useDeskTrace } from "./DeskControls";
import { left } from "./left";
import { useLiveTurn } from "./useLiveTurn";

/** The original question stays the anchor even when a later question is
 * heard mid-turn, and the live controls only appear once at the end. */
export function useDeskParts(rows: TimelineRow[], settled: Set<string>, /** He has just said something more to this conversation. */ more?: string) {
  const [, navigate] = useLocation();
  const active = (r: TimelineRow) => !r.desk_work && r.turn && !settled.has(r.turn) && (r.state === "running" || r.state === "owner");
  // Without the desk the home page has compact task cards. Keep those
  // controls mounted, but split an interrupted conversation's public work.
  const crosses = (r: TimelineRow, start: number, end: number) =>
    rows.slice(start + 1, end).some((m) => m.kind === "said" && m.thread.id === r.thread.id);
  const running = rows.find((r) => r.thread.desk && active(r)) ??
    rows.find((r, i) => active(r) && crosses(r, i, rows.length));
  const live = useLiveTurn(running?.thread.id ?? "", running?.id ?? "");
  const first = new Map<string, number>();
  rows.forEach((r, i) => {
    if (r.turn && !first.has(r.turn)) first.set(r.turn, i);
  });
  const cutsIn = !!running?.turn && running.kind !== "news" && running.thread.id === more;
  const draft = useDraftPlace(live.stream, live.detail?.cuts, running?.turn ? [...rows.slice(first.get(running.turn)! + 1), ...(cutsIn ? [JUST_SAID] : [])] : []);
  const show = useDeskTrace(rows.find((r) => r.thread.desk)?.thread.id ?? "");
  const before = new Map<string, ReactNode[]>();
  const split = new Map<string, string>();
  // Keep the common case lazy. Only fetch a finished process for which
  // another line intervenes between the question and its result.
  const crossed = rows.filter((r, i) => {
    if (r.desk_work || !r.turn || (r.kind !== "answer" && r.kind !== "failed")) return false;
    const start = first.get(r.turn) ?? i;
    return i > start + 1 && (r.thread.desk || crosses(r, start, i));
  });
  const history = useQueries({ queries: crossed.map((row) => {
    const id = row.wrote ?? row.id;
    return { queryKey: ["timelineRow", id], queryFn: ({ signal }: { signal: AbortSignal }) => api.timelineRow(id, signal), staleTime: 60_000 };
  }) });

  function put(turn: string, end: number, steps: ToolRunSummary[], wrote: TimelineWhole["before"], session: string, cuts: DraftCuts | undefined, draftId: string, text: string, above?: string) {
    const start = first.get(turn)!;
    const markers: { id: string; at: string }[] = rows.slice(start + 1, end);
    if (above !== undefined && cutsIn) markers.push(JUST_SAID);
    const cut = cutWords(cuts, markers.map((m) => m.id));
    const rest = cut.remaining(draftId, text);
    const words = wrote?.map((w) => ({ ...w, text: cut.remaining(w.id, w.text) }));
    const { before: parts, tail } = separateRuns(steps.map(cut.step), markers);
    for (let i = 0; i < markers.length; i++) {
      const marker = markers[i]!;
      const chunk = parts.get(marker.id) ?? [];
      const answers = (words ?? []).filter((a) => a.at && compareTime(a.at, marker.at) < 0 && (i === 0 || compareTime(a.at, markers[i - 1]?.at) >= 0));
      const text = [...answers.map((a) => a.text), cut.before.get(marker.id)].filter(Boolean).join("\n\n");
      if (!chunk.length && !text && above !== marker.id) continue;
      const nodes = before.get(marker.id) ?? [];
      nodes.push(<RunPart key={turn + marker.id} turn={turn} boundary={marker.id} steps={chunk} text={text} live={above === marker.id ? live.stream : undefined} from={draft.noted} session={session}
        source={i ? rows[start]?.text : undefined} onOpenDiff={() => show && rows[start]?.thread.desk ? show("") : navigate(`/c/${rows[start]!.thread.id}`)} />);
      before.set(marker.id, nodes);
    }
    return { tail, draft: rest, last: markers.at(-1), left: new Map(words?.map((w) => [w.id, w.text])) };
  }

  crossed.forEach((row, index) => {
    const whole = history[index]?.data ?? left.shown.get(row.turn!);
    if (!whole) return;
    const result = put(row.turn!, rows.indexOf(row) + 1, whole.tool_runs ?? [], whole.before, whole.session_id ?? "", whole.cuts, whole.id, turnParts(whole.tool_runs ?? [], whole.text, false).final);
    split.set(row.id, result.draft);
  });

  if (!running || !running.turn) return { before, split };
  const turn = running.turn;
  const all = [...live.wrote.flatMap((w) => w.steps), ...live.tail];
  const wrote = live.wrote.map(({ message }) => ({ id: message.ID, text: message.Content, at: message.CreatedAt }));
  const { tail, last, left: after } = put(turn, rows.length, all, wrote, live.detail?.session?.ID ?? "", live.detail?.cuts, draft.id, draft.before, draft.above ?? "");
  const remaining = live.wrote.filter(({ message }) => !last || compareTime(message.CreatedAt, last.at) >= 0)
    .map(({ message, steps }) => ({ message: { ...message, Content: after.get(message.ID) ?? message.Content }, steps: tail.filter((s) => steps.some((w) => w.id === s.id)) }));
  return { before, split, running, live, cutsIn, rest: { wrote: remaining, tail: tail.filter((s) => live.tail.some((w) => w.id === s.id)), from: draft.from } };
}
