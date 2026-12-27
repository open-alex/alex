import { t } from "@lingui/core/macro";
import { useState, type ReactNode } from "react";
import { useLocation } from "wouter";
import type { TimelineRow } from "@/api/client";
import { Copy, Tool } from "@/components/home/Bubble";
import { Grows } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { TopicName } from "@/components/topics/TopicName";
import { left } from "./left";
import "./reading.css";

/** Alex 的一条回复，写完的和正在写的是同一个样子，换过去不动。 */
export function Reply({ at, over, activity, copy, onQuote, tools, alone, of = "", children, below }: {
  at?: string;
  /** 气泡上面那一行：哪件事、答的哪句。 */
  over?: ReactNode;
  /** A completed turn keeps its steps above the answer. */
  activity?: ReactNode;
  copy?: string;
  /** 给「引用」用，不能引用的没有。 */
  onQuote?: () => void;
  /** 引用、复制后面还有的。 */
  tools?: ReactNode;
  /** 里面的字整个换了一份的记号，换的时候慢慢长高。 */
  of?: string;
  /** 没有字，只有下面那几样。 */
  alone?: boolean;
  children?: ReactNode;
  below?: ReactNode;
}) {
  return (
    <article className="companion-msg is-companion" data-companion-role="companion" aria-label={at ? t`Alex，${at}` : "Alex"}>
      <div className="companion-msg-companion-col">
        {(over || activity || !alone) && (
          <div className="companion-msg-companion-lead">
            {over}
            {activity}
            {!alone && (
              <div className="companion-msg-row is-companion">
                <div className="companion-msg-bubble" data-intent="answer"><Grows of={of} className="companion-msg-body prose-a">{children}</Grows></div>
                {(at || onQuote || copy !== undefined || tools) && <div className="companion-msg-side-meta is-companion"><div className="companion-msg-side-row">
                  {at && <span className="companion-msg-hover-time">{at}</span>}
                  {onQuote && <Tool icon="reply" label={t`引用这条回答`} onClick={onQuote} />}
                  {copy !== undefined && <Copy text={copy} />}
                  {tools}
                </div></div>}
              </div>
            )}
          </div>
        )}
        {below}
      </div>
    </article>
  );
}

/** 不是答哪句话的：定时来说的，或者办好了的回执。 */
export const Trig = ({ news }: { news: boolean }) => <span className="hm-trig"><Icon name={news ? "clock" : "check"} className="xs" />{news ? t`定时` : t`办好了`}</span>;

/** 几件事同时在做，回答会错开，写清是哪件、答的哪句。标题就是那句话的，只留一个。 */
export function Asked({ row, onAsked }: { row: TimelineRow; onAsked: (id: string) => boolean }) {
  const [, navigate] = useLocation();
  const to = row.to ?? [];
  const words = to.map(({ text }) => text).join("；");
  const same = to.length === 1 && row.thread.title.replace(/…$/, "") === words.slice(0, row.thread.title.replace(/…$/, "").length);
  return (
    <div className="companion-msg-overline hm-over">
      {(!same || !words) && <button type="button" className="hm-to" title={t`打开《${row.thread.title}》`} onClick={() => navigate(`/c/${row.thread.id}`)}><span className="ell">{row.thread.title}</span></button>}
      <TopicName of={row.thread} />
      {words && (
        <button type="button" data-answers className="hm-ansof" title={t`回到这句话`} onClick={() => onAsked(to[0]!.id) || navigate(`/c/${row.thread.id}?reply=${encodeURIComponent(to[0]!.id)}`)}>
          <Icon name="reply" className="xs" /><span className="ell">{to.length > 1 ? t`答这 ${to.length} 句：${words}` : t`答：${words}`}</span>
        </button>
      )}
    </div>
  );
}

/** 过程摊开没有。some 是正在做时只列最近几步，all 是他点开的，列全部。换成回答以后还是这样。 */
export type StepsOpen = "" | "some" | "all";
export function useStepsOpen(turn: string, first: StepsOpen = "") {
  const [open, setOpen] = useState<StepsOpen>(left.steps.get(turn) ?? first);
  const set = (to: StepsOpen) => {
    left.steps.set(turn, to);
    setOpen(to);
  };
  return [open, set] as const;
}

/** Fold 收完才卸下列表。收起过程中保持点按钮时的范围，避免最近几步突然变成全部。 */
export function useShownSteps(open: StepsOpen) {
  const [shown, setShown] = useState(open);
  if (open && shown !== open) setShown(open);
  return shown;
}
