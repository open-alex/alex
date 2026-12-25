import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useMemo } from "react";
import { useLocation } from "wouter";
import { api, type TimelineRow } from "@/api/client";
import { useAtWork } from "@/components/chat/StillAtWork";
import { Clock } from "@/components/home/Clock";
import { Needs } from "@/components/home/Need";
import { Reply, useStepsOpen } from "@/components/home/Reply";
import { Steps } from "@/components/home/Steps";
import { hasWords, Words } from "@/components/home/Words";
import { Fold, Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { left } from "./left";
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
  // 摊开着的，回答来了也摊开着；收起来的也照样收着。
  useLayoutEffect(() => void left.opened.set(turn, latest || !!steps), [turn, latest, steps]);
  useLayoutEffect(() => void left.steps.set(turn, steps), [turn, steps]);
  // 答完就换成时间线上的一行，读到它的全文以前先用这里写着的。
  useLayoutEffect(() => {
    if (whole.id || whole.text || whole.tool_runs.length) left.shown.set(turn, whole);
  }, [turn, whole]);
  const stop = useMutation({
    mutationFn: () => api.interruptThread(thread),
    onSettled: () => ["thread", "timeline", "progress"].forEach((key) => void qc.invalidateQueries({ queryKey: [key] })),
  });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: pending.length > 0 }).data;
  const stopNote = stop.isPending ? t`正在停止。` : detail?.stop_note;
  const { doing, took } = useAtWork({ since: since ?? row.at, steps: tail, answer: liveDraft, activity });
  const waits = pending.length > 0 || row.state === "owner";
  const open = !!steps;
  return (
    <>
      {words && <Reply><Words whole={whole} live={atWork} /></Reply>}
      {/* 刚写完、时间线还没换成回答的那一会儿，过程不先没掉再回来。 */}
      {(atWork || whole.tool_runs.length > 0) && (
        <div className="m tight turn-group" data-open={open} data-active={atWork}>
          <div className="hm-runhead">
            <button type="button" className="act-line work-head" data-below aria-expanded={open} aria-label={open ? t`收起过程` : t`过程`} onClick={() => setSteps(open ? "" : latest ? "some" : "all")}>
              <span className="act-ico">{waits ? <Icon name="shield" className="" /> : held ? <Icon name="hourglass" className="" /> : atWork ? <Spin /> : <Icon name="check" className="" />}</span>
              <span className="work-dur">{row.thread.title}</span>
              <span className="work-digest ell" role={stopNote || waits || held ? "status" : undefined} data-live-activity-header={stopNote || waits || held ? undefined : ""} data-now>
                {stopNote || (waits ? t`等你批准` : held || (atWork && doing))}
              </span>
              <span className="act-trail">{atWork && !held && took && <Clock since={since ?? row.at} className="hm-clock num" />}<Icon name="chev" className="xs chv" /></span>
            </button>
            {atWork && <button type="button" className="btn xs ghost hm-stop" disabled={!!stopNote} onClick={() => stop.mutate()}><Icon name="stop" className="xs" /><span>{t`停下`}</span></button>}
          </div>
          <Fold open={open && whole.tool_runs.length > 0} part="run">
            <Steps steps={whole.tool_runs} active={atWork} live={steps === "some"} onAll={() => setSteps("all")} onOpenDiff={() => navigate(`/c/${thread}`)} />
          </Fold>
        </div>
      )}
      <Needs approvals={pending} readAt={readAt} nodeName={(id) => nodes?.find((n) => n.ID === id)?.Name ?? ""} />
      {waits && !pending.length && detail && <button type="button" data-asks className="btn sm" onClick={onOwner}>{t`等你批准，点开看`}</button>}
      {stop.isError && <p role="alert" className="hm-note hm-bad">{stop.error.message}</p>}
    </>
  );
}
