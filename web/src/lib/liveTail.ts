import { useMemo, useSyncExternalStore } from "react";
import type { DraftCuts, ToolRunSummary } from "@/api/client";
import { compareTime } from "./compareTime";

/** What is heard of the turn at work, with what was read of it. */
export type LiveNow = {
  draftId: string;
  draftAt?: string;
  liveDraft: string;
  activity: { kind: string; note: string; heard: number };
  tools: Record<string, ToolRunSummary>;
};
/**
 * The words being written and the line of activity. They change with each piece,
 * so they are handed down unread: who shows them reads them with useLive, and
 * only that is drawn again.
 */
export type LiveTail = { subscribe: (changed: () => void) => () => void; now: () => LiveNow };

const quiet: LiveNow = { draftId: "", liveDraft: "", activity: { kind: "", note: "", heard: 0 }, tools: {} };
const nothing: LiveTail = { subscribe: () => () => {}, now: () => quiet };

/** `pick` takes what is needed of it, a plain value or a part that is kept: another one every time never settles. */
export const useLive = <T,>(tail: LiveTail = nothing, pick: (now: LiveNow) => T) => useSyncExternalStore(tail.subscribe, () => pick(tail.now()));
export const everything = (now: LiveNow) => now;

/** What is left of it after the first `from` letters, counted as SQLite does. */
export const wordsFrom = (from: number | undefined, text: string) => (from ? Array.from(text).slice(from).join("") : text);

/**
 * What he said just now, before it can be read among the messages. All that is written so far stands above it, as it
 * will once it can be read, so that nothing on the page changes places then.
 */
export const JUST_SAID = { id: "just-said", at: "9999-12-31T00:00:00Z" };

/**
 * Where the paragraph being written stands among the messages that came meanwhile.
 * None of this changes with each piece, except while the page catches up with a cut.
 */
export function useDraftPlace(tail: LiveTail, cuts: DraftCuts | undefined, markers: { id: string; at: string }[]) {
  const id = useLive(tail, (now) => now.draftId);
  const noted = useMemo(() => markers.reduce((at, m) => (cuts?.[m.id]?.part === id ? cuts[m.id]!.letters : at), 0), [cuts, markers, id]);
  /** Written before the last message that cut it. It stays above that message, and is done with. */
  const before = useLive(tail, (now) => (noted ? Array.from(now.liveDraft).slice(0, noted).join("") : ""));
  const said = markers.at(-1) === JUST_SAID;
  /** The message that what is written since the last cut stands above: it began earlier, and nobody noted a cut. */
  const above = useLive(tail, (now) => {
    if (!now.liveDraft) return undefined;
    const next = !noted && now.draftAt ? markers.find((m) => compareTime(now.draftAt, m.at) < 0)?.id : undefined;
    return next ?? (said ? JUST_SAID.id : undefined);
  });
  return { id, before, above, /** From which letter on it stands there. */ noted, /** What the last row shows of it. */ from: above ? Infinity : noted };
}
