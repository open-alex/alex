import { t } from "@lingui/core/macro";
import type { DraftCuts, ToolRunSummary } from "@/api/client";

export function isFailedStatus(status?: string): boolean {
  const s = (status ?? "").toLowerCase();
  return s === "fail" || s === "failed" || s === "error";
}

/** Not run, because the owner said no. */
export function isDeniedStatus(status?: string): boolean {
  return (status ?? "").toLowerCase() === "denied" || isGivenUp(status);
}

/** Not run, because a rule does not allow it. The owner was not asked. */
export function isRefusedStatus(status?: string): boolean {
  return (status ?? "").toLowerCase() === "refused";
}

/** Not run yet: it waits for a yes or a no. */
export function isAskingStatus(status?: string): boolean {
  return status === "asking";
}

/** The program's own check did not let it through. */
export function isBlockedStatus(status?: string): boolean {
  return (status ?? "").toLowerCase() === "blocked";
}

/** 等批准时本人改了主意，这一步就没有做：不是拒绝，按钮没有按过。 */
export function isGivenUp(status?: string): boolean {
  return status === "given_up";
}

export function isRunningStatus(status?: string): boolean {
  const s = (status ?? "").toLowerCase();
  return s === "running" || s === "pending" || s === "started";
}

export function isInterruptedStatus(status?: string): boolean {
  const s = (status ?? "").toLowerCase();
  return (
    s === "interrupted" ||
    s === "aborted" ||
    s === "cancelled" ||
    s === "canceled" ||
    s === "outcome_unknown"
  );
}

/** A step that was cut off. One whose outcome nobody knows may well have been carried out, so that is said. */
export function cutOffLabel(status?: string): string {
  return status === "outcome_unknown" ? t`结果不明` : t`已中断`;
}

type Group = { id: string; text: string; steps: ToolRunSummary[] };

// Group only adjacent calls. Empty provider reasoning markers are neither
// commands nor user-visible text and must not split a group.
function consecutiveCalls(steps: ToolRunSummary[]) {
  const groups: Group[] = [];
  for (const step of steps) {
    if (step.kind === "thinking") continue;
    const text = step.progress_before?.trim() ?? "";
    if (text || groups.length === 0) {
      groups.push({ id: step.id ?? String(groups.length), text, steps: [] });
    }
    groups[groups.length - 1].steps.push(step);
  }
  return groups;
}

/** 一轮里写过的话和做过的步骤：边做边写的几句各带着它后面的步骤，剩下的是最后那段回答。 */
export function turnParts(steps: ToolRunSummary[], answer: string | undefined, writing: boolean | undefined) {
  const groups = consecutiveCalls(steps);
  // Some adapters return the entire transcript at completion, others only
  // return the final answer. Only strip a complete, exact repeated prefix.
  let final = answer ?? "";
  const preface = groups.map(g => g.text).filter(Boolean);
  if (!writing && preface.length) {
    for (const joiner of ["\n\n", "\n", ""]) {
      const prefix = preface.join(joiner);
      if (final.startsWith(prefix)) {
        final = final.slice(prefix.length).trimStart();
        break;
      }
    }
  }
  return { groups, final };
}

// A message is a hard boundary even after a tool has been attached to a
// later answer. Keep the original tool ID so a replay updates the same step.
export function separateRuns(steps: ToolRunSummary[], markers: { id: string; at: string }[]) {
  const before = new Map<string, ToolRunSummary[]>(), tail: ToolRunSummary[] = [];
  const ordered = [...steps].sort((a, b) => compareTime(a.started_at, b.started_at));
  for (const step of ordered) {
    const next = step.started_at && markers.find((m) => compareTime(step.started_at, m.at) < 0);
    if (!next) tail.push(step);
    else {
      const part = before.get(next.id) ?? [];
      part.push(step);
      before.set(next.id, part);
    }
  }
  return { before, tail };
}

// Date.parse rounds to milliseconds, but two events can arrive in the same ms.
export function compareTime(a?: string, b?: string) {
  if (!a || !b) return 0;
  const ms = Date.parse(a) - Date.parse(b);
  if (ms !== 0) return ms;
  const ns = (s: string) => Number((s.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0"));
  return ns(a) - ns(b);
}

// The same public paragraph can span more than one send. Slice by code
// points (SQLite length), never UTF-16 offsets, and never duplicate the text.
export function cutWords(cuts: DraftCuts | undefined, markers: string[]) {
  const before = new Map<string, string>();
  const remaining = (part: string | undefined, text: string) => {
    if (!part || !cuts || !text) return text;
    let start = 0, chars: string[] | undefined;
    for (const id of markers) {
      const cut = cuts[id];
      if (!cut || cut.part !== part) continue;
      chars ??= Array.from(text);
      const words = chars.slice(start, cut.letters).join("");
      if (words) before.set(id, words);
      start = cut.letters;
    }
    return chars ? chars.slice(start).join("") : text;
  };
  const step = (s: ToolRunSummary) => {
    if (!s.progress_before) return s;
    const rest = remaining(s.id, s.progress_before);
    return rest === s.progress_before ? s : { ...s, progress_before: rest };
  };
  return { before, remaining, step };
}
