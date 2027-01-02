import { t } from "@lingui/core/macro";
import type { ProgressItem, ProgressSnapshot, WaitInfo } from "@/api/client";
import { deskDetail } from "./desk";
import { asks, bare, laneState, type Item, type Op } from "./items";
import { originalInstruction, stateLine, waitForMission, waitLine, workCode } from "./workStatus";

/** What counts of what is going on with it. */
export const leading = (it: Item): Op | undefined => it.ops.find((op) => laneState(op) === it.state) ?? it.ops[0];
export const waitOf = (it: Item, data?: ProgressSnapshot): WaitInfo | undefined => {
  const op = it.ops.find((op) => op.item.wait_id);
  return data?.conditions?.find((w) => w.id === op?.item.wait_id) ?? (it.mission ? waitForMission(data, it.mission.ID) : undefined);
};
/** A title may end before it says what is to be done once the waiting is over. */
const then = (line: string, item: { title: string }, wait: WaitInfo) => !wait.action || wait.plain || [item.title, line].some((x) => x.includes(wait.action!)) ? line : t`${line}，然后：${wait.action}`;
function asked(item: ProgressItem, wait?: WaitInfo) {
  if (item.choice) return item.choice.question;
  if (item.group_ask) return item.group_ask.question ? t`群里有人问：「${item.group_ask.question}」` : t`群里有人 @ 了它，没写别的`;
  if (wait?.state === "waiting") return then(wait.broke ? t`前一件没做完，这一件还没开始` : waitLine(wait), item, wait);
  return stateLine(item, wait);
}
/** How it stands, in one line. */
export function itemLine(it: Item, data?: ProgressSnapshot): string {
  const op = leading(it), wait = waitOf(it, data), result = it.results[0], n = asks(it);
  const words = () => {
    if (it.desk?.same) return t`${it.desk.same.length + 1} 条对话都在等这件事`;
    if (it.broke) return it.broke.detail;
    if (it.state === "you" && op) return n > 1 ? it.ops.every((op) => laneState(op) !== "you" || op.item.approval_id) ? t`${n} 个审批` : t`${n} 样要你定` : asked(op.item, wait);
    if (it.desk && (it.desk.remainder || it.desk.state !== "doing" && it.desk.state !== "waiting")) return it.desk.remainder === "missing" ? t`你要的这一样，回复里没有交代` : deskDetail(it.desk) || it.desk.summary || it.desk.quote || it.desk.source;
    if (op && it.state === "wait" && wait?.state === "waiting" && !wait.broke && !op.item.delay) return then(waitLine(wait), it, wait);
    if (op && it.state !== "done") return stateLine(op.item, wait);
    if (it.state === "stuck" && result) return result.products.map((p) => p.note).find(Boolean) || result.detail || result.summary;
    if (wait?.state === "waiting") return waitLine(wait);
    return result?.detail && result.state !== "done" ? result.detail : result?.summary || (op?.item.phase === "done" && op.item.detail) || op?.item.outcome || (op && stateLine(op.item)) || "";
  };
  // What it was at last says nothing once it is over.
  const over = it.state === "done" || it.state === "off", goal = it.mission && [!over && it.mission.Ledger?.active_task, !over && it.mission.Ledger?.next_action, originalInstruction(it.mission.Ledger?.objective ?? "")].find((x) => x && x !== it.title);
  return bare(words() || result?.products[0]?.note || goal || result?.said || "");
}
/** Everything of it that can be searched for without asking the Hub. */
export const itemText = (it: Item, line: string) => [
  it.title, line, ...it.ids, it.mission && workCode(it.mission.ID), it.mission?.Title, it.mission?.Ledger?.objective, it.desk?.source, it.desk?.quote, it.desk?.detail, ...it.desk?.same?.flatMap((one) => [one.title, one.source]) ?? [],
  ...it.results.flatMap((r) => [r.title, r.summary, r.said, ...r.products.flatMap((p) => [p.title, p.note, p.commit])]),
].filter(Boolean).join("\n").toLowerCase();
