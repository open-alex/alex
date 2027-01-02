import { useDeskTrace } from "./DeskControls";
import { t } from "@lingui/core/macro";
import { memo, useState } from "react";
import { Link, useLocation } from "wouter";
import type { TimelineRow } from "@/api/client";
import { TurnOf, WrittenAt } from "@/components/chat/DeviceFile";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { useSeen } from "@/lib/useSeen";
import { Failure } from "@/components/home/AnswerRow";
import { Files } from "@/components/home/Bubble";
import { lasted } from "@/components/home/Ran";
import { Reply } from "@/components/home/Reply";
import { Ways } from "@/components/home/Ways";
import { Conclusion } from "@/components/home/Words";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { TopicAdvice } from "@/components/topics/TopicAdvice";
import { TopicTool } from "@/components/topics/TopicMenu";
import { TopicName } from "@/components/topics/TopicName";
import type { Quoted } from "@/lib/choice";
import { left } from "./left";
import { Needed, State } from "./Matters";
import { hourOf } from "./SaidRow";
import { useWhole } from "./useTimeline";
import { Button } from "@/components/kit/button";
import { Mark } from "@/components/kit/parts";
import "./report-row.css";

const TONES = { done: "good", failed: "bad", owner: "warn", asked: "calm" } as const;
/** 他点开、收起过的那几张，点进对话再回来还是那样。 */
const opened = new Map<string, boolean>();

/** 交出去的一件事有了结果，来汇报一声：哪件、做没做完、用了多久、改了几个文件、一两句结论、要他定的。全文点开才有。 */
export const ReportRow = memo(function ReportRow({ row, latest = false, needs, onAsked, onGoOn, onQuote, onOwner }: {
  row: TimelineRow;
  /** 主会话最新的一条，先摊开着。 */
  latest?: boolean;
  /** 要他办的，写在这件事最新的一行上。 */
  needs: NonNullable<TimelineRow["needs"]>;
  onAsked: (id: string) => boolean;
  onGoOn: (thread: string) => void;
  onQuote: (it: Quoted) => void;
  onOwner: () => void;
}) {
  const [, navigate] = useLocation();
  const { thread, report = "done", files = [] } = row;
  const turn = row.turn ?? row.id, failed = row.kind === "failed", asked = row.to?.[0];
  const inThread = `/c/${thread.id}?reply=${encodeURIComponent(row.id)}`;
  useSeen(thread.id, false, 0, row.unread_reply ? row.id : undefined);
  const [open, setOpen] = useState(opened.get(row.id) ?? latest);
  const whole = useWhole(failed ? (row.wrote ?? row.id) : row.id, open);
  const full = open ? whole.data : undefined;
  const more = failed ? !!row.wrote : !!row.more;
  const quoted = failed ? row.wrote : row.id.endsWith(":end") ? undefined : row.id;
  const sum = (of: "added" | "removed") => files.reduce((n, f) => n + (f[of] ?? 0), 0);
  const added = sum("added"), removed = sum("removed");
  const toggle = () => {
    opened.set(row.id, !open);
    setOpen(!open);
  };
  const trace = useDeskTrace(thread.id);
  const toSteps = () => {
    if (trace) return trace(row.wrote ?? row.id);
    left.steps.set(turn, "all");
    navigate(inThread);
  };
  return (
    <div className={(row.stands ?? report) === "owner" && !needs.length ? "hm-report k-next" : "hm-report"} data-report={report}>
      <Reply
        at={hourOf(row.at)}
        alone={!full && !row.text}
        copy={!row.more || whole.data ? (whole.data?.final ?? whole.data?.text ?? row.text) : undefined}
        onQuote={quoted ? () => onQuote({ id: quoted, who: thread.title, text: row.text.slice(0, 80), thread }) : undefined}
        of={full ? "full" : "short"}
        tools={<TopicTool thread={thread} />}
        over={
          <div className="hm-report-head">
            <span className="hm-report-state" data-report-state>{row.stands ? <State of={row.stands} /> : <><Mark tone={TONES[report]} />{{ done: t`做完了`, failed: t`没做完`, owner: t`等你`, asked: t`问过你` }[report]}</>}</span>
            <Link href={inThread} className="hm-report-title ell" title={t`打开《${thread.title}》`}>{thread.title}</Link>
            <TopicName of={thread} />
            <span className="hm-report-meta">
              {!!row.took_ms && <span data-report-took>{t`用时 ${lasted(row.took_ms)}`}</span>}
              {files.length > 0 && (
                <button type="button" className="hm-report-files" data-f="files" title={files.map((f) => f.path).join("\n")} onClick={() => navigate(inThread)}>
                  {files.length >= 300 ? t`改了 300 个以上文件` : t`改了 ${files.length} 个文件`}
                  {added + removed > 0 && <span className="diffn">{added > 0 && <span className="p">+{added}</span>}{removed > 0 && <span className="m">−{removed}</span>}</span>}
                </button>
              )}
            </span>
          </div>
        }
        below={
          <>
            <Files files={row.attachments} />
            {row.topic_advice && <TopicAdvice thread={thread.id} advice={row.topic_advice} />}
            {failed && <Failure row={row} onGoOn={onGoOn} />}
            {row.choice && <Ways of={row.choice} />}
            <Needed thread={thread.id} needs={needs} onOwner={onOwner} />
            {whole.isError && !whole.data && open && <p role="alert" className="hm-note">{t`没读到`} <Button size="xs" onClick={() => void whole.refetch()}>{t`重试`}</Button></p>}
          </>
        }
        foot={
          <>
              {more && (
                <button type="button" className="companion-msg-foot-btn is-trace" data-f="full" aria-expanded={open} onClick={toggle}>
                  {open && whole.isLoading ? <Spin /> : <Icon name="down" className="xs" />}<span>{open ? t`收起` : failed ? t`看断之前写的` : t`看全文`}</span>
                </button>
              )}
              {!!row.steps && <button type="button" className="companion-msg-foot-btn" data-f="proc" onClick={toSteps}>{t`过程 ${row.steps} 步`}<Icon name="chev" className="xs" /></button>}
              {!trace && <Link href={inThread} className="companion-msg-foot-btn" data-f="thread">{t`打开对话`}<Icon name="chev" className="xs" /></Link>}
              {asked && (
                <button type="button" data-answers className="companion-msg-foot-btn hm-report-asked" title={t`回到这句话`} onClick={() => onAsked(asked.id) || navigate(`/c/${thread.id}?reply=${encodeURIComponent(asked.id)}`)}>
                  <Icon name="reply" className="xs" /><span className="ell">{t`你说的：${asked.text}`}</span>
                </button>
              )}
          </>
        }
      >
        <WrittenAt value={row.at}>
          {full ? <Conclusion whole={{ ...full, session_id: full.session_id ?? row.session_id }} /> : (
            <TurnOf value={row.session_id ?? ""}>
              <div className="md hm-c" data-turn-answer><MarkdownMessage content={row.text} answer={!row.more} tableSource={row.incomplete ? "incomplete" : row.more ? "preview" : undefined} /></div>
            </TurnOf>
          )}
        </WrittenAt>
        {full?.truncated && <Link href={inThread} className="hm-rest">{t`后面还有，打开对话看完`}</Link>}
      </Reply>
    </div>
  );
});
