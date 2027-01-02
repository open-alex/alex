import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useCallback, useLayoutEffect, useMemo } from "react";
import { useLocation } from "wouter";
import { useTurnDelay } from "@/lib/workStatus";
import { RunPart } from "@/components/chat/RunPart";
import { api, type TimelineRow } from "@/api/client";
import { Answer, Who } from "@/components/chat/Answer";
import { WrittenAt } from "@/components/chat/DeviceFile";
import { Doing, RunsWith } from "@/components/chat/Talk";
import { everything, useLive, wordsFrom } from "@/lib/liveTail";
import { useAtWork } from "@/components/chat/useAtWork";
import { Needs } from "@/components/home/Need";
import { Reply } from "@/components/home/Reply";
import { TaskCard } from "@/components/home/TaskCard";
import { Words } from "@/components/home/Words";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { useDeskTrace } from "./DeskControls";
import { left } from "./left";
import { lastSaid, longWork } from "./longWork";
import { useLiveTurn } from "./useLiveTurn";
import { Button } from "@/components/kit/button";

/** 动手前的一两句开场白不算回答。写成了几段还没用过工具，才是在当场答他。 */
const OPENING = 120;
const seen = new Set<string>();
const answering = (text: string) => text.trim().length > OPENING || /\S\n\s*\n\s*\S/.test(text);

/** 主会话正在做的这一轮和对话页一样摊开。别的对话：他说的那句还在做，一张卡写到哪了，要他批的排在下面。当场答他的，字还是一边写一边看得到。做完就换成回答，还在原来的位置。 */
export function DoingRow({ row, first, onOwner }: {
  row: TimelineRow;
  /** 这一轮开头的那句话。 */
  first: string;
  /** 在等他，可是要他定的不在这条对话里。 */
  onOwner: () => void;
}) {
  return <DoingTurn row={row} onOwner={onOwner} live={useLiveTurn(row.thread.id, first)} />;
}

type Live = ReturnType<typeof useLiveTurn>;
export function DoingTurn({ row, onOwner, live, rest = live }: {
  row: TimelineRow; onOwner: () => void; live: Live; rest?: Pick<Live, "wrote" | "tail"> & { from?: number };
}) {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const thread = row.thread.id;
  const turn = row.turn ?? row.id;
  const { detail, readAt, wrote, tail, pending, atWork, since } = live;
  const { liveDraft, draftId, draftAt, activity } = useLive(live.stream, everything);
  const held = useTurnDelay(thread, atWork) || live.held;
  /** 总台页就是主会话，这里是看它正在做什么的地方。 */
  const trace = useDeskTrace(thread);
  const main = !row.desk_work && (!!trace || left.spread.has(turn));
  const whole = useMemo(() => {
    const parts = wrote.map(({ message }) => ({ id: message.ID, text: message.Content, at: message.CreatedAt }));
    if (tail.length || liveDraft) parts.push({ id: draftId, text: liveDraft, at: draftAt ?? "" });
    const last = parts.pop() ?? { id: "", text: "" };
    return { ...last, cuts: detail?.cuts, before: parts, session_id: detail?.session?.ID, tool_runs: [...wrote.flatMap((w) => w.steps), ...tail] };
  }, [wrote, tail, liveDraft, detail, draftAt, draftId]);
  const steps = whole.tool_runs.filter((s) => s.kind !== "thinking").length;
  const direct = !row.desk_work && !steps && answering([...whole.before.map((part) => part.text), whole.text].join("\n\n"));
  // 看着它写完的回答不收起来，换过去之前先用这里写着的。
  useLayoutEffect(() => {
    if (main) left.spread.add(turn);
    if (!direct && !main) return void left.opened.delete(turn);
    left.opened.set(turn, true);
    left.shown.set(turn, whole);
  }, [turn, whole, direct, main]);
  const stop = useMutation({
    mutationFn: () => api.interruptThread(thread),
    onSettled: () => ["thread", "timeline", "progress"].forEach((key) => void qc.invalidateQueries({ queryKey: [key] })),
  });
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: main || pending.length > 0 }).data;
  const stopNote = stop.isPending ? t`正在停止。` : detail?.stop_note;
  const { doing: step, took, still } = useAtWork({ since: since ?? row.at, steps: tail, answer: liveDraft, activity });
  const doing = longWork(whole, { since: since ?? row.at, heard: activity.heard, still, doing: (!still && !direct && lastSaid(whole)) || step });
  const waits = pending.length > 0 || row.state === "owner";
  const now = stopNote || (waits ? t`等你批准` : held || (atWork ? doing : lastSaid(whole) || t`做完了`));
  const session = detail?.session;
  // 每多写几个字这里都要画一次。交给过程的这两样不换新的，做完的那几步才不跟着重画。
  const source = useMemo(() => session?.Harness ? <div className="ax-trace-source"><Who harness={session.Harness} label={harnessDisplayName(session.Harness)} /><RunsWith session={session} nodes={nodes ?? []} /></div> : undefined, [session, nodes]);
  const openDiff = useCallback(() => trace ? trace("") : navigate(`/c/${thread}`), [trace, navigate, thread]);
  return (
    <>
      {main ? <>
        {!row.checking && rest.wrote.map(({ message, steps }) => (
          <WrittenAt key={message.ID} value={message.CreatedAt}>
            <Answer id={message.ID} ended={message.CreatedAt} text={message.Content} steps={steps} active={atWork} going session={message.SessionID} onOpenDiff={openDiff} />
          </WrittenAt>
        ))}
        <Doing turn={turn} watched={seen} session={session?.ID ?? ""} since={since ?? row.at} steps={rest.tail} live={live.stream} from={rest.from} hush={row.checking} atWork={atWork} held={held} asking={waits} stopNote={stopNote}
          source={source}
          onStop={atWork ? () => stop.mutate() : undefined} onOpenDiff={openDiff} />
      </> : <>
        {rest !== live ? <RunPart turn={turn} steps={rest.tail} text={wordsFrom(rest.from, liveDraft)} session={session?.ID ?? ""} onOpenDiff={openDiff} />
          : direct && <Reply><Words whole={whole} live={atWork} /></Reply>}
        {(atWork || steps > 0) && (
          <TaskCard thread={thread} title={row.thread.title} now={rest !== live && !stopNote && !waits && !held ? step : now} steps={steps} state={waits ? "wait" : held ? "held" : atWork ? "run" : "done"}
            since={atWork && !held && took ? since ?? row.at : undefined} stopping={!!stopNote} onStop={atWork ? () => stop.mutate() : undefined} />
        )}
      </>}
      <Needs approvals={pending} readAt={readAt} nodeName={(id) => nodes?.find((n) => n.ID === id)?.Name ?? ""} />
      {waits && !pending.length && detail && <Button data-asks onClick={onOwner}>{t`等你批准，点开看`}</Button>}
      {stop.isError && <p role="alert" className="hm-note hm-bad">{stop.error.message}</p>}
    </>
  );
}
