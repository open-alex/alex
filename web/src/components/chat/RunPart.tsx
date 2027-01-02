import { t } from "@lingui/core/macro";
import type { ToolRunSummary } from "@/api/client";
import { Answer } from "./Answer";
import { isRunningStatus } from "./LiveExecutionTimeline";
import { useLive, wordsFrom, type LiveTail } from "@/lib/liveTail";
import { hasProcess } from "./Process";

export function InReplyTo({ text }: { text: string }) {
  const short = text.trim().replace(/\s+/g, " ").slice(0, 32);
  return short ? <div className="hm-sub ell" data-in-reply-to>{t`回复「${short}」`}</div> : null;
}

/** A piece of work on either side of another message. The disclosure is
 * keyed by the first tool, independently of which message now follows it. */
export function RunPart({ turn, boundary, steps, text: done = "", live, from, session, source, onOpenDiff }: {
  turn: string; boundary?: string; steps: ToolRunSummary[]; text?: string; /** When all of what is being written stands here. */ live?: LiveTail; /** From this letter on. */ from?: number; session: string; source?: string; onOpenDiff: (path?: string) => void;
}) {
  const written = useLive(live, (now) => wordsFrom(from, now.liveDraft)), text = [done, written].filter(Boolean).join("\n\n");
  if (!hasProcess(steps) && !text) return null;
  const id = "part " + turn + " " + (steps[0]?.id ?? boundary ?? "tail");
  return (
    <div className="companion-vrow" data-run-part={id} data-line={id} data-turn={turn} data-part={turn} data-follows="">
      {source && <InReplyTo text={source} />}
      <Answer id={id} turn={id} text={text} steps={steps} active={steps.some((s) => isRunningStatus(s.status))} going session={session} onOpenDiff={onOpenDiff} />
    </div>
  );
}
