import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useMemo } from "react";
import { useLocation } from "wouter";
import { api, type TimelineRow } from "@/api/client";
import { useAtWork } from "@/components/chat/useAtWork";
import { Needs } from "@/components/home/Need";
import { Reply, useStepsOpen } from "@/components/home/Reply";
import { Run } from "@/components/home/Run";
import { hasWords, Words } from "@/components/home/Words";
import { left } from "./left";
import { longWork } from "./longWork";
import { useLiveTurn } from "./useLiveTurn";

/** 他说的那句还在做：写到哪儿了，用到哪一步，要他批的，能停下。做完就换成回答，还在原来的位置。 */
export function DoingRow({ row, first, latest, onOwner }: {
  row: TimelineRow;
  /** 这一轮开头的那句话。 */
  first: string;
  /** 他最后说的一句，写的字和最近几步直接摊开。 */
  latest: boolean;
  /** 在等他，可是要他定的不在这条对话里。 */
  onOwner: () => void;
}) {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const thread = row.thread.id;
  const turn = row.turn ?? row.id;
  const [steps, setSteps] = useStepsOpen(turn, latest ? "some" : "");
  const { detail, readAt, wrote, tail, liveDraft, activity, held, pending, atWork, since } = useLiveTurn(thread, first);
  const whole = useMemo(() => {
    const parts = wrote.map(({ message }) => ({ id: message.ID, text: message.Content }));
    if (tail.length || liveDraft) parts.push({ id: "", text: liveDraft });
    const last = parts.pop() ?? { id: "", text: "" };
    return { ...last, before: parts, session_id: detail?.session?.ID, tool_runs: [...wrote.flatMap((w) => w.steps), ...tail] };
  }, [wrote, tail, liveDraft, detail]);
  const words = (latest || !!steps) && hasWords(whole);
  // 看着它写出来的正文继续看全文。过程是否常开由本人点选，自动预览只留到收起。
  useLayoutEffect(() => void left.opened.set(turn, latest || !!steps), [turn, latest, steps]);
  // 答完就换成时间线上的一行，读到它的全文以前先用这里写着的。
  useLayoutEffect(() => {
    if (whole.id || whole.text || whole.tool_runs.length) left.shown.set(turn, { ...whole, preview: steps === "some" && !left.steps.has(turn) });
  }, [turn, whole, steps]);
  const stop = useMutation({
    mutationFn: () => api.interruptThread(thread),
    onSettled: () => ["thread", "timeline", "progress"].forEach((key) => void qc.invalidateQueries({ queryKey: [key] })),
  });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: pending.length > 0 }).data;
  const stopNote = stop.isPending ? t`正在停止。` : detail?.stop_note;
  const { doing: step, took, still } = useAtWork({ since: since ?? row.at, steps: tail, answer: liveDraft, activity });
  const doing = longWork(whole, { since: since ?? row.at, heard: activity.heard, still, doing: step });
  const waits = pending.length > 0 || row.state === "owner";
  return (
    <>
      {words && <Reply><Words whole={whole} live={atWork} /></Reply>}
      <Run title={row.thread.title} runs={whole.tool_runs} atWork={atWork} held={held} waits={waits} stopNote={stopNote} doing={doing} took={took} since={since ?? row.at}
        open={steps} last={latest} onOpen={setSteps} onStop={() => stop.mutate()} onOpenDiff={() => navigate(`/c/${thread}`)} />
      <Needs approvals={pending} readAt={readAt} nodeName={(id) => nodes?.find((n) => n.ID === id)?.Name ?? ""} />
      {waits && !pending.length && detail && <button type="button" data-asks className="btn sm" onClick={onOwner}>{t`等你批准，点开看`}</button>}
      {stop.isError && <p role="alert" className="hm-note hm-bad">{stop.error.message}</p>}
    </>
  );
}
