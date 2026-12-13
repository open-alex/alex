import type { ThreadDetailResponse } from "../api/client";

// Only keep the page the user just left, in this tab. Navigation is context
// for a question, never an explicit target for sending work.
const followUpWindowMs = 5 * 60_000;
export type ViewedTurn = { space: string; id: string; leftAt?: number };

export function recordView(
  previous: ViewedTurn | null,
  space: string,
  target: string,
  detail: ThreadDetailResponse | null,
  now: number,
): ViewedTurn | null {
  if (target === "frontdesk") {
    if (!previous || previous.space !== space) return null;
    return previous.leftAt === undefined ? { ...previous, leftAt: now } : previous;
  }
  const turn = detail?.turns?.at(-1);
  if (!turn || detail?.thread.space_id !== space || turn.thread_id !== target ||
      detail.thread.id !== target || detail.thread.kind !== "topic" ||
      turn.origin !== "web" || turn.source_channel !== "web" || turn.source_actor ||
      !turn.active_run_id || detail.thread.origin_mask_id) return null;
  return { space, id: turn.id };
}

export function followUpTurn(view: ViewedTurn | null, space: string, now: number) {
  if (!view || view.space !== space || view.leftAt === undefined) return undefined;
  const elapsed = now - view.leftAt;
  return elapsed >= 0 && elapsed < followUpWindowMs ? view.id : undefined;
}
