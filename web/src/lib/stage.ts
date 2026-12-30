import { t } from "@lingui/core/macro";
import type { WaitInfo } from "@/api/client";
import { placeOf, useReleases } from "@/components/home/Publishing";
import { useWorkStatus } from "@/lib/workStatus";

/** 等的那个提交在发布里走到哪了。 */
export interface Stage {
  line: string;
  /** 没过、扣住了的全文 */
  reason?: string;
  /** 发布里有它，点得过去 */
  there: boolean;
}

const short = (commit = "") => commit.toLowerCase();
const first = (text: string) => {
  const line = text.trim().split("\n")[0]!.trim();
  return line.length > 60 ? line.slice(0, 60) + "…" : line;
};

/** 按等的那个提交去发布里对。对不上就不说它在排队，返回空的，照原来那句写。 */
export function useStage(wait?: WaitInfo | null): Stage | undefined {
  // 发布只给本人看，不是本人的页面不去问。
  const mine = !!useWorkStatus(false).data?.can_answer;
  const asks = mine && (wait?.kind === "git" || wait?.kind === "release") && wait.state === "waiting" && !!wait.commit;
  const { items, going } = useReleases(asks);
  if (!asks) return undefined;
  const commit = short(wait.commit), it = items.find((one) => !!one.commit && short(one.commit).startsWith(commit));
  if (!it) return wait.release && items.length ? { line: t`改好了，等着上线，发布里没有它的记录`, there: false } : undefined;
  const why = it.reason ? first(it.reason) : "", branch = wait.branch ?? "";
  const line = {
    queued: () => t`排队上线，${placeOf(it, going)}`,
    checking: () => t`正在检查，过了就上线`,
    failed: () => (why ? t`没过检查：${why}` : t`没过检查，没有上线`),
    held: () => (why ? t`发布扣住了：${why}` : t`发布扣住了`),
    live: () => (wait.release ? t`已上线，Alex 查到后接着做` : t`已上线，还在等它进 ${branch}`),
    unknown: () => t`在发布里，状态不明`,
  }[it.state]();
  return { line, reason: it.state === "failed" || it.state === "held" ? it.reason : undefined, there: true };
}
