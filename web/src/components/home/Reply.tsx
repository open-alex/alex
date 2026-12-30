import { t } from "@lingui/core/macro";
import type { ReactNode } from "react";
import { useLocation } from "wouter";
import type { TimelineRow } from "@/api/client";
import { Copy, Tool } from "@/components/home/Bubble";
import { Grows } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { TopicName } from "@/components/topics/TopicName";
import "./reading.css";

/** Alex 的一条回复，写完的和正在写的是同一个样子，换过去不动。 */
export function Reply({ at, over, activity, copy, onQuote, onBranch, tools, alone, of = "", children, below, foot }: {
  at?: string;
  /** 气泡上面那一行：哪件事、答的哪句。 */
  over?: ReactNode;
  /** A completed turn keeps its steps above the answer. */
  activity?: ReactNode;
  copy?: string;
  /** 给「引用」用，不能引用的没有。 */
  onQuote?: () => void;
  /** 从这里分出一条新对话，只有本人的对话里一轮的最后一段能分。 */
  onBranch?: () => void;
  /** 引用、复制后面还有的。 */
  tools?: ReactNode;
  /** 里面的字整个换了一份的记号，换的时候慢慢长高。 */
  of?: string;
  /** 没有字，只有下面那几样。 */
  alone?: boolean;
  children?: ReactNode;
  below?: ReactNode;
  /** 给了就在最下面排成一行：先是这几样，时间、引用、复制接在后面。 */
  foot?: ReactNode;
}) {
  const acts = !alone && (at || onQuote || copy !== undefined || tools) ? (
    <div className="companion-msg-side-meta is-companion"><div className="companion-msg-side-row">
      {at && <span className="companion-msg-hover-time">{at}</span>}
      {onQuote && <Tool icon="reply" label={t`引用这条回答`} onClick={onQuote} />}
      {copy !== undefined && <Copy text={copy} />}
      {onBranch && <Tool icon="branch" label={t`分支到新对话`} onClick={onBranch} />}
      {tools}
    </div></div>
  ) : null;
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
                {foot === undefined && acts}
              </div>
            )}
          </div>
        )}
        {below}
        {foot !== undefined && (foot || acts) && <div className="hm-foot">{foot}{acts}</div>}
      </div>
    </article>
  );
}

/** 不是答哪句话的：定时来说的，或者办好了的回执。 */
export const Trig = ({ news, id }: { news: boolean; id: string }) => {
  const left = id.startsWith("desk-left-"); // 总台说自己收件箱里剩下什么，不是定时
  return <span className="hm-trig"><Icon name={left ? "list" : news ? "clock" : "check"} className="xs" />{left ? t`没处理` : news ? t`定时` : t`办好了`}</span>;
};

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
