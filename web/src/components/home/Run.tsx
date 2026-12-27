import { t } from "@lingui/core/macro";
import { useState, type ReactNode } from "react";
import type { ToolRunSummary } from "@/api/client";
import { Clock } from "@/components/home/Clock";
import type { StepsOpen } from "@/components/home/Reply";
import { Steps } from "@/components/home/Steps";
import { Fold, Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";

/** 正在做的那一轮：是谁、在做什么、多久了，能停下，点开看最近几步。首页和对话页是同一个。 */
export function Run({ title, runs, atWork, held, waits, stopNote, doing, took, since, open, last, onOpen, onStop, onOpenDiff, more }: {
  title: string;
  runs: ToolRunSummary[];
  atWork: boolean;
  /** 没有在动，在等什么。 */
  held?: string;
  /** 在等他批准。 */
  waits: boolean;
  stopNote?: string;
  doing: string;
  /** 从他说完那句起多久了，没有就不写。 */
  took: string;
  since: string;
  open: StepsOpen;
  /** 他最后说的那句，点开只列最近几步。 */
  last: boolean;
  onOpen: (to: StepsOpen) => void;
  onStop?: () => void;
  onOpenDiff: (path?: string) => void;
  /** 「停下」前面还能按的。 */
  more?: ReactNode;
}) {
  // Fold 在收起动画结束后才卸下列表。收的时候沿用眼前的几步，不能在第一帧换成全部。
  const [shown, setShown] = useState(open);
  if (open && shown !== open) setShown(open);
  // 刚写完、还没换成回答的那一会儿，过程不先没掉再回来。
  if (!atWork && !runs.length) return null;
  return (
    <div className="m tight turn-group" data-trace-disclosure={runs.length ? "" : undefined} data-open={!!open} data-active={atWork}>
      <div className="hm-runhead">
        <button type="button" className="act-line work-head" data-below aria-expanded={!!open} aria-label={open ? t`收起过程` : t`过程`} onClick={() => onOpen(open ? "" : last ? "some" : "all")}>
          <span className="act-ico">{waits ? <Icon name="shield" className="" /> : held ? <Icon name="hourglass" className="" /> : atWork ? <Spin /> : <Icon name="check" className="" />}</span>
          <span className="work-dur">{title}</span>
          <span className="work-digest ell" role={stopNote || waits || held ? "status" : undefined} data-live-activity-header={stopNote || waits || held ? undefined : ""} data-now>
            {stopNote || (waits ? t`等你批准` : held || (atWork && doing))}
          </span>
          <span className="act-trail">{atWork && !held && took && <Clock since={since} className="hm-clock num" />}<Icon name="chev" className="xs chv" /></span>
        </button>
        {more}
        {atWork && onStop && <button type="button" className="btn xs ghost hm-stop" disabled={!!stopNote} onClick={onStop}><Icon name="stop" className="xs" /><span>{t`停下`}</span></button>}
      </div>
      <Fold open={!!open && runs.length > 0} part="run">
        <Steps steps={runs} active={atWork} unsure={!!held && !waits} live={shown === "some"} thoughts={shown === "all"} onAll={() => onOpen("all")} onOpenDiff={onOpenDiff} />
      </Fold>
    </div>
  );
}
