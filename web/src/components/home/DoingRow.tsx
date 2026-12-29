import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useMemo } from "react";
import { api, type TimelineRow, type TimelineWhole } from "@/api/client";
import { turnParts } from "@/components/chat/LiveExecutionTimeline";
import { useAtWork } from "@/components/chat/useAtWork";
import { Needs } from "@/components/home/Need";
import { Reply } from "@/components/home/Reply";
import { TaskCard } from "@/components/home/TaskCard";
import { Words } from "@/components/home/Words";
import { left } from "./left";
import { longWork } from "./longWork";
import { useLiveTurn } from "./useLiveTurn";

/** 动手前的一两句开场白不算回答。写成了几段还没用过工具，才是在当场答他。 */
const OPENING = 120;
const answering = (text: string) => text.trim().length > OPENING || /\S\n\s*\n\s*\S/.test(text);

/** 它最近写的一句，去掉排版记号。表格和代码念不成一句，不拿来写。 */
function lastWords({ before = [], tool_runs, text }: Pick<TimelineWhole, "before" | "tool_runs" | "text">) {
  const { groups, final } = turnParts(tool_runs ?? [], text, true);
  const wrote = [...before.map((part) => part.text), ...groups.map((g) => g.text), final].filter((it) => it?.trim()).at(-1) ?? "";
  const line = wrote.split("\n").map((it) => it.trim()).filter((it) => it && !/^(\||```|~~~|[-*_=]{3,}$)/.test(it)).at(-1) ?? "";
  return line.replace(/^(#{1,6}|[-*+>]|\d+[.)])\s+/, "").replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1").replace(/\*\*|__|`/g, "");
}

/** 他说的那句还在做：一张卡写到哪了，要他批的排在下面。当场答他的，字还是一边写一边看得到。做完就换成回答，还在原来的位置。 */
export function DoingRow({ row, first, onOwner }: {
  row: TimelineRow;
  /** 这一轮开头的那句话。 */
  first: string;
  /** 在等他，可是要他定的不在这条对话里。 */
  onOwner: () => void;
}) {
  const qc = useQueryClient();
  const thread = row.thread.id;
  const turn = row.turn ?? row.id;
  const { detail, readAt, wrote, tail, liveDraft, activity, held, pending, atWork, since } = useLiveTurn(thread, first);
  const whole = useMemo(() => {
    const parts = wrote.map(({ message }) => ({ id: message.ID, text: message.Content }));
    if (tail.length || liveDraft) parts.push({ id: "", text: liveDraft });
    const last = parts.pop() ?? { id: "", text: "" };
    return { ...last, before: parts, session_id: detail?.session?.ID, tool_runs: [...wrote.flatMap((w) => w.steps), ...tail] };
  }, [wrote, tail, liveDraft, detail]);
  const steps = whole.tool_runs.filter((s) => s.kind !== "thinking").length;
  const direct = !steps && answering([...whole.before.map((part) => part.text), whole.text].join("\n\n"));
  // 看着它写完的回答不收起来，换过去之前先用这里写着的。
  useLayoutEffect(() => {
    if (!direct) return void left.opened.delete(turn);
    left.opened.set(turn, true);
    left.shown.set(turn, whole);
  }, [turn, whole, direct]);
  const stop = useMutation({
    mutationFn: () => api.interruptThread(thread),
    onSettled: () => ["thread", "timeline", "progress"].forEach((key) => void qc.invalidateQueries({ queryKey: [key] })),
  });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: pending.length > 0 }).data;
  const stopNote = stop.isPending ? t`正在停止。` : detail?.stop_note;
  const { doing: step, took, still } = useAtWork({ since: since ?? row.at, steps: tail, answer: liveDraft, activity });
  const doing = longWork(whole, { since: since ?? row.at, heard: activity.heard, still, doing: step });
  const waits = pending.length > 0 || row.state === "owner";
  const now = stopNote || (waits ? t`等你批准` : held || (atWork ? (!still && !direct && lastWords(whole)) || doing : lastWords(whole) || t`做完了`));
  return (
    <>
      {direct && <Reply><Words whole={whole} live={atWork} /></Reply>}
      {(atWork || steps > 0) && (
        <TaskCard thread={thread} title={row.thread.title} now={now} steps={steps} state={waits ? "wait" : held ? "held" : atWork ? "run" : "done"}
          since={atWork && !held && took ? since ?? row.at : undefined} stopping={!!stopNote} onStop={atWork ? () => stop.mutate() : undefined} />
      )}
      <Needs approvals={pending} readAt={readAt} nodeName={(id) => nodes?.find((n) => n.ID === id)?.Name ?? ""} />
      {waits && !pending.length && detail && <button type="button" data-asks className="btn sm" onClick={onOwner}>{t`等你批准，点开看`}</button>}
      {stop.isError && <p role="alert" className="hm-note hm-bad">{stop.error.message}</p>}
    </>
  );
}
