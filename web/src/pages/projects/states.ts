import { t } from "@lingui/core/macro";
import type { Tone } from "@/components/kit/parts";

/** 一件事眼下怎么样，只有八种说法。要本人看的是实心点，在走的是圈，还没动的是虚线圈。 */
export interface State { name: string; tone: Tone; dashed?: boolean; value?: number; group: "owner" | "doing" | "waiting" | "done" | "" }
const OWNER: State = { name: t`等你`, tone: "warn", group: "owner" }, STUCK: State = { name: t`没做完`, tone: "bad", group: "owner" };
const LATER: State = { name: t`待开始`, tone: "calm", dashed: true, group: "waiting" }, OFF: State = { name: t`已收起`, tone: "faint", dashed: true, group: "" };
const STATES: Record<string, State> = {
  owner: OWNER, waiting_approval: OWNER,
  interrupted: STUCK, failed: STUCK, blocked: STUCK, outcome_unknown: STUCK,
  replied: { name: t`待验收`, tone: "live", value: 1, group: "owner" }, needs_review: { name: t`待验收`, tone: "live", value: 1, group: "owner" },
  doing: { name: t`在做`, tone: "live", group: "doing" },
  waiting: { name: t`等条件`, tone: "calm", dashed: true, group: "waiting" },
  idle: LATER, active: LATER, open: LATER, paused: OFF, archived: OFF,
  completed: { name: t({ message: "完成", context: "事项状态" }), tone: "good", value: 1, group: "done" },
};
/** state 是 missionDisplay 给的那个词。 */
export const stateOf = (state: string): State => STATES[state] ?? LATER;
