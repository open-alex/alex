import { t } from "@lingui/core/macro";
import { Clock } from "@/components/home/Clock";
import { Button } from "@/components/kit/button";
import { Stack } from "@/components/kit/layout";
import { Mark, Row } from "@/components/kit/parts";
import { Icon } from "@/components/look/Icon";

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
  return (
    <Stack className="kit k-next k-task w-full p-1" data-task-card={state}>
      <Row to={"/c/" + thread} opens={t`打开《${title}》`} title={<span className="block truncate">{title}</span>}
        lead={<Mark tone={MARK[state]} dashed={state === "held"} value={state === "done" ? 1 : undefined} />}
        note={<span className={state === "run" ? "block truncate" : "block"} data-now role={state === "run" ? undefined : "status"} data-live-activity-header={state === "run" ? "" : undefined}>{now}</span>}
        value={<>{steps > 0 && <span data-task-steps>{t`${steps} 步`}</span>}{since && <Clock since={since} />}</>}
        control={onStop && [<Button key="stop" variant="ghost" size="xs" disabled={stopping} onClick={onStop}><Icon name="stop" className="xs" />{t`停下`}</Button>]} />
    </Stack>
  );
}
const MARK = { run: "live", wait: "warn", held: "calm", done: "good" } as const;
