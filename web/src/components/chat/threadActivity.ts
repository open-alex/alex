import type { ProgressSnapshot, ThreadInfo } from "@/api/client";
import { stripTitleMarkdown } from "./chatUtils";
import { waitTime } from "@/lib/workStatus";

export const threadGroups = [
  ["doing", "正在做", "var(--working-fg)"],
  ["owner", "等你", "var(--attention-fg)"],
  ["waiting", "等条件", "var(--ink-2)"],
  ["interrupted", "已中断", "var(--danger-fg)"],
  ["ended", "已结束", "var(--ink-3)"],
] as const;

type State = (typeof threadGroups)[number][0];
export type Activity = {
  state: State;
  title: string;
  note: string;
  search: string;
};

export function threadActivity(t: ThreadInfo, p?: ProgressSnapshot): Activity {
  const get = (list: ProgressSnapshot["owner"] | undefined) =>
    list?.find((v) => v.thread_id === t.ID);
  // Match the conversation, not just its mission. A second thread sharing
  // the goal may have finished long before the active one started.
  const owner = get(p?.owner),
    doing = get(p?.doing),
    waiting = get(p?.waiting),
    done = get(p?.done);
  const wait = p?.conditions?.find(
    (w) => w.thread_id === t.ID && w.mission_id === t.MissionID,
  );
  const original = stripTitleMarkdown(t.Title) || "未命名对话";
  const title =
    wait?.title &&
    ((wait.commit && t.Title.includes(wait.commit)) ||
      t.Title.startsWith("登记的等待条件已满足。"))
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
  if (t.Status === "waiting_approval" || owner?.approval_id)
    return status("owner", "需要审批");
  if (t.Status === "paused_quota") return status("owner", "额度不足，等待处理");
  if (owner) return status("owner", owner.detail);
  if (["starting", "queued", "running"].includes(t.Status))
    return status(
      "doing",
      (
        { starting: "正在启动", queued: "排队中", running: "执行中" } as Record<
          string,
          string
        >
      )[t.Status],
    );
  if (doing) return status("doing", doing.detail);
  if (waiting)
    return status(
      "waiting",
      wait?.state === "waiting" ? "等" + wait.target : waiting.detail,
    );
  if (
    t.Status === "outcome_unknown" ||
    t.Status === "interrupted" ||
    t.Status === "failed"
  )
    return status(
      "interrupted",
      t.Status === "outcome_unknown"
        ? "结果未确认"
        : t.Status === "failed"
          ? "执行失败"
          : "已中断",
    );
  if (t.Status === "detached_external") return status("ended", "已转交终端");
  if (done)
    return status(
      "ended",
      done.detail.startsWith("已核验完结") ? "已核验交付" : "已标记完成",
    );
  if (wait?.state === "met" && replied?.wait_id === wait.id)
    return status("ended", waitTime(wait.last_at) + " 已唤醒 · 已回复");
  if (wait?.state === "intervened" && replied?.wait_id === wait.id)
    return status("ended", "已人工接管 · 已回复");
  return status("ended", t.Status === "completed" ? "已回复" : "本轮已结束");
}
