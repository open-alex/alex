import { t } from "@lingui/core/macro";
import { WaitReceipt } from "@/components/WaitContext";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { memo, useEffect, useLayoutEffect, useState } from "react";
import { Link, useLocation } from "wouter";
import { api, type TimelineRow } from "@/api/client";
import { useSeen } from "@/components/chat/useSeen";
import { TurnOf, WrittenAt } from "@/components/chat/DeviceFile";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Files } from "@/components/home/Bubble";
import { Failed } from "@/components/home/Failed";
import { NoNeed } from "@/components/home/NoNeed";
import { Changed, lasted, Ran } from "@/components/home/Ran";
import { Asked, Reply, Trig, useShownSteps, useStepsOpen } from "@/components/home/Reply";
import { Steps } from "@/components/home/Steps";
import { Ways } from "@/components/home/Ways";
import { Words } from "@/components/home/Words";
import { Fold, Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { TopicAdvice } from "@/components/topics/TopicAdvice";
import { TopicTool } from "@/components/topics/TopicMenu";
import { TopicName } from "@/components/topics/TopicName";
import type { Quoted } from "@/lib/choice";
import { reducedMotion } from "@/lib/motion";
import { left } from "./left";
import { hourOf } from "./SaidRow";
import { useWhole } from "./useTimeline";

interface Props {
  row: TimelineRow;
  /** 上面紧挨着的就是它答的那一句，不用再说一遍答的是哪句。 */
  follows: boolean;
  /** 刚才一直看着它写出来，写完不收起。 */
  watched: boolean;
  onAsked: (id: string) => boolean;
  onGoOn: (thread: string) => void;
  onQuote: (it: Quoted) => void;
}

/** 摊开没有，记着，点进对话再回来还是这样。 */
function useOpened(turn: string, watched = false) {
  const [open, setOpen] = useState(watched);
  useEffect(() => {
    if (open || left.opened.has(turn)) left.opened.set(turn, open);
  }, [turn, open]);
  return [open, () => setOpen(!open)] as const;
}

// 正在做的一行换成回答时，先按原来的范围画一帧，再让 Fold 收完。
// 已经点选过的过程、没做完的事都保持原样。
function useClosingPreview(fromLive: boolean) {
  const [closing, setClosing] = useState(() => fromLive && !reducedMotion());
  useLayoutEffect(() => {
    if (!closing) return;
    let frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(() => setClosing(false));
    });
    return () => cancelAnimationFrame(frame);
  }, [closing]);
  return closing;
}

/** 引用它时交哪个编号。只在时间线上有的、断的时候一个字都没写的，不能引用。 */
const quotable = (row: TimelineRow) => (row.kind === "failed" ? row.wrote : row.id.endsWith(":end") ? undefined : row.id);

/** 一轮的结果、回执，和 Alex 自己来说的。 */
export const AnswerRow = memo(function AnswerRow({ row, follows, watched, onAsked, onGoOn, onQuote }: Props) {
  const [, navigate] = useLocation();
  const { kind, thread } = row;
  useSeen(thread.id, false, 0, row.unread_reply ? row.id : undefined);
  const failed = kind === "failed", told = kind === "news" || kind === "receipt";
  const turn = row.turn ?? row.id;
  const [open, toggle] = useOpened(turn, watched);
  const live = left.shown.get(turn);
  const preview = !!live?.preview && !left.steps.has(turn);
  // 被拦下、未获批准或没做完的步骤仍然露出来。
  const complete = kind === "answer" && !row.half && !!live?.tool_runs?.every(step => step.kind === "thinking" || step.status === "ok");
  const [steps, setSteps] = useStepsOpen(turn, preview && !complete ? "some" : "");
  const closing = useClosingPreview(preview && complete && !!row.steps);
  const visibleSteps = useShownSteps(steps);
  const whole = useWhole(failed ? row.wrote ?? row.id : row.id, open || !!steps);
  useLayoutEffect(() => void (whole.data && left.shown.set(turn, whole.data)), [turn, whole.data]);
  const shown = whole.data ?? left.shown.get(turn);
  const full = open && (!failed || row.wrote) ? shown : undefined; // 断之前一个字都没写的，没有全文可摊
  const reading = (open || !!steps) && whole.isLoading && !shown;
  // 没做完的，断之前写的要点开才看得到。
  const more = failed ? !!row.wrote : !!row.more;
  const hasTrace = !!row.steps || !!row.has_summary;
  const traceLabel = !row.steps ? t`思考摘要` : row.took_ms && !row.has_summary ? t`过程 ${lasted(row.took_ms)}` : t`过程 ${row.steps} 步`;
  const at = hourOf(row.at), quoted = quotable(row);
  return (
    <Reply
      at={at}
      alone={!full && !row.text}
      copy={!row.more || whole.data ? (whole.data?.text ?? row.text) : undefined}
      onQuote={quoted ? () => onQuote({ id: quoted, who: thread.title, text: row.text.slice(0, 80), thread }) : undefined}
      of={full ? "full" : "short"}
      tools={<TopicTool thread={thread} />}
      over={told ? (
        <div className="companion-msg-overline hm-over">
          <Trig news={kind === "news"} />
          <button type="button" className="hm-to hm-soft" title={t`打开《${thread.title}》`} onClick={() => navigate(`/c/${thread.id}?reply=${encodeURIComponent(row.id)}`)}><span className="ell">{thread.title}</span></button>
          <TopicName of={thread} />
        </div>
      ) : !follows && <Asked row={row} onAsked={onAsked} />}
      below={
        <>
          <Files files={row.attachments} />
          {row.topic_advice && <TopicAdvice thread={thread.id} advice={row.topic_advice} />}
          {failed && <Failure row={row} onGoOn={onGoOn} />}
          {row.choice && <Ways of={row.choice} />}
          {(more || hasTrace || row.half || !!row.files?.length) && (
            <div className="hm-foot">
              {more && (
                <button type="button" className="companion-msg-foot-btn is-trace" data-f="full" aria-expanded={open} onClick={toggle}>
                  {open && reading ? <Spin /> : <Icon name="down" className="xs" />}<span>{open ? t`收起` : failed ? t`看断之前写的` : t`看全文`}</span>
                </button>
              )}
              {hasTrace && (
                <button type="button" className="companion-msg-foot-btn" data-f="proc" aria-expanded={!!steps} onClick={() => setSteps(steps ? "" : "all")}>
                  {traceLabel}{steps && reading ? <Spin /> : <Icon name="chev" className="xs" />}
                </button>
              )}
              {row.files && <Changed files={row.files} onOpen={() => navigate(`/c/${thread.id}?reply=${encodeURIComponent(row.id)}`)} />}
              {row.half && <span data-unfinished className="hm-sub">{t`停在半截`}</span>}
            </div>
          )}
          {whole.isError && !whole.data && (open || !!steps) && <p role="alert" className="hm-note">{t`没读到`} <button type="button" className="btn xs" onClick={() => void whole.refetch()}>{t`重试`}</button></p>}
          {hasTrace && (
            <Fold open={(!!steps || closing) && !!shown} part="proc" className={visibleSteps ? "hm-proc" : "hm-run"}>
              <Steps steps={shown?.tool_runs ?? []} thoughts={!!visibleSteps && row.has_summary} active={false} live={visibleSteps !== "all"} notes={!!visibleSteps && !full} onAll={() => setSteps("all")} onOpenDiff={() => navigate(`/c/${thread.id}`)} />
              {visibleSteps && shown && <Ran {...shown} />}
            </Fold>
          )}
        </>
      }
    >
      <WrittenAt value={row.at}>
        {full ? <Words whole={{ ...full, session_id: full.session_id ?? row.session_id }} /> : (
          <TurnOf value={row.session_id ?? ""}>
            <div className="md hm-c" data-turn-answer><MarkdownMessage evidence={kind === "receipt"} content={row.text} answer={!row.more} tableSource={row.half || row.incomplete ? "incomplete" : row.more ? "preview" : undefined} /></div>
          </TurnOf>
        )}
      </WrittenAt>
      {kind === "receipt" && <WaitReceipt id={row.id} />}
      {full?.truncated && <Link href={`/c/${thread.id}?reply=${encodeURIComponent(row.id)}`} className="hm-rest">{t`后面还有，打开对话看完`}</Link>}
    </Reply>
  );
});

/** 没做完：为什么、接下来怎么办。他还没说怎么办的才是红的，说过了就是一张灰的。 */
export function Failure({ row, onGoOn }: { row: TimelineRow; onGoOn: (thread: string) => void }) {
  const qc = useQueryClient();
  const { why, next, detail, open, wait } = row.stop ?? { why: t`没有写明原因`, next: "", detail: "" };
  const away = useMutation({
    mutationFn: () => api.seen(row.open!),
    onSettled: () => {
      for (const key of ["timeline", "progress"]) void qc.invalidateQueries({ queryKey: [key] });
    },
  });
  if (wait) return <Failed data-stopped="" title={why} raw={detail} icon="clock" muted acts={<NoNeed thread={row.thread.id} turn={wait} />} />;
  return (
    <Failed data-stopped="" title={t`没做完：${why}`} next={next} raw={open ? undefined : detail} muted={!row.open}
      acts={(row.open || row.thread.mission_id) && (
        <>
          {row.open && <button type="button" className="btn sm primary" onClick={() => onGoOn(row.thread.id)}>{t`接着做`}</button>}
          {row.open && <button type="button" className="btn sm" disabled={away.isPending} onClick={() => away.mutate()}>{t`先放着`}</button>}
          {!row.open && <Link href={`/missions/${row.thread.mission_id}`} data-to-mission className="btn sm">{t`事项详情`}</Link>}
        </>
      )}>
      {open && <p>{detail}</p>}
      {away.isError && <p role="alert" className="hm-bad">{away.error.message}</p>}
    </Failed>
  );
}
