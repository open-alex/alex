import { t } from "@lingui/core/macro";
import type { ProgressSnapshot, ThreadInfo } from "@/api/client";
import { stripTitleMarkdown } from "./chatUtils";
import { isWakePrompt, waitTime } from "@/lib/workStatus";

export const threadGroups = [
  ["doing", t`正在做`, "var(--working-fg)"],
  ["owner", t`等你`, "var(--attention-fg)"],
  ["waiting", t`等条件`, "var(--ink-2)"],
  ["interrupted", t`已中断`, "var(--danger-fg)"],
  ["ended", t`已结束`, "var(--ink-3)"],
] as const;

type State = (typeof threadGroups)[number][0];
export type Activity = {
  state: State;
  title: string;
  note: string;
  search: string;
  verified?: boolean;
  /** Not going on: it waits for its turn, or its device is away. */
  held?: boolean;
};

export function threadActivity(th: ThreadInfo, p?: ProgressSnapshot): Activity {
  const get = (list: ProgressSnapshot["owner"] | undefined) =>
    list?.find((v) => v.thread_id === th.ID);
  // Match the conversation, not just its mission. A second thread sharing
  // the goal may have finished long before the active one started.
  const owner = get(p?.owner),
    doing = get(p?.doing),
    waiting = get(p?.waiting),
    done = get(p?.done);
  const wait = p?.conditions?.find(
    (w) => w.thread_id === th.ID && w.mission_id === th.MissionID,
  );
  const original = stripTitleMarkdown(th.Title) || t`未命名对话`;
  const title =
    wait?.title &&
    ((wait.commit && th.Title.includes(wait.commit)) ||
      isWakePrompt(th.Title))
      ? wait.title
      : original;
  const replied = get(p?.replied);
  const status = (state: State, note: string) => ({
    state,
    title,
    note,
    search: [
      title,
      note,
      wait?.target,
      wait?.action,
      wait?.project,
      wait?.commit,
    ]
      .filter(Boolean)
      .join(" ")
      .toLowerCase(),
  });
  if (th.Status === "waiting_approval" || owner?.approval_id)
    return status("owner", t`需要审批`);
  if (th.Status === "paused_quota") return status("owner", t`额度不足，等待处理`);
  if (owner) return status("owner", owner.detail);
  if (doing && ["offline", "queued"].includes(doing.phase))
    return { ...status("doing", doing.detail), held: true };
  if (["starting", "queued", "running"].includes(th.Status))
    return status(
      "doing",
      (
        { starting: t`正在启动`, queued: t`排队中`, running: t`执行中` } as Record<
          string,
          string
        >
      )[th.Status],
    );
  if (doing) return status("doing", doing.detail);
  if (waiting)
    return status(
      "waiting",
      wait?.state === "waiting" ? t`等${wait.target}` : waiting.detail,
    );
  if (th.Status === "interrupted") return status("ended", t`已停止`);
  if (th.Status === "outcome_unknown" || th.Status === "failed")
    return status(
      "interrupted",
      th.Status === "failed" ? t`执行失败` : t`结果未确认`,
    );
  if (th.Status === "detached_external") return status("ended", t`已转交终端`);
  // An answer counts as done too, but nobody marked it so.
  if (done && done.phase !== "replied")
    return {
      ...status("ended", done.verified ? t`已核验交付` : t`已标记完成`),
      verified: done.verified,
    };
  if (wait?.state === "met" && replied?.wait_id === wait.id)
    return status("ended", t`${waitTime(wait.last_at)} 已唤醒 · 已回复`);
  if (wait?.state === "intervened" && replied?.wait_id === wait.id)
    return status("ended", t`已人工接管 · 已回复`);
  return status("ended", th.Status === "completed" ? t`已回复` : t`本轮已结束`);
}
