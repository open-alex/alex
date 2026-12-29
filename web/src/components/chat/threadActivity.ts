import { t } from "@lingui/core/macro";
import type { ProgressSnapshot, ThreadInfo } from "@/api/client";
import { stripTitleMarkdown } from "./chatUtils";
import { isWakePrompt, waitLine, waitTime } from "@/lib/workStatus";

type State = "doing" | "owner" | "waiting" | "interrupted" | "ended";
export type Activity = {
  state: State;
  title: string;
  note: string;
  /** 等条件的，只用一两个词写它在等什么 */
  brief?: string;
  search: string;
  verified?: boolean;
  /** The matter was marked complete, not merely answered this turn. */
  complete?: boolean;
  /** Not going on: it waits for its turn, or its device is away. */
  held?: "queued" | "offline";
};

export function threadActivity(th: ThreadInfo, p?: ProgressSnapshot, home = false): Activity {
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
  // 进度说它在哪一组，就在哪一组。下面按对话自己的状态分的，只用在进度里没有它的时候：
  // 还没读到，或者它刚动起来、进度还没跟上。
  if (owner) return status("owner", owner.approval_id ? t`需要审批` : owner.detail);
  if (doing && ["offline", "queued"].includes(doing.phase))
    return { ...status("doing", doing.detail), held: doing.phase as Activity["held"] };
  // 总台的清单隔两秒才重读。右栏的 replied 来自已结束的最后一轮，
  // 只用比这条对话更新的回执，不能拿上一轮的回答盖住新指令。
  if (home && !doing && !waiting && done?.phase === "replied" &&
      ["starting", "queued", "running", "waiting_approval"].includes(th.Status) &&
      Date.parse(done.since) > Date.parse(th.UpdatedAt))
    return status("ended", done.detail || t`已回复`);
  if (waiting && !doing && wait?.state === "waiting") return { ...status("waiting", waitLine(wait)), brief: wait.short };
  if (th.Status === "starting") return status("doing", t`正在启动`);
  if (th.Status === "queued") return { ...status("doing", t`排队中`), held: "queued" };
  if (th.Status === "running") return status("doing", t`执行中`);
  if (doing) return status("doing", doing.detail);
  if (waiting) return { ...status("waiting", waiting.detail), brief: waiting.limit && t`等额度` };
  // 答完一句也算进度里的「刚完成」，但没有人说过它做完了。
  if (done && done.phase !== "replied")
    return { ...status("ended", done.detail || t`已标记完成`), verified: done.verified, complete: done.phase === "done" };
  if (th.Status === "waiting_approval") return status("owner", t`需要审批`);
  if (th.Status === "paused_quota" && !p) return status("owner", t`额度不足，等待处理`);
  if (th.Status === "outcome_unknown") return status("interrupted", t`结果未确认`);
  if (th.Status === "failed" || th.Status === "paused_quota") return status("ended", t`没做完`);
  if (th.Status === "interrupted") return status("ended", t`已停止`);
  if (th.Status === "detached_external") return status("ended", t`已转交终端`);
  if (wait?.state === "met" && replied?.wait_id === wait.id)
    return status("ended", t`${waitTime(wait.last_at)} 已唤醒 · 已回复`);
  if (wait?.state === "intervened" && replied?.wait_id === wait.id)
    return status("ended", t`已人工接管 · 已回复`);
  return status("ended", th.Status === "completed" ? t`已回复` : t`本轮已结束`);
}
