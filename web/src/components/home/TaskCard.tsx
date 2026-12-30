import { useDeskTrace } from "./DeskControls";
import { t } from "@lingui/core/macro";
import { Link } from "wouter";
import { Clock } from "@/components/home/Clock";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import "./task-card.css";

/** 交出去的一件事在总台上只占这一张卡：哪件、到哪了、多久了，能停下。写了什么、跑了什么，点开到它的对话里看。 */
export function TaskCard({ thread, title, now, steps, state, since, stopping, onStop }: {
  thread: string;
  title: string;
  /** 一行进展。 */
  now: string;
  steps: number;
  state: "run" | "wait" | "held" | "done";
  /** 从什么时候算起，没有就不写多久。 */
  since?: string;
  stopping: boolean;
  onStop?: () => void;
}) {
  const trace = useDeskTrace(thread);
  return (
    <div className="hm-task" data-task-card={state}>
      <Link href={trace ? "/" : "/c/" + thread} onClick={trace ? (e) => { e.preventDefault(); trace(""); } : undefined} className="hm-task-main" title={trace ? t`查看主会话过程` : t`打开《${title}》`}>
        <span className="hm-task-ic">{state === "run" ? <Spin /> : <Icon name={state === "wait" ? "shield" : state === "held" ? "hourglass" : "check"} />}</span>
        <span className="hm-task-copy">
          <span className="hm-task-title ell">{title}</span>
          <span className="hm-task-now ell" data-now role={state === "run" ? undefined : "status"} data-live-activity-header={state === "run" ? "" : undefined}>{now}</span>
        </span>
        <span className="hm-task-meta num">
          {steps > 0 && <span data-task-steps>{t`${steps} 步`}</span>}
          {since && <Clock since={since} />}
        </span>
        <Icon name="chev" className="xs" />
      </Link>
      {onStop && <button type="button" className="btn xs ghost hm-stop" disabled={stopping} onClick={onStop}><Icon name="stop" className="xs" /><span>{t`停下`}</span></button>}
    </div>
  );
}
