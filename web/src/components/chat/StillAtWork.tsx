import { t } from "@lingui/core/macro";
import { useEffect, useState } from "react";
import type { ToolRunSummary } from "@/api/client";
import { Spinner } from "@/components/affect/spinner-clean";
import { formatTurnDuration, humanizeToolRun, sanitizeDisplayText } from "./chatUtils";
import { isRunningStatus } from "./LiveExecutionTimeline";
import { WordsButton } from "./WaitingMessage";

/** 这么久没有动静就写明在等什么。模型没有应答和正在想，页面上看不出分别。 */
const QUIET = 15_000;

interface Props {
  since?: string;
  steps: ToolRunSummary[];
  answer: string;
  activity: { kind: string; note: string; heard: number };
  onAgain?: () => void;
}

/** 现在在做什么，从本人说完那句起多久了，每秒算一次。 */
export function useAtWork({ since, steps, answer, activity }: Omit<Props, "onAgain">) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  const running = steps.filter((s) => isRunningStatus(s.status));
  const step = running.filter((s) => s.kind !== "thinking").at(-1);
  // 只剩后台的命令在跑，它那一步也还没完，写的是在等它。
  const tool = activity.kind !== "background" && step && humanizeToolRun(step).displayName;
  const asked = since ? Date.parse(since) : 0;
  const quiet = now - Math.max(asked, activity.heard);
  const still = !tool && activity.kind !== "background" && quiet >= QUIET;
  const silence = formatTurnDuration(quiet);
  const thinks = activity.kind === "thinking" || running.length > 0;
  const doing = tool ? t`正在用：${tool}`
    : activity.note && activity.kind !== "thinking" ? sanitizeDisplayText(activity.note)
    : still ? (answer ? t`在等模型接着写，${silence} 没有动静` : thinks ? t`还在想，${silence} 没有新内容` : t`在等模型回应，${silence} 没有动静`)
    : answer && activity.kind !== "thinking" ? t`正在写` : t`思考中`;
  const took = asked && !(still && activity.heard < asked) ? formatTurnDuration(now - asked) : ""; // one of two equal numbers is enough
  return { doing, took, still };
}

/** 还在跑就一直在。写一篇长东西时两三分钟没有别的动静。 */
export function StillAtWork({ onAgain, ...turn }: Props) {
  const { doing, took, still } = useAtWork(turn);
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-2 text-[12.5px] text-[var(--ink-3)]">
      <div data-live-activity-header data-now className="flex min-w-0 items-center gap-2">
        <Spinner size={12} />
        <span className="min-w-0 truncate">{doing}</span>
        {took && <span className="shrink-0 tabular-nums">· {took}</span>}
      </div>
      {still && onAgain && <span className="text-[var(--ink-2)]"><WordsButton onClick={onAgain}>{t`停下重试`}</WordsButton></span>}
    </div>
  );
}
