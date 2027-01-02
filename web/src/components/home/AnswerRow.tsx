import { useDeskTrace } from "./DeskControls";
import { t } from "@lingui/core/macro";
import { WaitReceipt } from "@/components/WaitContext";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { memo, useEffect, useLayoutEffect, useState } from "react";
import { Link, useLocation } from "wouter";
import { api, type TimelineRow } from "@/api/client";
import { useSeen } from "@/lib/useSeen";
import { TurnOf, WrittenAt } from "@/components/chat/DeviceFile";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Files } from "@/components/home/Bubble";
import { Failed, SignInThere, Small } from "@/components/home/Failed";
import { Button, Go } from "@/components/kit/button";
import { NoNeed } from "@/components/home/NoNeed";
import { Changed, lasted } from "@/components/home/Ran";
import { Asked, Reply, Trig } from "@/components/home/Reply";
import { Ways } from "@/components/home/Ways";
import { Words } from "@/components/home/Words";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { TopicAdvice } from "@/components/topics/TopicAdvice";
import { TopicTool } from "@/components/topics/TopicMenu";
import { TopicName } from "@/components/topics/TopicName";
import type { Quoted } from "@/lib/choice";
import { left } from "./left";
import { Needed } from "./Matters";
import { hourOf } from "./SaidRow";
import { useWhole } from "./useTimeline";

interface Props {
  row: TimelineRow;
  separated?: string;
  /** 上面紧挨着的就是它答的那一句，不用再说一遍答的是哪句。 */
  follows: boolean;
  needs: NonNullable<TimelineRow["needs"]>;
  /** 这条对话连着第几次停在同一个原因上。 */
  times?: number;
  /** 刚才一直看着它写出来，写完不收起。 */
  watched: boolean;
  onAsked: (id: string) => boolean;
  onGoOn: (thread: string) => void;
  onQuote: (it: Quoted) => void;
  onOwner: () => void;
}

/** 摊开没有，记着，点进对话再回来还是这样。 */
function useOpened(turn: string, watched = false) {
  const [open, setOpen] = useState(watched);
  useEffect(() => {
    if (open || left.opened.has(turn)) left.opened.set(turn, open);
  }, [turn, open]);
  return [open, () => setOpen(!open)] as const;
}

/** 引用它时交哪个编号。只在时间线上有的、断的时候一个字都没写的，不能引用。 */
const quotable = (row: TimelineRow) => (row.kind === "failed" ? row.wrote : row.id.endsWith(":end") ? undefined : row.id);

/** 一轮的结果、回执，和 Alex 自己来说的。 */
export const AnswerRow = memo(function AnswerRow({ row, separated, follows, needs, times, watched, onAsked, onGoOn, onQuote, onOwner }: Props) {
  const [, navigate] = useLocation();
  const { kind, thread } = row;
  useSeen(thread.id, false, 0, row.unread_reply ? row.id : undefined);
  const failed = kind === "failed", told = kind === "news" || kind === "receipt";
  const turn = row.turn ?? row.id;
  const [open, toggle] = useOpened(turn, watched);
  const whole = useWhole(failed ? row.wrote ?? row.id : row.id, open);
  useLayoutEffect(() => void (whole.data && left.shown.set(turn, whole.data)), [turn, whole.data]);
  const shown = whole.data ?? left.shown.get(turn);
  const full = open && (!failed || row.wrote) ? shown : undefined; // 断之前一个字都没写的，没有全文可摊
  const reading = open && whole.isLoading && !shown;
  // 没做完的，断之前写的要点开才看得到。
  const more = failed ? !!row.wrote : !!row.more;
  const hasTrace = !!row.steps || !!row.has_summary;
  const traceLabel = !row.steps ? t`思考摘要` : row.took_ms && !row.has_summary ? t`过程 ${lasted(row.took_ms)}` : t`过程 ${row.steps} 步`;
  const at = hourOf(row.at), quoted = quotable(row);
  // 插话前写的那几段已经在插话上面了，收着的时候也不再写一遍。
  const brief = separated !== undefined && (separated.length <= 200 || !separated.includes(row.text)) ? separated : row.text;
  const trace = useDeskTrace(thread.id);
  const toTrace = () => {
    if (trace) return trace(row.wrote ?? row.id);
    left.steps.set(turn, "all");
    navigate(`/c/${thread.id}?reply=${encodeURIComponent(row.id)}`);
  };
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
          {trace && row.turn === row.id ? <span className="hm-trig">{t`总台汇报`}</span> : <Trig news={kind === "news"} id={row.id} />}
          <button type="button" className="hm-to hm-soft" title={t`打开《${thread.title}》`} onClick={() => navigate(`/c/${thread.id}?reply=${encodeURIComponent(row.id)}`)}><span className="ell">{thread.title}</span></button>
          <TopicName of={thread} />
        </div>
      ) : !follows && <Asked row={row} onAsked={onAsked} />}
      below={
        <>
          <Files files={row.attachments} />
          {row.topic_advice && <TopicAdvice thread={thread.id} advice={row.topic_advice} />}
          {failed && <Failure row={row} times={times} onGoOn={onGoOn} />}
          {row.choice && <Ways of={row.choice} />}
          <Needed thread={thread.id} needs={needs} onOwner={onOwner} />
          {whole.isError && !whole.data && open && <p role="alert" className="hm-note">{t`没读到`} <Button size="xs" onClick={() => void whole.refetch()}>{t`重试`}</Button></p>}
        </>
      }
      foot={
        (more || hasTrace || row.half || !!row.files?.length) ? (
            <>
              {more && (
                <button type="button" className="companion-msg-foot-btn is-trace" data-f="full" aria-expanded={open} onClick={toggle}>
                  {open && reading ? <Spin /> : <Icon name="down" className="xs" />}<span>{open ? t`收起` : failed ? t`看断之前写的` : t`看全文`}</span>
                </button>
              )}
              {hasTrace && (
                <button type="button" className="companion-msg-foot-btn" data-f="proc" title={trace ? t`查看主会话过程` : t`到对话里看过程`} onClick={toTrace}>
                  {traceLabel}<Icon name="chev" className="xs" />
                </button>
              )}
              {row.files && <Changed files={row.files} onOpen={() => navigate(`/c/${thread.id}?reply=${encodeURIComponent(row.id)}`)} />}
              {row.half && <span data-unfinished className="hm-sub">{t`停在半截`}</span>}
            </>
        ) : null
      }
    >
      <WrittenAt value={row.at}>
        {full ? <Words whole={{ ...full, ...(separated !== undefined && { before: [], tool_runs: [], text: separated }), session_id: full.session_id ?? row.session_id }} /> : (
          <TurnOf value={row.session_id ?? ""}>
            <div className="md hm-c" data-turn-answer><MarkdownMessage evidence={kind === "receipt"} content={brief} answer={!row.more} tableSource={row.half || row.incomplete ? "incomplete" : row.more ? "preview" : undefined} /></div>
          </TurnOf>
        )}
      </WrittenAt>
      {kind === "receipt" && <WaitReceipt id={row.id} thread={thread.id} />}
      {full?.truncated && <Link href={`/c/${thread.id}?reply=${encodeURIComponent(row.id)}`} className="hm-rest">{t`后面还有，打开对话看完`}</Link>}
    </Reply>
  );
});

/** 没做完：为什么、接下来怎么办。他还没说怎么办的才是红的，说过了就是一张灰的。 */
export function Failure({ row, times = 1, onGoOn }: { row: TimelineRow; times?: number; onGoOn: (thread: string) => void }) {
  const qc = useQueryClient();
  const { why, next, detail, open, wait } = row.stop ?? { why: t`没有写明原因`, next: "", detail: "" };
  const away = useMutation({
    mutationFn: () => api.seen(row.open!),
    onSettled: () => {
      for (const key of ["timeline", "progress"]) void qc.invalidateQueries({ queryKey: [key] });
    },
  });
  if (wait) return <Failed data-stopped="" title={why} raw={detail} muted acts={<NoNeed thread={row.thread.id} turn={wait} />} />;
  return (
    <Failed data-stopped="" title={t`没做完：${why}`} next={next && times > 1 ? t`连着 ${times} 次停在这里。${next}` : next} raw={open ? undefined : detail} muted={!row.open}
      acts={(row.open || row.thread.mission_id) && (
        <>
          {row.open && row.stop?.sign_in && <SignInThere thread={row.thread.id} />}
          {row.open && !row.stop?.change_input && <Button variant={row.stop?.sign_in ? "secondary" : "primary"} onClick={() => onGoOn(row.thread.id)}>{row.stop?.sign_in ? t`登录好了，接着做` : t`接着做`}</Button>}
          {row.open && <Button loading={away.isPending} onClick={() => away.mutate()}>{t`先放着`}</Button>}
          {!row.open && <Go to={`/missions/${row.thread.mission_id}`} variant="secondary">{t`事项详情`}</Go>}
        </>
      )}>
      {open && <Small>{detail}</Small>}
      {away.isError && <Small bad>{away.error.message}</Small>}
    </Failed>
  );
}
