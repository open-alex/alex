import { t } from "@lingui/core/macro";
import { useEffect, useState } from "react";
import type { ToolRunSummary } from "@/api/client";
import { Spinner } from "@/components/affect/spinner-clean";
import { formatTurnDuration, humanizeToolRun, sanitizeDisplayText } from "./chatUtils";
import { isRunningStatus } from "./LiveExecutionTimeline";

/** 还在跑就一直在：现在在做什么，从本人说完那句起多久了。写一篇长东西时两三分钟没有别的动静。 */
export function StillAtWork({ since, steps, answer, note }: { since?: string; steps: ToolRunSummary[]; answer: string; note: string }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);
  const step = steps.filter((s) => s.kind !== "thinking" && isRunningStatus(s.status)).at(-1);
  const tool = step && humanizeToolRun(step).displayName;
  const doing = tool ? t`正在用：${tool}` : note ? sanitizeDisplayText(note) : answer ? t`正在写` : t`思考中`;
  const took = since ? formatTurnDuration(now - Date.parse(since)) : "";
  return (
    <div data-live-activity-header data-now className="flex min-w-0 items-center gap-2 text-[12.5px] text-[var(--ink-3)]">
      <Spinner size={12} />
      <span className="min-w-0 truncate">{doing}</span>
      {took && <span className="shrink-0 tabular-nums">· {took}</span>}
    </div>
  );
}
